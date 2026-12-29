package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/worldpack/exam"
	"github.com/origin-realm/origin/worldpack/pack"
)

const trustedAuthorUsage = "Local Go world: run --trusted-author <directory> [--history <name>] [--to N] or show --trusted-author <directory> [--history <name>] [--at N]. " +
	"To branch an existing history: fork (or branch) --trusted-author <directory> [--history <parent>] --at N --name <child> [--change <JSON>] [--seen-parent <JSON>] [--to N]. " +
	"To bind a fork to a verified parent, pass the parent show's head as through and its digest as digest in --seen-parent. " +
	"The declaration supplies the world id; an optional --world must match. Uses the directory's own histories without starting a server. Only select Go source you trust: it is not sandboxed."

func author(ctx context.Context, args []string, emit entry.Emit) error {
	if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
		return entry.Invalid("Provide the world directory: origin-world " + args[0] + " <directory>")
	}
	dir, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	for _, flag := range args[2:] {
		switch {
		case flag == "--json":
			enableWorldCLIJSON(ctx, true)
		case flag == "--no-browser" && args[0] == "open":
		default:
			return entry.Invalid("Unknown author command-line argument: " + flag)
		}
	}
	if args[0] == "new" {
		if err := newAuthor(dir); err != nil {
			return err
		}
		return emit(entry.Row{"v": 1, "ok": true, "type": "new", "directory": dir, "message": "world.json and world.go have been written. Use origin-world run --trusted-author <directory> for a single run, or origin-world open for the watching local service."})
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	return openAuthor(ctx, dir, emit)
}

// The CLI selects this source explicitly. No installed world, saved history,
// or HTTP parameter can send a request here.
func runTrustedAuthor(ctx context.Context, source, operation string, request entry.Request, emit entry.Emit) error {
	return withTrustedAuthor(ctx, source, operation, request, func(version *authorVersion, _ authorSnapshot, request entry.Request, runRoot string) error {
		if runRoot != "" {
			return version.engine.RunWithCheckedRecovery(ctx, request, runRoot, emit)
		}
		return version.engine.Do(ctx, operation, request, emit)
	})
}

// withTrustedAuthor holds the same local session boundary across verification
// and the use of a single compiled rule snapshot.
func withTrustedAuthor(ctx context.Context, source, operation string, request entry.Request, invoke func(*authorVersion, authorSnapshot, entry.Request, string) error) error {
	dir, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if strings.HasPrefix(filepath.VolumeName(dir), "\\\\") {
		return entry.Invalid("--trusted-author requires an ordinary local directory, not a network or device path")
	}
	snapshot, err := readTrustedAuthorSnapshot(dir)
	if err != nil {
		return err
	}
	histories, err := authorHistoryRoot(dir, operation == "run")
	if err != nil {
		if (operation == "show" || operation == "fork") && errors.Is(err, os.ErrNotExist) {
			return errors.Join(nativeio.Problem{
				Code:    "history",
				Message: "This authored world has no history directory yet.",
				Next:    "To start a history, use origin-world run --trusted-author <directory> [--history <name>] --to <step>, then show the same history.",
			}, err)
		}
		return err
	}
	lock, exists, err := authorLockPath(histories)
	if err != nil {
		return err
	}
	useVersion := func() error {
		work, err := os.MkdirTemp("", "origin-world-author-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		version, err := compileAuthorVersion(ctx, work, histories, snapshot, request.World)
		if err != nil {
			return err
		}
		defer version.close()
		var run *entry.Request
		if operation == "run" {
			run = &request
		}
		hasHistory, runRoot, err := version.verifyHistory(snapshot, run)
		if err != nil {
			return err
		}
		if operation == "fork" && !hasHistory {
			return entry.Invalid("There is no authored history to branch. Use origin-world run --trusted-author <directory> to start one.")
		}
		latest, err := readTrustedAuthorSnapshot(dir)
		if err != nil {
			return err
		}
		if latest.sum != snapshot.sum {
			return entry.Invalid("The world source changed during verification; run the command again with the saved source")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		request.World = version.world
		return invoke(version, snapshot, request, runRoot)
	}
	if operation == "run" || operation == "fork" {
		lease, err := acquireAuthorLease(lock)
		if err != nil {
			return err
		}
		defer lease.Release()
		return useVersion()
	}
	if exists {
		// A read shares the author's session lock without creating it.
		return chronos.WithJournalReadOwnership(lock, useVersion)
	}
	return useVersion()
}

func readTrustedAuthorSnapshot(dir string) (authorSnapshot, error) {
	snapshot, err := readAuthorSnapshot(dir)
	if errors.Is(err, os.ErrNotExist) {
		err = errors.Join(nativeio.Problem{
			Code:    "history",
			Message: "Missing authored source: " + err.Error(),
			Next:    "Check that --trusted-author selects a directory with world.json, its Go source and any declared data files. To create a new world, use origin-world new <directory>.",
		}, err)
	}
	return snapshot, err
}

type authorStatus struct {
	Revision int         `json:"revision"`
	Error    string      `json:"error"`
	Exam     *authorExam `json:"exam,omitempty"`
}

// authorExam says how the exam of one revision stands: running, passed, failed,
// out of time, or stopped because another save came in. A published value is
// never changed.
type authorExam struct {
	Revision int    `json:"revision"`
	State    string `json:"state"`
	Message  string `json:"message"`
}

func examining(revision int) *authorExam {
	return &authorExam{Revision: revision, State: "running", Message: fmt.Sprintf("Revision %d is active; validation is running in the background…", revision)}
}

type authorVersion struct {
	dir     string
	world   string
	process *authorProcess
	engine  entry.Engine
	handler http.Handler
	// exam puts this version through the paper every installed world takes. The
	// second result says what of it could not be examined.
	exam func(context.Context) (string, error)
}

func (v *authorVersion) close() {
	if v != nil {
		v.process.close()
		_ = os.RemoveAll(v.dir)
	}
}

func (v *authorVersion) verifyHistory(snapshot authorSnapshot, run *entry.Request) (bool, string, error) {
	hasHistory, err := authorHistories(v.engine.Root, v.world, snapshot.files["world.json"])
	var runRoot string
	if err == nil {
		if run == nil {
			err = v.engine.VerifyAll(v.world)
		} else {
			runRoot, err = v.engine.VerifyAllForRun(v.world, run.History)
		}
	}
	if err != nil {
		return false, "", fmt.Errorf("The old ledger does not accept the new version; no history was overwritten: %w", err)
	}
	return hasHistory, runRoot, nil
}

type authorFront struct {
	host     string
	mu       sync.Mutex
	active   *authorVersion
	using    int
	checking bool
	status   authorStatus
	emit     entry.Emit
	seen     [32]byte // the save looked at last; only the watching goroutine uses it
}

func (f *authorFront) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Host != f.host || len(r.Header.Values("Origin")) > 1 || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+f.host {
		http.Error(w, "Only requests from this local page are accepted", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	status := f.status
	if r.URL.Path == "/open-status.json" && r.Method == http.MethodGet {
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(status)
		return
	}
	if f.checking && f.active != nil {
		f.mu.Unlock()
		w.Header().Set("Retry-After", "1")
		http.Error(w, "A new version is being validated read-only; try again later", http.StatusServiceUnavailable)
		return
	}
	current := f.active
	if current == nil {
		f.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/" {
			http.Error(w, "No world is open; see /open-status.json", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "No web page is available. See /open-status.json.", http.StatusNotFound)
		return
	}
	f.using++
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.using--
		f.mu.Unlock()
	}()
	current.handler.ServeHTTP(w, r)
}

// fail and the successful swap in install publish an outcome together with the
// end of the check: whoever reads it in /open-status.json is answered at once.
func (f *authorFront) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checking = false
	f.status.Error = err.Error()
}

func (f *authorFront) install(ctx context.Context, dir string, snapshot authorSnapshot, next *authorVersion) (installed, retry bool) {
	f.mu.Lock()
	if f.using != 0 {
		f.mu.Unlock()
		return false, true
	}
	f.checking = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.checking = false
		f.mu.Unlock()
	}()
	raw := snapshot.files["world.json"]
	if f.active != nil && f.active.world != next.world {
		f.fail(pack.DeclarationFieldError(raw, errors.New("id: An open world's id cannot be changed; use new to create another world in a new directory"), "id"))
		return false, false
	}
	hasHistory, _, err := next.verifyHistory(snapshot, nil)
	if errors.Is(err, chronos.ErrJournalOwned) {
		return false, true
	}
	if err != nil {
		f.fail(err)
		return false, false
	}
	latest, err := readAuthorSnapshot(dir)
	if ctx.Err() != nil || err != nil || snapshot.sum != latest.sum {
		// Another save landed during verification. What is there by the next
		// look counts as new, even if it is this very save put back.
		f.seen = [32]byte{}
		return false, false
	}
	if !hasHistory {
		// This is the only publication write. The verified candidate opens the
		// first genesis, never a replacement for a previously existing history.
		zero := 0
		err = next.engine.Do(ctx, "run", entry.Request{World: next.world, To: &zero}, func(entry.Row) error { return nil })
		if err != nil {
			f.fail(fmt.Errorf("Could not create step 0: %w", err))
			return false, false
		}
	}
	f.mu.Lock()
	previous := f.active
	f.active = next
	f.checking = false
	f.status.Revision++
	f.status.Error, f.status.Exam = "", examining(f.status.Revision)
	f.mu.Unlock()
	previous.close()
	return true, false
}

func authorHistoryRoot(dir string, create bool) (string, error) {
	histories := filepath.Join(dir, "histories")
	if create {
		if err := os.Mkdir(histories, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(histories)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("histories must be an ordinary directory inside the world")
	}
	return histories, nil
}

func authorLockPath(histories string) (string, bool, error) {
	path := filepath.Join(histories, ".open-lock")
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return path, false, nil
	case err != nil:
		return "", false, err
	case !info.Mode().IsRegular():
		return "", false, errors.New("The world's open lock is not a regular file")
	}
	return path, true, nil
}

func acquireAuthorLease(path string) (*chronos.Ledger, error) {
	lease, err := chronos.OpenPersistentLedger(path)
	if err != nil {
		return nil, fmt.Errorf("Cannot acquire an exclusive author session for this world (check whether it is already open): %w", err)
	}
	return lease, nil
}

func openAuthor(ctx context.Context, dir string, emit entry.Emit) error {
	ln, err := entry.ListenLocal(0)
	if err != nil {
		return err
	}
	defer ln.Close()
	histories, err := authorHistoryRoot(dir, true)
	if err != nil {
		return err
	}
	lockPath, _, err := authorLockPath(histories)
	if err != nil {
		return err
	}
	lease, err := acquireAuthorLease(lockPath)
	if err != nil {
		return err
	}
	defer lease.Release()
	work, err := os.MkdirTemp("", "origin-world-author-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	front := &authorFront{host: ln.Addr().String(), emit: emit}
	address := "http://" + front.host + "/"
	row := entry.Row{"v": 1, "ok": true, "type": "listening", "address": address, "origin": strings.TrimSuffix(address, "/")}
	row["url"] = address + "open-status.json"
	if err := emit(row); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	srv := &http.Server{Handler: front, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		front.watch(ctx, dir, work, histories)
	}()
	defer func() {
		cancel()
		_ = srv.Close()
		<-closed
		front.active.close()
	}()
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}

func (f *authorFront) watch(ctx context.Context, dir, work, histories string) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	f.watchSaves(ctx, dir, work, histories, func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			return true
		}
	})
}

// The first snapshot is immediate; next waits before each subsequent one.
func (f *authorFront) watchSaves(ctx context.Context, dir, work, histories string, next func() bool) {
	var pending *authorVersion
	var stop func() bool // ends the exam under way
	owed := false        // the serving version has not finished its exam
	defer func() {
		if stop != nil {
			stop()
		}
		pending.close()
	}()
	for {
		snapshot, err := readAuthorSnapshot(dir)
		switch {
		case err != nil:
			pending.close()
			pending = nil
			f.seen = [32]byte{}
			f.fail(err)
		case f.seen != snapshot.sum:
			// A save never waits for the exam of what it replaces.
			if stop != nil {
				owed, stop = !stop(), nil
			}
			pending.close()
			f.seen = snapshot.sum
			pending, err = f.candidate(ctx, work, histories, snapshot)
			if err != nil {
				f.fail(err)
			}
		}
		if pending != nil {
			installed, retry := f.install(ctx, dir, snapshot, pending)
			if !retry {
				if !installed {
					pending.close()
				}
				pending = nil
			}
			owed = owed || installed
		}
		// A save dropped for a newer one gets that one looked at first.
		if owed && pending == nil && (err != nil || f.seen == snapshot.sum) {
			stop, owed = f.examine(ctx), false
		}
		if !next() {
			return
		}
	}
}

// examine starts the exam on the version already serving. The returned stop ends
// it, waits until it has let go of the version, and says whether it had finished.
func (f *authorFront) examine(ctx context.Context) (stop func() bool) {
	f.mu.Lock()
	v, revision := f.active, f.status.Revision
	f.status.Exam = examining(revision)
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	finished := make(chan bool, 1)
	go func() { finished <- f.report(ctx, v, revision) }()
	return func() bool {
		cancel()
		return <-finished
	}
}

// report takes the exam and publishes what it found. It only warns: a red
// paper never stops an author from writing or reading their own ledgers.
func (f *authorFront) report(ctx context.Context, v *authorVersion, revision int) (finished bool) {
	limited, cancel := context.WithTimeout(ctx, authorPatience.exam)
	defer cancel()
	skipped, err := v.exam(limited)
	result := authorExam{Revision: revision, State: "passed", Message: fmt.Sprintf("Revision %d passed validation.", revision)}
	finished = ctx.Err() == nil
	switch {
	case !finished:
		result.State, result.Message = "stopped", fmt.Sprintf("Validation of revision %d did not finish: the file changed; inspect the newly saved version.", revision)
	case err != nil && limited.Err() != nil:
		result.State, result.Message = "timeout", fmt.Sprintf("Validation of revision %d did not finish within one minute; pass/fail is unknown (the ledger was still written).", revision)
	case err != nil:
		result.State, result.Message = "failed", fmt.Sprintf("Validation of revision %d failed (advisory only; the ledger was still written): %v", revision, err)
	case skipped != "":
		result.Message = fmt.Sprintf("Revision %d: %s", revision, skipped)
	}
	f.mu.Lock()
	f.status.Exam = &result
	f.mu.Unlock()
	if finished {
		_ = f.emit(entry.Row{"v": 1, "ok": true, "type": "exam", "revision": revision, "state": result.State, "passed": err == nil, "message": result.Message})
	}
	return finished
}

// authorPatience is how long a rule may take over one answer, and a version
// over its whole exam. What the author reads names both numbers, so only tests
// about the order of things, not about their pace, change them.
var authorPatience = struct{ answer, exam time.Duration }{10 * time.Second, time.Minute}

// authorFar is whether an author's world also gets the far half of the paper:
// its source read for swallowed errors, and the walk to exam.Walk. Only tests
// built with the race detector turn it off; that half is run without it.
var authorFar = true

var authorID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func (f *authorFront) candidate(ctx context.Context, work, histories string, snapshot authorSnapshot) (*authorVersion, error) {
	version, err := compileAuthorVersion(ctx, work, histories, snapshot, "")
	if err != nil {
		return nil, err
	}
	version.handler = entry.Handler(version.engine, f.host, "")
	return version, nil
}

func compileAuthorVersion(ctx context.Context, work, histories string, snapshot authorSnapshot, expectedWorld string) (*authorVersion, error) {
	dir, err := os.MkdirTemp(work, "version-")
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := snapshot.copyTo(dir); err != nil {
		return nil, err
	}
	w, err := pack.LoadDeclaration(dir, pack.World{StepUnit: "step"})
	if err != nil {
		return nil, err
	}
	raw := snapshot.files["world.json"]
	switch {
	case !authorID.MatchString(w.ID) || !filepath.IsLocal(w.ID):
		return nil, pack.DeclarationFieldError(raw, errors.New("id: Use an identifier that starts with a lowercase letter or digit, followed by lowercase letters, digits, - or _, with at most 63 characters, and is valid as a directory name"), "id")
	case expectedWorld != "" && expectedWorld != w.ID:
		return nil, entry.Invalid(fmt.Sprintf("--world %q does not match the authored world id %q", expectedWorld, w.ID))
	case w.Name == "":
		return nil, pack.DeclarationFieldError(raw, errors.New("name: Enter a world name"), "name")
	case w.Steps < 1:
		return nil, pack.DeclarationFieldError(raw, errors.New("steps: Enter a positive integer number of steps"), "steps")
	case len(w.Metrics) == 0:
		field := "quantities"
		if w.Metrics != nil && w.Declaration.Quantities == nil {
			field = "metrics"
		}
		return nil, pack.DeclarationFieldError(raw, fmt.Errorf("%s: Declare at least one displayable numeric quantity", field), field)
	case len(w.Seats) != 0:
		return nil, pack.DeclarationFieldError(raw, errors.New("seats: The local author entry does not accept model seats"), "seats")
	}
	executable, err := buildAuthor(ctx, dir, filepath.Join(work, "cache"))
	if err != nil {
		return nil, err
	}
	p, err := startAuthorProcess(ctx, executable, dir)
	if err != nil {
		return nil, err
	}
	declared := w
	bind := func(ctx context.Context, p *authorProcess) (pack.World, error) {
		w := declared
		w.BindSources = func(inputs pack.SourceInputs) (pack.SourceRules, error) {
			return p.rules(ctx, inputs, declared.Declaration), nil
		}
		return w.BindDeclaredSources()
	}
	// The exam gets a process of its own: a rule that hangs or dies under it
	// must not take down the one the page is using.
	test := func(ctx context.Context) (skipped string, _ error) {
		walk := exam.Short
		if authorFar {
			if err := exam.Swallowed(ctx, dir, authorBuildEnv(filepath.Join(work, "cache")), authorBridge); err != nil {
				return "", err
			}
			walk = exam.Walk
		}
		p, err := startAuthorProcess(ctx, executable, dir)
		if err != nil {
			return "", err
		}
		defer p.close()
		w, err := bind(ctx, p)
		if err != nil {
			return "", err
		}
		books, err := os.MkdirTemp(work, "exam-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(books)
		if len(w.Conserves) == 0 {
			skipped = "Validation passed for the checks that could run; world.json does not define conserves, so resource conservation was not checked."
		}
		return skipped, exam.World(books, w, walk)
	}
	w, err = bind(ctx, p)
	if err != nil {
		p.close()
		return nil, err
	}
	if err := checkAuthorWorld(w); err != nil {
		p.close()
		return nil, err
	}
	e := entry.Engine{Root: histories, Worlds: []func() pack.World{func() pack.World { return w }}, WorldDirs: map[string]string{w.ID: dir}}
	success = true
	return &authorVersion{dir: dir, world: w.ID, process: p, engine: e, exam: test}, nil
}

func authorHistories(root, id string, raw []byte) (bool, error) {
	worlds, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	for _, world := range worlds {
		if world.Name() != id && world.IsDir() && authorID.MatchString(world.Name()) {
			return false, pack.DeclarationFieldError(raw, fmt.Errorf("id: Existing history belongs to %s; cannot change it to %s", world.Name(), id), "id")
		}
	}
	path := filepath.Join(root, id)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("World histories must be in an ordinary directory inside the history root")
	}
	items, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if item.IsDir() && authorID.MatchString(item.Name()) {
			return true, nil
		}
	}
	return false, nil
}
