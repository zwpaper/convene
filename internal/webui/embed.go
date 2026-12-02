package webui

import (
	"bytes"
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var distFS embed.FS

// Handler returns an http.Handler serving the embedded Web UI SPA when built
// assets (dist/index.html) are present. If no assets are embedded, it returns
// (nil, false).
func Handler() (http.Handler, bool) {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil, false
	}
	return newHandler(sub)
}

func newHandler(dist fs.FS) (http.Handler, bool) {
	if dist == nil {
		return nil, false
	}
	info, err := fs.Stat(dist, "index.html")
	if err != nil || info.IsDir() {
		return nil, false
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		reqPath := path.Clean("/" + r.URL.Path)
		relPath := strings.TrimPrefix(reqPath, "/")

		if relPath == "" || relPath == "index.html" {
			serveIndex(w, r, dist)
			return
		}

		// Never expose placeholder dotfiles such as .gitkeep.
		if !isHiddenPath(relPath) {
			if fInfo, err := fs.Stat(dist, relPath); err == nil && !fInfo.IsDir() {
				if strings.HasPrefix(reqPath, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				serveFSFile(w, r, dist, relPath, fInfo)
				return
			}
		}

		if reqPath == "/assets" || strings.HasPrefix(reqPath, "/assets/") {
			http.NotFound(w, r)
			return
		}

		serveIndex(w, r, dist)
	}), true
}

func isHiddenPath(relPath string) bool {
	for _, seg := range strings.Split(relPath, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func serveIndex(w http.ResponseWriter, r *http.Request, dist fs.FS) {
	info, err := fs.Stat(dist, "index.html")
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	serveFSFile(w, r, dist, "index.html", info)
}

func serveFSFile(w http.ResponseWriter, r *http.Request, dist fs.FS, name string, info fs.FileInfo) {
	f, err := dist.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
		return
	}

	data, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	var modTime time.Time
	if info != nil {
		modTime = info.ModTime()
	}
	http.ServeContent(w, r, path.Base(name), modTime, bytes.NewReader(data))
}
