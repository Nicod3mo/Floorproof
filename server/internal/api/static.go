package api

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// staticHandler serves the built web UI. Files that exist are served as is;
// other extension-less paths, such as / and /r/<id>, get index.html so the
// single-page app can route them.
type staticHandler struct {
	fsys  fs.FS
	files http.Handler
}

func newStaticHandler(dir string) *staticHandler {
	// os.DirFS refuses names that are not local paths: ".." elements,
	// absolute paths and, on Windows, backslashes, drive letters and
	// reserved names.
	fsys := os.DirFS(dir)
	return &staticHandler{fsys: fsys, files: http.FileServerFS(fsys)}
}

func (h *staticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// ServeMux cleans the escaped path only, so an encoded "%2e%2e" can still
	// spell ".." in r.URL.Path. Clean again, rooted, so no ".." survives.
	name := path.Clean("/" + r.URL.Path)[1:]
	if name != "" {
		if info, err := fs.Stat(h.fsys, name); err == nil && info.Mode().IsRegular() {
			if strings.HasPrefix(name, "assets/") {
				// Vite fingerprints everything it emits under assets/.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			// FileServerFS serves path.Clean(r.URL.Path): the file just found.
			h.files.ServeHTTP(w, r)
			return
		}
		if path.Ext(name) != "" {
			// A missing file (a stale asset, a typo), not an app route:
			// answering index.html here would hand HTML to a script tag.
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-cache") // pick up new deployments
	http.ServeFileFS(w, r, h.fsys, "index.html")
}
