package transport_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
)

func buildMinimalDocxBytes(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestTransport_UniversalFileRenderingEndpoints(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "preview-pass-123"
	cfg.SandboxMode = "strict"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// Login as admin.
	loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var loginRes struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginRes))
	_ = resp.Body.Close()

	wsDir := filepath.Join(cfg.WorkspaceBaseDir, cfg.BootstrapAdmin)
	require.NoError(t, os.MkdirAll(wsDir, 0o755))

	// Seed diverse test files in ws-default.
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "sample.pdf"), []byte("%PDF-1.4\n%%EOF\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "report.docx"), buildMinimalDocxBytes(t, "Hello Word Render"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "slides.pptx"), []byte("fake-pptx"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "data.csv"), []byte("name,score\nAlice,98\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "opaque.custom"), []byte{0x00, 0x01, 0x02, 0x03, 0xff}, 0o644))

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zf, _ := zw.Create("inside.txt")
	_, _ = zf.Write([]byte("zipped"))
	_ = zw.Close()
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "bundle.zip"), zipBuf.Bytes(), 0o644))

	queryFile := func(name string) map[string]any {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/file?workspaceId=ws-default&path="+name, nil)
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		require.Equal(t, http.StatusOK, r.StatusCode, name)
		var out map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&out))
		return out
	}

	// File saving uses the same byte limit as preview, including CSV and
	// content whose JSON representation exceeds the command body's limit.
	for _, name := range []string{"long.txt", "long.csv"} {
		t.Run(name, func(t *testing.T) {
			content := bytes.Repeat([]byte("abc,def\n"), 640*1024)
			path := filepath.Join(wsDir, name)
			require.NoError(t, os.WriteFile(path, content, 0600))
			meta := queryFile(name)
			require.Equal(t, false, meta["readOnly"])
			url := srv.URL + "/api/workspace/text?workspaceId=ws-default&path=" + name + "&version=" + meta["version"].(string)
			save := func(data []byte) int {
				req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+loginRes.Token)
				req.Header.Set("Content-Type", "application/octet-stream")
				resp, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				return resp.StatusCode
			}
			edited := append(content, []byte("\"\\\n")...)
			require.Equal(t, http.StatusOK, save(edited))
			require.Equal(t, http.StatusConflict, save([]byte("stale")))
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(edited, actual))
		})
	}

	// 1. PDF classification + raw framing headers (must NOT be X-Frame-Options: DENY!)
	pdfMeta := queryFile("sample.pdf")
	require.Equal(t, "pdf", pdfMeta["kind"])
	rawReq, _ := http.NewRequest(http.MethodGet, srv.URL+pdfMeta["rawUrl"].(string), nil)
	rawReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	rawResp, err := http.DefaultClient.Do(rawReq)
	require.NoError(t, err)
	_ = rawResp.Body.Close()
	require.Equal(t, http.StatusOK, rawResp.StatusCode)
	require.Equal(t, "SAMEORIGIN", rawResp.Header.Get("X-Frame-Options"))
	require.Contains(t, rawResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'")
	require.Contains(t, rawResp.Header.Get("Content-Type"), "application/pdf")

	// 2. DOCX classification includes document model, rawUrl, and previewUrl (when LibreOffice is present).
	docxMeta := queryFile("report.docx")
	require.Equal(t, "docx", docxMeta["kind"])
	require.NotNil(t, docxMeta["document"])
	require.NotEmpty(t, docxMeta["rawUrl"])
	if previewURL, ok := docxMeta["previewUrl"].(string); ok && previewURL != "" {
		pvReq, _ := http.NewRequest(http.MethodGet, srv.URL+previewURL, nil)
		pvReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
		pvResp, err := http.DefaultClient.Do(pvReq)
		require.NoError(t, err)
		pvBytes, _ := io.ReadAll(pvResp.Body)
		_ = pvResp.Body.Close()
		require.Equal(t, http.StatusOK, pvResp.StatusCode)
		require.Equal(t, "SAMEORIGIN", pvResp.Header.Get("X-Frame-Options"))
		require.Contains(t, pvResp.Header.Get("Content-Type"), "application/pdf")
		require.True(t, bytes.HasPrefix(pvBytes, []byte("%PDF-")))
	}

	// 3. Office PPTX classified as office.
	pptxMeta := queryFile("slides.pptx")
	require.Equal(t, "office", pptxMeta["kind"])
	require.Equal(t, "pptx", pptxMeta["format"])

	// 4. CSV classified as spreadsheet with inline text content for source/edit toggle.
	csvMeta := queryFile("data.csv")
	require.Equal(t, "spreadsheet", csvMeta["kind"])
	require.Equal(t, "csv", csvMeta["format"])
	require.Contains(t, csvMeta["content"], "Alice,98")

	// 5. SVG classified as text so WebSurface renders it safely in preview-sandbox.html.
	svgMeta := queryFile("icon.svg")
	require.Equal(t, "text", svgMeta["kind"])
	require.Contains(t, svgMeta["content"], "<svg")

	// 6. Archive ZIP inspected safely and downloadable as attachment.
	zipMeta := queryFile("bundle.zip")
	require.Equal(t, "archive", zipMeta["kind"])
	arcObj := zipMeta["archive"].(map[string]any)
	require.Equal(t, "zip", arcObj["format"])
	require.Equal(t, float64(1), arcObj["total"])

	zipDlReq, _ := http.NewRequest(http.MethodGet, srv.URL+zipMeta["rawUrl"].(string)+"&download=1", nil)
	zipDlReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	zipDlResp, err := http.DefaultClient.Do(zipDlReq)
	require.NoError(t, err)
	zipDlBytes, err := io.ReadAll(zipDlResp.Body)
	_ = zipDlResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, zipDlResp.StatusCode)
	require.Contains(t, zipDlResp.Header.Get("Content-Disposition"), "attachment")
	require.Contains(t, zipDlResp.Header.Get("Content-Disposition"), "bundle.zip")
	require.Equal(t, zipBuf.Bytes(), zipDlBytes)

	// 7. Unknown binary file detected via NUL-byte sniffing (never dumped as garbled text).
	binMeta := queryFile("opaque.custom")
	require.Equal(t, "binary", binMeta["kind"])
}
