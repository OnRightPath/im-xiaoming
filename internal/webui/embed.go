package webui

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func init() {
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".bcmap", "application/octet-stream")
	_ = mime.AddExtensionType(".woff2", "font/woff2")
}

//go:embed all:dist
var embeddedDist embed.FS

// Handler serves the SPA from diskDir when provided and present, otherwise from go:embed.
func Handler(diskDir string) http.Handler {
	var root fs.FS
	if diskDir != "" {
		if st, err := os.Stat(filepath.Join(diskDir, "index.html")); err == nil && !st.IsDir() {
			root = os.DirFS(diskDir)
		}
	}
	if root == nil {
		sub, err := fs.Sub(embeddedDist, "dist")
		if err == nil {
			root = sub
		}
	}
	fileSrv := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p == "" || p == "." || p == "index.html" {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			p = "index.html"
		}
		if f, err := root.Open(p); err == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					if strings.HasSuffix(p, ".woff2") {
						w.Header().Set("Access-Control-Allow-Origin", "*")
					}
				}
				if strings.HasPrefix(p, "dl/") {
					w.Header().Set("Cache-Control", "no-store")
					contentType := "application/octet-stream"
					if strings.HasSuffix(p, ".tar.gz") {
						contentType = "application/gzip"
					}
					w.Header().Set("Content-Type", contentType)
					w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
				}
				fileSrv.ServeHTTP(w, r)
				return
			}
		}
		// Stale assets and missing downloads must never resolve to the SPA document.
		if p == "assets" || strings.HasPrefix(p, "assets/") || p == "dl" || strings.HasPrefix(p, "dl/") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		// SPA fallback to index.html
		raw, err := fs.ReadFile(root, "index.html")
		if err != nil {
			http.Error(w, "im 小明 frontend bundle not built yet", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})
}
