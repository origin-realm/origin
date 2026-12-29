package entry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/origin-realm/origin/worldpack/oh"
)

const pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// ListenLocal reserves the loopback address before callers open any history.
func ListenLocal(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, problem{"port", fmt.Sprintf("Could not listen on local port %d: %v", port, err), "Choose another --port, or use --port 0 to select an available port automatically."}
	}
	return ln, nil
}

func Serve(ctx context.Context, e Engine, port int, origin string, emit Emit) error {
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" || u.Scheme+"://"+u.Host != origin {
			return bad("Use --origin to specify the full origin of the local entry point, such as http://127.0.0.1:5173 (without a path).")
		}
	}
	return serveLoopback(ctx, port, origin, "/v1/", func(host, origin string) http.Handler {
		return Handler(e, host, origin)
	}, func(row Row) error {
		address := row["address"].(string)
		row["url"] = address + "list"
		if e.sharedWork != nil || e.Residences.local != nil || len(e.Residences.mounts) != 0 {
			// Only the listening origin sees the selected books; the
			// alternate author origin can be used on public commands.
			row["headers"] = map[string]string{"Origin": strings.TrimSuffix(address, "/v1/")}
		}
		return emit(row)
	})
}

func serveLoopback(ctx context.Context, port int, origin, route string, handler func(host, origin string) http.Handler, emit Emit) error {
	ln, err := ListenLocal(port)
	if err != nil {
		return err
	}
	defer ln.Close()
	host := ln.Addr().String()
	if origin == "" {
		origin = "http://" + host
	}
	srv := &http.Server{Handler: handler(host, origin), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	if err = emit(Row{"v": 1, "ok": true, "type": "listening", "address": "http://" + host + route, "origin": origin}); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = srv.Close()
		case <-done:
		}
	}()
	err = srv.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Handler hosts the v1 commands and, when included, the embedded shell.
func Handler(e Engine, host, origin string) http.Handler {
	_, h := BindHandler(e, host, origin)
	return h
}

// BindHandler creates a fresh cached engine and a handler using that same
// engine. Only its fixed installed catalogue can park a run's writer. Use the
// returned engine with its root and installed worlds unchanged.
func BindHandler(e Engine, host, origin string) (Engine, http.Handler) {
	e = e.cacheFixedWorlds(true)
	return e, handler(e, host, origin)
}

func handler(e Engine, host, origin string) http.Handler {
	self := "http://" + host
	tokens := map[string]time.Time{}
	var mu sync.Mutex
	consumeToken := func(token string) bool {
		mu.Lock()
		expires := tokens[token]
		delete(tokens, token)
		mu.Unlock()
		return time.Now().Before(expires)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Vary", "Origin")
		wrote := false
		send := func(row Row) error {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(20 * time.Second))
			wrote = true
			if err := json.NewEncoder(w).Encode(row); err != nil {
				return err
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return nil
		}
		fail := func(status int, err error) {
			if !wrote {
				w.WriteHeader(status)
			}
			_ = send(Failure(err))
		}
		shared := e.sharedWork
		deny := func() {
			if shared != nil {
				fail(403, problem{"denied", "The local address, page origin, or one-time token does not match.", "Return to the shared workspace opened for this session and check it read-only; do not resubmit directly."})
				return
			}
			fail(403, problem{"denied", "The local address, page origin, or one-time token does not match.", "Check the page Origin, GET a new token, then send the POST again."})
		}
		sharedResponse := func(write bool, use func(oh.Snapshot, string) (Row, int, error)) {
			unpin, err := shared.pin(write)
			if err != nil {
				fail(http.StatusConflict, err)
				return
			}
			defer unpin()
			snapshot, boundary, err := shared.open(r.Context())
			if err != nil {
				fail(http.StatusConflict, err)
				return
			}
			row, status, err := use(snapshot, boundary)
			if err != nil {
				fail(status, err)
				return
			}
			row["shared"] = true
			_ = send(row)
		}
		source := r.Header.Get("Origin")
		approved := source != "" && (source == self || shared == nil && source == origin)
		if r.Host != host || len(r.Header.Values("Origin")) > 1 || source != "" && !approved {
			deny()
			return
		}
		// External author pages can keep using the original CORS command
		// surface, but private volume data is never included on that surface.
		fetchSite := r.Header.Values("Sec-Fetch-Site")
		shellSource := (source == self && len(fetchSite) == 0) ||
			((source == "" || source == self) && len(fetchSite) == 1 && fetchSite[0] == "same-origin")
		if shared != nil && (r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/")) {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource {
				deny()
				return
			}
			switch r.URL.Path {
			case "/v1/token", "/v1/residence", "/v1/intake-material", "/v1/submission-material", "/v1/intake":
				if r.Method == http.MethodOptions {
					deny()
					return
				}
			case "/v1/list":
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", http.MethodGet)
					fail(http.StatusMethodNotAllowed, sharedWorkRoute)
					return
				}
				if r.URL.RawQuery != "" || r.ContentLength != 0 {
					fail(http.StatusBadRequest, sharedWorkRoute)
					return
				}
				sharedResponse(false, func(oh.Snapshot, string) (Row, int, error) {
					return shared.catalog(), http.StatusOK, nil
				})
				return
			default:
				fail(http.StatusNotFound, sharedWorkRoute)
				return
			}
		}
		if r.URL.Path == humanSeatRoute || strings.HasPrefix(r.URL.Path, humanSeatRoute+"/") {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource || r.Method == http.MethodPost && (source != self || r.Header.Get("X-Origin-Client") != "1" || !consumeToken(r.Header.Get("X-Origin-Token"))) {
				deny()
				return
			}
			row, status, err := e.Residences.local.handleHumanSeat(w, r)
			if err != nil {
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == "/v1/movein" || strings.HasPrefix(r.URL.Path, "/v1/movein/") {
			const maxMoveInHTTPBody = 64 << 10
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource {
				deny()
				return
			}
			method := http.MethodGet
			switch r.URL.Path {
			case "/v1/movein":
			case "/v1/movein/connect", "/v1/movein/run", "/v1/movein/stop", "/v1/movein/return":
				method = http.MethodPost
			default:
				fail(http.StatusNotFound, bad("Unknown local resident action."))
				return
			}
			if r.Method != method {
				w.Header().Set("Allow", method)
				fail(http.StatusMethodNotAllowed, bad("Use GET for resident status and POST for actions."))
				return
			}
			if method == http.MethodPost && (source != self || r.Header.Get("X-Origin-Client") != "1" || !consumeToken(r.Header.Get("X-Origin-Token"))) {
				deny()
				return
			}
			if method == http.MethodPost && r.URL.RawQuery != "" || method == http.MethodGet && r.ContentLength != 0 {
				fail(http.StatusBadRequest, bad("Local resident actions require a JSON request body; reads do not accept a request body."))
				return
			}
			local := e.Residences.local
			if !e.Residences.MoveInEnabled() {
				fail(http.StatusNotFound, problem{"movein-disabled", "No local resident is available at this entry point.", "Start ORIGIN from the complete folder containing the local private volume and oh.exe."})
				return
			}
			if local.checkPath() != nil {
				fail(http.StatusUnprocessableEntity, invalidResidence())
				return
			}
			if method == http.MethodPost {
				typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if typ != "application/json" {
					fail(http.StatusBadRequest, bad("Local resident actions require a JSON request body."))
					return
				}
				if r.ContentLength > maxMoveInHTTPBody {
					fail(http.StatusRequestEntityTooLarge, bad("Local resident requests are limited to 64 KiB."))
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, maxMoveInHTTPBody)
			}
			row, status, err := local.handleMoveIn(w, r)
			if err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					fail(http.StatusRequestEntityTooLarge, bad("Local resident requests are limited to 64 KiB."))
					return
				}
				var safe problem
				if !errors.As(err, &safe) || status < 400 || status > 599 {
					fail(http.StatusInternalServerError, problem{"movein-error", "The local resident action did not complete.", "Refresh the local resident status before deciding what to do next."})
					return
				}
				fail(status, safe)
				return
			}
			if status > http.StatusOK {
				w.WriteHeader(status)
			}
			_ = send(row)
			return
		}
		if r.URL.Path == keptMaterialRoute {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			posting := r.Method == http.MethodPost
			if !shellSource || posting && (source != self || r.Header.Get("X-Origin-Client") != "1" || !consumeToken(r.Header.Get("X-Origin-Token"))) {
				deny()
				return
			}
			if !posting && r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET, POST")
				fail(http.StatusMethodNotAllowed, keptMaterialInput)
				return
			}
			row, status, err := e.Residences.local.handleKeptMaterial(w, r)
			if err != nil {
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == pageNoteRoute {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			posting := r.Method == http.MethodPost
			if !shellSource || posting && (source != self || r.Header.Get("X-Origin-Client") != "1" || !consumeToken(r.Header.Get("X-Origin-Token"))) {
				deny()
				return
			}
			if !posting && r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET, POST")
				fail(http.StatusMethodNotAllowed, pageNoteInput)
				return
			}
			row, status, err := e.Residences.local.handlePageNote(w, r)
			if err != nil {
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == "/v1/intake" || r.URL.Path == "/v1/intake-material" || r.URL.Path == "/v1/intake-origin" {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			posting := r.URL.Path == "/v1/intake"
			if !shellSource || posting && (source != self || r.Header.Get("X-Origin-Client") != "1") {
				deny()
				return
			}
			method := http.MethodGet
			if posting {
				method = http.MethodPost
			}
			if r.Method != method {
				w.Header().Set("Allow", method)
				fail(http.StatusMethodNotAllowed, bad("Use POST to submit local intake; use GET to retrieve the original."))
				return
			}
			local := e.Residences.local
			if local == nil && shared == nil {
				fail(http.StatusNotFound, problem{"intake-disabled", "No local private volume is mounted.", "Existing mounted volumes are for review only; to submit an intake, explicitly select a local residence at startup."})
				return
			}
			if posting && !consumeToken(r.Header.Get("X-Origin-Token")) {
				deny()
				return
			}
			if shared != nil {
				if posting {
					input, status, err := shared.readIntake(w, r)
					if err != nil {
						fail(status, err)
						return
					}
					sharedResponse(true, func(snapshot oh.Snapshot, _ string) (Row, int, error) {
						row, err := shared.file(r.Context(), snapshot, input)
						return row, intakeStatus(err), err
					})
				} else {
					id, ref, recordRef, err := parseIntakeMaterialQuery(r.URL.RawQuery)
					if err != nil || r.ContentLength != 0 {
						fail(http.StatusBadRequest, sharedWorkRoute)
						return
					}
					if id != shared.local.ID {
						fail(http.StatusConflict, sharedWorkSession)
						return
					}
					sharedResponse(false, func(snapshot oh.Snapshot, _ string) (Row, int, error) {
						row, err := shared.local.originalAt(r.Context(), snapshot, ref, recordRef, true)
						return row, intakeStatus(err), err
					})
				}
				return
			}
			row, status, err := e.Residences.handleIntake(w, r, posting)
			if err != nil {
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == "/v1/submission-material" {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("Cache-Control", "no-store")
			if !shellSource {
				deny()
				return
			}
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				fail(http.StatusMethodNotAllowed, bad("Use GET to read the handoff body."))
				return
			}
			if r.ContentLength != 0 {
				fail(http.StatusBadRequest, bad("The handoff body endpoint does not accept a request body."))
				return
			}
			if shared != nil {
				id, selection, err := parseSubmissionSelection(r.URL.RawQuery)
				if err != nil {
					fail(http.StatusBadRequest, err)
					return
				}
				if id != shared.local.ID {
					fail(http.StatusConflict, sharedWorkSession)
					return
				}
				sharedResponse(false, func(snapshot oh.Snapshot, _ string) (Row, int, error) {
					return shared.local.submissionMaterialAt(r.Context(), snapshot, selection, false)
				})
				return
			}
			row, status, err := e.Residences.readSubmissionMaterial(r.Context(), r.URL.RawQuery)
			if err != nil {
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == "/v1/residence" {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource {
				fail(http.StatusForbidden, problem{"denied", "The residence ledger can be opened only in the same local shell.", "Open the address provided by the local application."})
				return
			}
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				fail(http.StatusMethodNotAllowed, bad("Use GET to read residences"))
				return
			}
			query, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil || len(query) != 1 || len(query["id"]) != 1 || !residenceRef(query.Get("id")) {
				fail(http.StatusBadRequest, bad("Provide the ID of exactly one residence from the list"))
				return
			}
			if shared != nil {
				if r.ContentLength != 0 {
					fail(http.StatusBadRequest, sharedWorkRoute)
					return
				}
				if query.Get("id") != shared.local.ID {
					fail(http.StatusConflict, sharedWorkSession)
					return
				}
				sharedResponse(false, func(snapshot oh.Snapshot, boundary string) (Row, int, error) {
					row, err := shared.view(r.Context(), snapshot, boundary)
					if err != nil {
						return nil, http.StatusUnprocessableEntity, err
					}
					return row, http.StatusOK, nil
				})
				return
			}
			row, err := e.Residences.snapshot(r.Context(), query.Get("id"))
			if err != nil {
				status := http.StatusUnprocessableEntity
				if p, ok := err.(problem); ok && p.code != "residence-invalid" {
					status = http.StatusNotFound
				}
				fail(status, err)
				return
			}
			_ = send(row)
			return
		}
		if r.URL.Path == "/v1/catchment-recent-choice" {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource {
				deny()
				return
			}
			if !e.supportsRecentCatchment() {
				fail(http.StatusNotFound, bad("This entry point does not provide the catchment research menu."))
				return
			}
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				fail(http.StatusMethodNotAllowed, bad("Use GET to read the research menu."))
				return
			}
			query, err := url.ParseQuery(r.URL.RawQuery)
			head, stepErr := strconv.Atoi(query.Get("to"))
			digest := query.Get("source_digest")
			if err != nil || stepErr != nil || head <= 0 || len(query) != 3 || r.ContentLength != 0 ||
				len(query["to"]) != 1 || len(query["history"]) != 1 || len(query["source_digest"]) != 1 ||
				!nativeRootPattern.MatchString(digest) {
				fail(http.StatusBadRequest, bad("Explicitly select the verified source history, final step, and source root."))
				return
			}
			if err := e.replacementOptions(r.Context(), "catchment", query.Get("history"), head-1, &head, &digest, send); err != nil {
				fail(http.StatusBadRequest, err)
			}
			return
		}
		if approved && shared == nil {
			w.Header().Set("Access-Control-Allow-Origin", source)
		}
		op, found := strings.CutPrefix(r.URL.Path, "/v1/")
		if r.Method == "OPTIONS" && found {
			if !approved {
				deny()
				return
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Origin-Token, X-Origin-Client")
			w.WriteHeader(204)
			return
		}
		if !found {
			if shared != nil && (r.URL.Path == "/" || r.URL.Path == "/index.html") && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
				fail(http.StatusBadRequest, sharedWorkRoute)
				return
			}
			http.Error(w, "No web page is available. Use the CLI or local JSON API, such as /v1/list.", http.StatusNotFound)
			return
		}
		if op == "token" {
			sameOrigin := source == "" && len(r.Header.Values("Sec-Fetch-Site")) == 1 && r.Header.Get("Sec-Fetch-Site") == "same-origin"
			if !(approved || sameOrigin) || r.Method != "GET" || r.Header.Get("X-Origin-Client") != "1" ||
				shared != nil && (r.URL.RawQuery != "" || r.ContentLength != 0) {
				deny()
				return
			}
			token := nonce()
			mu.Lock()
			for k, t := range tokens {
				if time.Now().After(t) {
					delete(tokens, k)
				}
			}
			if len(tokens) >= 256 {
				mu.Unlock()
				fail(429, bad("Too many token requests; try again later"))
				return
			}
			tokens[token] = time.Now().Add(time.Minute)
			mu.Unlock()
			_ = send(Row{"v": 1, "ok": true, "type": "token", "token": token})
			return
		}
		if op == "commands" {
			if r.Method != "GET" {
				fail(405, bad("Use GET to read the command table"))
				return
			}
			_ = send(Row{"v": 1, "ok": true, "type": "commands", "commands": Commands()})
			return
		}
		cmd, ok := Lookup(op)
		if !ok || cmd.Name != op {
			fail(404, bad("Unknown world command"))
			return
		}
		var data []byte
		switch cmd.Kind {
		case "read":
			if r.Method != "GET" {
				fail(405, bad("Use GET to read"))
				return
			}
			params, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				fail(400, bad("Malformed query parameter encoding"))
				return
			}
			m := Row{}
			for key, v := range params {
				a, ok := cmd.Field(key)
				if !ok {
					fail(400, bad("This command does not accept the supplied arguments; see docs/reference/README.md."))
					return
				}
				if len(v) != 1 {
					fail(400, bad("Duplicate query parameter"))
					return
				}
				switch a.Kind {
				case "integer":
					n, err := strconv.Atoi(v[0])
					if err != nil {
						fail(400, bad("Enter an integer step number"))
						return
					}
					m[key] = n
				case "string":
					m[key] = v[0]
				default:
					fail(400, bad("Unknown query parameter"))
					return
				}
			}
			data, _ = json.Marshal(m)
		case "mutate":
			if r.Method != "POST" {
				fail(405, bad("Use POST to write"))
				return
			}
			if !approved {
				deny()
				return
			}
			if !consumeToken(r.Header.Get("X-Origin-Token")) {
				deny()
				return
			}
			typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if typ != "application/json" || r.URL.RawQuery != "" {
				fail(400, bad("POST parameters must be in an application/json request body"))
				return
			}
			var err error
			data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
			if err != nil {
				fail(400, bad("Send a JSON object no larger than 64 KiB."))
				return
			}
		default:
			fail(404, bad("Unknown world command"))
			return
		}
		req, err := cmd.DecodeRequest(data)
		if err != nil {
			fail(400, err)
			return
		}
		var call commandCall
		if roots := r.Header.Values(shellSceneHeader); op == "show" && len(roots) != 0 {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			if !shellSource {
				deny()
				return
			}
			if len(roots) != 1 || !nativeRootPattern.MatchString(roots[0]) || !sceneWindowRequest(req) {
				fail(http.StatusBadRequest, bad("Explicitly select a short segment of an earlier scene in this branch to review."))
				return
			}
			call.shellSceneRoot = roots[0]
		}
		if match := r.Header.Values(recentSourceHeader); op == "fork" && len(match) != 0 {
			if !shellSource || !e.supportsRecentCatchment() {
				deny()
				return
			}
			if len(match) != 1 || !nativeRootPattern.MatchString(match[0]) || req.World != "catchment" ||
				req.History == "" || req.ReplaceInput == nil || req.SourceDigest == nil || req.At == nil ||
				req.To == nil || *req.At < 0 || *req.To-1 != *req.At {
				fail(http.StatusBadRequest, bad("The previous research selection must point to a verified final step and may replace only the action at that step."))
				return
			}
			call.recentSourceMatch = match[0]
		}
		emit := send
		if op == "list" && shellSource {
			emit = func(row Row) error {
				if catalog := e.Residences.catalog(r.Context()); len(catalog) != 0 {
					row["residences"] = catalog
				}
				return send(row)
			}
		}
		call.shellHistoryDigest = op == "show" && shellSource
		if err := e.dispatch(r.Context(), op, req, call, emit); err != nil {
			fail(400, err)
		}
	})
}

func (residences Residences) handleIntake(w http.ResponseWriter, r *http.Request, posting bool) (Row, int, error) {
	l := residences.local
	if r.URL.Path == "/v1/intake-origin" {
		return residences.intakeOrigin(r.Context(), r.URL.RawQuery)
	}
	if !posting {
		id, ref, recordRef, err := parseIntakeMaterialQuery(r.URL.RawQuery)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		if id != l.ID {
			return nil, http.StatusNotFound, problem{"intake-material-missing", "Read-only mounted volumes do not provide local originals.", "Select a question you registered in a local residence."}
		}
		row, err := l.original(r.Context(), ref, recordRef)
		return row, intakeStatus(err), err
	}
	data, status, err := readIntakeBody(w, r)
	if err != nil {
		return nil, status, err
	}
	input, err := decodeIntake(data)
	if err != nil {
		if input.quote != nil && intakeStatus(err) == http.StatusForbidden {
			return nil, http.StatusForbidden, err
		}
		return nil, http.StatusBadRequest, err
	}
	if input.quote != nil {
		row, err := residences.fileQuote(r.Context(), input)
		return row, intakeStatus(err), err
	}
	row, created, err := l.intake(r.Context(), input)
	if err == nil && input.from != nil {
		state := residences.rememberOrigin(r.Context(), row["ref"].(oh.Ref), row["step"].(int), input.from, created)
		row["bookmark"] = Row{"state": state}
	}
	return row, intakeStatus(err), err
}

func parseIntakeMaterialQuery(rawQuery string) (string, oh.Ref, oh.Ref, error) {
	query, err := url.ParseQuery(rawQuery)
	var recordRef oh.Ref
	if query.Has("recordRef") {
		if len(query["recordRef"]) != 1 || !residenceRef(query.Get("recordRef")) {
			return "", "", "", bad("The question record must be a valid recordRef.")
		}
		recordRef = oh.Ref(query.Get("recordRef"))
		delete(query, "recordRef")
	}
	id, ref := query.Get("id"), query.Get("ref")
	if err != nil || len(query) != 2 || len(query["id"]) != 1 || len(query["ref"]) != 1 ||
		!residenceRef(id) || !residenceRef(ref) {
		return "", "", "", bad("Provide only the local residence ID and original ref.")
	}
	return id, oh.Ref(ref), recordRef, nil
}

func readIntakeBody(w http.ResponseWriter, r *http.Request) ([]byte, int, error) {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" || r.URL.RawQuery != "" {
		return nil, http.StatusBadRequest, bad("Put local intake data in the JSON request body; do not send URL parameters.")
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxIntakeRequest))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, http.StatusRequestEntityTooLarge, problem{"intake-size", "The original cannot exceed 2 MiB.", "Use a smaller UTF-8 file."}
		}
		return nil, http.StatusBadRequest, bad("The complete intake request was not received.")
	}
	return data, http.StatusOK, nil
}

func intakeStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if failure, ok := err.(problem); ok {
		switch failure.code {
		case "intake-material-missing":
			return http.StatusNotFound
		case "intake-conflict", "intake-quote-stale", "shared-work-stale", "shared-work-not-passed":
			return http.StatusConflict
		case "intake-private":
			return http.StatusForbidden
		}
	}
	return http.StatusUnprocessableEntity
}
