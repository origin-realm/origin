package readport

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type staticAsset struct {
	data        []byte
	contentType string
}

// LoadStatic freezes the explicitly selected page and assets into a read-only
// handler. It never opens a filesystem path in response to a request. Page
// changes need a new handler, so a later file or symlink replacement cannot
// change the set of published bytes.
func LoadStatic(root, entry string, assets []string) (http.Handler, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("static: a page root is required")
	}
	resolvedRoot, err := filepath.Abs(root)
	if err == nil {
		resolvedRoot, err = filepath.EvalSymlinks(resolvedRoot)
	}
	if err != nil {
		return nil, fmt.Errorf("static: resolve page root: %w", err)
	}
	info, err := os.Stat(resolvedRoot)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("static: page root must be an existing directory")
	}
	if err := staticName(entry); err != nil {
		return nil, err
	}
	if ext := strings.ToLower(path.Ext(entry)); ext != ".html" && ext != ".htm" {
		return nil, fmt.Errorf("static: entry must be an HTML page")
	}
	page, err := readStaticAsset(resolvedRoot, entry)
	if err != nil {
		return nil, err
	}
	routes := map[string]staticAsset{
		"/":           page,
		"/index.html": page,
		"/" + entry:   page,
	}
	for _, name := range assets {
		if err := staticName(name); err != nil {
			return nil, err
		}
		if name == entry {
			continue
		}
		if _, exists := routes["/"+name]; exists {
			return nil, fmt.Errorf("static: duplicate or reserved page route %q", name)
		}
		asset, err := readStaticAsset(resolvedRoot, name)
		if err != nil {
			return nil, err
		}
		routes["/"+name] = asset
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Do not clean paths or decode a second time. A noncanonical escaped
		// spelling must not become an alias for an approved route.
		canonical := (&url.URL{Path: r.URL.Path}).EscapedPath()
		asset, exists := routes[r.URL.Path]
		if !exists || r.URL.EscapedPath() != canonical {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", asset.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(asset.data)))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Queries can cache-bust a selected asset, but never select a file.
		_, _ = w.Write(asset.data)
	}), nil
}

func staticName(name string) error {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:?#%") {
		return fmt.Errorf("static: expected a relative slash-separated asset name")
	}
	for _, component := range strings.Split(name, "/") {
		if strings.HasPrefix(component, ".") || strings.IndexFunc(component, unicode.IsControl) >= 0 {
			return fmt.Errorf("static: hidden or control-character names are not page assets")
		}
	}
	if name == "earth" || strings.HasPrefix(name, "earth/") {
		return fmt.Errorf("static: the earth API route is reserved")
	}
	if _, ok := staticContentTypes[strings.ToLower(path.Ext(name))]; !ok {
		return fmt.Errorf("static: unsupported page asset format for %q", name)
	}
	return nil
}

// Intentionally excludes configuration, journal, checkpoint, credential and
// source-data formats. Only reviewed browser presentation assets belong here.
var staticContentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".wasm":  "application/wasm",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".avif":  "image/avif",
	".ico":   "image/vnd.microsoft.icon",
	".svg":   "image/svg+xml",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
}

func staticWithin(root, filename string) bool {
	relative, err := filepath.Rel(root, filename)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func readStaticAsset(root, name string) (staticAsset, error) {
	selected := filepath.Join(root, filepath.FromSlash(name))
	resolved, err := filepath.EvalSymlinks(selected)
	if err != nil || !staticWithin(root, resolved) {
		return staticAsset{}, fmt.Errorf("static: asset %q must resolve inside the page root", name)
	}
	file, err := os.Open(resolved)
	if err != nil {
		return staticAsset{}, fmt.Errorf("static: open approved asset %q: %w", name, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return staticAsset{}, fmt.Errorf("static: asset %q must be a regular file", name)
	}
	// Recheck the selected path after opening, before reading. This catches a
	// replaced link or ancestor, and the frozen result needs no later path I/O.
	confirmed, err := filepath.EvalSymlinks(selected)
	if err != nil || !staticWithin(root, confirmed) {
		return staticAsset{}, fmt.Errorf("static: asset %q changed its location while loading", name)
	}
	confirmedInfo, err := os.Stat(confirmed)
	if err != nil || !os.SameFile(info, confirmedInfo) {
		return staticAsset{}, fmt.Errorf("static: asset %q changed while loading", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, info.Size()+1))
	if err != nil {
		return staticAsset{}, fmt.Errorf("static: read approved asset %q: %w", name, err)
	}
	finalInfo, err := file.Stat()
	if err != nil || int64(len(data)) != info.Size() || finalInfo.Size() != info.Size() || !finalInfo.ModTime().Equal(info.ModTime()) {
		return staticAsset{}, fmt.Errorf("static: asset %q changed while reading", name)
	}
	return staticAsset{data: data, contentType: staticContentTypes[strings.ToLower(path.Ext(name))]}, nil
}
