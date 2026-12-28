package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestHandlerCachesHashedFontAssets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "inter-latin-vf-abc123.woff2"), []byte("wOF2test"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := Handler(dir)
	req := httptest.NewRequest(http.MethodGet, "/assets/inter-latin-vf-abc123.woff2", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control: %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("unexpected CORS header: %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "font/woff2" {
		t.Fatalf("unexpected Content-Type: %q", got)
	}
}

func TestNodeDownloadIsAttachmentAndMissingFileIsNotSPA(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "dl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dl", "im-node-darwin-arm64.tar.gz"), []byte("gzip-archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dl", "im-node-windows-amd64.exe"), []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/im-node-darwin-arm64.tar.gz", nil))
	if rec.Code != http.StatusOK ||
		rec.Body.String() != "gzip-archive" ||
		rec.Header().Get("Content-Type") != "application/gzip" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename=im-node-darwin-arm64.tar.gz` ||
		rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected tar.gz download response: %d %v", rec.Code, rec.Header())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/im-node-windows-amd64.exe", nil))
	if rec.Code != http.StatusOK ||
		rec.Body.String() != "binary" ||
		rec.Header().Get("Content-Type") != "application/octet-stream" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename=im-node-windows-amd64.exe` ||
		rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected exe download response: %d %v", rec.Code, rec.Header())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/im-node-plan9-amd64", nil))
	if rec.Code != http.StatusNotFound || rec.Body.String() == "<!doctype html>" {
		t.Fatalf("missing download served SPA: %d", rec.Code)
	}
}

func TestMissingChunkDoesNotServeSPA(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	for _, path := range []string{"/assets/SpreadsheetSurface-old.js?v=1", "/assets/old.css", "/files/report"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if path == "/files/report" {
			if rec.Code != 200 || rec.Body.String() != "<!doctype html>" {
				t.Fatal("SPA fallback broken")
			}
		} else if rec.Code != 404 || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
}

func TestDirectoriesNeverServeListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "secret.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := Handler(dir)
	for _, reqPath := range []string{"/assets/", "/assets", "/assets/nested/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, reqPath, nil))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 404 no-store, got %d %v body=%q", reqPath, rec.Code, rec.Header(), rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html>" {
		t.Fatalf("/docs/: expected SPA fallback, got %d body=%q", rec.Code, rec.Body.String())
	}
}
