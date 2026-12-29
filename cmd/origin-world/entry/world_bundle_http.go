package entry

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

const bundleReadHeader = "X-Origin-Read"
const bundleReadValue = "bundle"

// ServeWorldBundle exposes only a checked bundle's read-only JSON endpoints.
func ServeWorldBundle(ctx context.Context, bundle *WorldBundle, emit Emit) error {
	if bundle == nil {
		return bundleUnreadable()
	}
	route := "/leaf/0"
	if bundle.excerpt != nil {
		route = "/excerpt"
	}
	return serveLoopback(ctx, 0, "", route, func(host, origin string) http.Handler {
		return worldBundleHandler(bundle, host, origin)
	}, func(row Row) error {
		row["headers"] = map[string]string{bundleReadHeader: bundleReadValue}
		return emit(row)
	})
}

func worldBundleHandler(bundle *WorldBundle, host, origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", pagePolicy)
		sources := r.Header.Values("Origin")
		if r.Host != host || len(sources) > 1 || len(sources) == 1 && sources[0] != origin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if bundle.excerpt != nil && r.URL.Path == "/excerpt" {
			if !bundleReadAllowed(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(bundle.excerpt)
			return
		}
		kind, point, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if bundle.excerpt == nil && ok && (kind == "leaf" || kind == "pair") {
			if !bundleReadAllowed(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			at, err := strconv.Atoi(point)
			if err != nil || strconv.Itoa(at) != point || !bundle.hasFrame(at, kind == "pair") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			frame, err := bundle.frame(at, kind == "pair")
			if err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(frame)
			return
		}
		http.Error(w, "No bundle web page is available. Use the read-only JSON URL and headers from the startup receipt.", http.StatusNotFound)
	})
}

func bundleReadAllowed(r *http.Request) bool {
	sites, heads := r.Header.Values("Sec-Fetch-Site"), r.Header.Values(bundleReadHeader)
	return len(heads) == 1 && heads[0] == bundleReadValue && (len(sites) == 0 || len(sites) == 1 && sites[0] == "same-origin")
}
