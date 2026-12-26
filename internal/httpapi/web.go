package httpapi

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// The exported site is identical everywhere. This marker, added only by the
// local service, is what turns the live controls on.
var localMarker = []byte(`<head><script>window.__RUSH_LOCAL__=true</script>`)

const contentPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

func (s *Server) site(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "This path does not accept that method.", false)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || strings.HasSuffix(r.URL.Path, "/") {
		name = path.Join(name, "index.html")
	}
	if s.Web == nil || strings.HasPrefix(name, "v1/") || strings.HasPrefix(name, "local/") || !fs.ValidPath(name) {
		s.notFound(w, r)
		return
	}
	if !strings.HasSuffix(name, ".html") {
		if info, err := fs.Stat(s.Web, name); err != nil || info.IsDir() {
			s.notFound(w, r)
			return
		}
		if strings.HasPrefix(name, "_next/static/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeFileFS(w, r, s.Web, name)
		return
	}
	page, err := fs.ReadFile(s.Web, name)
	if err != nil {
		s.notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentPolicy)
	w.Write(bytes.Replace(page, []byte("<head>"), localMarker, 1))
}
