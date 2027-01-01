package transport_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
)

func TestTransport_WorkspaceCreateFolderAndUpload(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "test-admin-pass-123"
	cfg.SandboxMode = "strict"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// Login as admin to obtain bearer token and session cookie.
	loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cookies := resp.Cookies()
	var loginRes struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginRes))
	_ = resp.Body.Close()

	postCmd := func(cmdType string, payload map[string]any) (*http.Response, map[string]any) {
		body, _ := json.Marshal(map[string]any{"type": cmdType, "payload": payload})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r, out
	}

	// 1. Registering a workspace with name="工作" and empty path must create <WorkspaceRoot>/工作 (NOT the entire root).
	wsResp, wsOut := postCmd("workspace.register", map[string]any{"name": "工作", "path": ""})
	require.Equal(t, http.StatusOK, wsResp.StatusCode)
	wsID, _ := wsOut["id"].(string)
	wsPath, _ := wsOut["path"].(string)
	require.NotEmpty(t, wsID)
	expectedWsPath := filepath.Join(cfg.WorkspaceBaseDir, cfg.BootstrapAdmin, "工作")
	require.Equal(t, expectedWsPath, wsPath)
	st, err := os.Stat(expectedWsPath)
	require.NoError(t, err)
	require.True(t, st.IsDir())

	// Path traversal in workspace name alone must be rejected.
	badWsResp, _ := postCmd("workspace.register", map[string]any{"name": "../escape", "path": ""})
	require.Equal(t, http.StatusBadRequest, badWsResp.StatusCode)

	// 2. Create nested folder inside the new workspace.
	dirResp, _ := postCmd("workspace.dir.create", map[string]any{"workspaceId": wsID, "path": "资料/第一周"})
	require.Equal(t, http.StatusOK, dirResp.StatusCode)
	dirStat, err := os.Stat(filepath.Join(expectedWsPath, "资料", "第一周"))
	require.NoError(t, err)
	require.True(t, dirStat.IsDir())

	// Path traversal in workspace.dir.create must be rejected.
	badDirResp, _ := postCmd("workspace.dir.create", map[string]any{"workspaceId": wsID, "path": "../../escape"})
	require.Equal(t, http.StatusForbidden, badDirResp.StatusCode)

	// 3. Upload multiple files into 资料/第一周 via /api/workspace/upload.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	require.NoError(t, mw.WriteField("workspaceId", wsID))
	require.NoError(t, mw.WriteField("dir", "资料/第一周"))

	p1, err := mw.CreateFormFile("files", "report.txt")
	require.NoError(t, err)
	_, err = io.WriteString(p1, "hello upload 1")
	require.NoError(t, err)

	p2, err := mw.CreateFormFile("files", "data.bin")
	require.NoError(t, err)
	_, err = p2.Write([]byte{0x00, 0x01, 0x02, 0xff})
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &buf)
	upReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, upResp.StatusCode)
	var upOut struct {
		OK       bool `json:"ok"`
		Uploaded []struct {
			Name string `json:"name"`
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"uploaded"`
	}
	require.NoError(t, json.NewDecoder(upResp.Body).Decode(&upOut))
	_ = upResp.Body.Close()
	require.True(t, upOut.OK)
	require.Len(t, upOut.Uploaded, 2)
	require.Equal(t, "资料/第一周/report.txt", upOut.Uploaded[0].Path)

	got1, err := os.ReadFile(filepath.Join(expectedWsPath, "资料", "第一周", "report.txt"))
	require.NoError(t, err)
	require.Equal(t, "hello upload 1", string(got1))
	got2, err := os.ReadFile(filepath.Join(expectedWsPath, "资料", "第一周", "data.bin"))
	require.NoError(t, err)
	require.Equal(t, []byte{0x00, 0x01, 0x02, 0xff}, got2)

	// 4. Upload with escaping dir must be rejected with 403.
	var badBuf bytes.Buffer
	badMw := multipart.NewWriter(&badBuf)
	_ = badMw.WriteField("workspaceId", wsID)
	_ = badMw.WriteField("dir", "../outside")
	bp, _ := badMw.CreateFormFile("files", "evil.txt")
	_, _ = io.WriteString(bp, "nope")
	_ = badMw.Close()
	badUpReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &badBuf)
	badUpReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	badUpReq.Header.Set("Content-Type", badMw.FormDataContentType())
	badUpResp, err := http.DefaultClient.Do(badUpReq)
	require.NoError(t, err)
	_ = badUpResp.Body.Close()
	require.Equal(t, http.StatusForbidden, badUpResp.StatusCode)

	// 5. Cross-origin cookie upload must be rejected (CSRF defense).
	var csrfBuf bytes.Buffer
	csrfMw := multipart.NewWriter(&csrfBuf)
	_ = csrfMw.WriteField("workspaceId", wsID)
	cp, _ := csrfMw.CreateFormFile("files", "csrf.txt")
	_, _ = io.WriteString(cp, "nope")
	_ = csrfMw.Close()
	csrfReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &csrfBuf)
	csrfReq.AddCookie(cookies[0])
	csrfReq.Header.Set("Origin", "https://evil.example.com")
	csrfReq.Header.Set("Content-Type", csrfMw.FormDataContentType())
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	require.NoError(t, err)
	_ = csrfResp.Body.Close()
	require.Equal(t, http.StatusForbidden, csrfResp.StatusCode)

	// 6. [T-11] Multipart upload with workspaceId/dir AFTER file parts and no URL params must be
	// rejected cleanly without writing into the default workspace root.
	var lateBuf bytes.Buffer
	lateMw := multipart.NewWriter(&lateBuf)
	lp, err := lateMw.CreateFormFile("files", "misrouted.txt")
	require.NoError(t, err)
	_, err = io.WriteString(lp, "must not land in default root")
	require.NoError(t, err)
	require.NoError(t, lateMw.WriteField("workspaceId", wsID))
	require.NoError(t, lateMw.WriteField("dir", "资料/第一周"))
	require.NoError(t, lateMw.Close())

	lateReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &lateBuf)
	lateReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	lateReq.Header.Set("Content-Type", lateMw.FormDataContentType())
	lateResp, err := http.DefaultClient.Do(lateReq)
	require.NoError(t, err)
	_ = lateResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, lateResp.StatusCode)

	defaultRoot := filepath.Join(cfg.WorkspaceBaseDir, cfg.BootstrapAdmin)
	_, err = os.Stat(filepath.Join(defaultRoot, "misrouted.txt"))
	require.True(t, os.IsNotExist(err), "late-metadata upload must not write into default workspace root")
	_, err = os.Stat(filepath.Join(expectedWsPath, "资料", "第一周", "misrouted.txt"))
	require.True(t, os.IsNotExist(err), "late-metadata upload must not write into target workspace")

	// 7. [T-11] Query params + conflicting late dir field after file must reject and report committed file.
	var conflictBuf bytes.Buffer
	conflictMw := multipart.NewWriter(&conflictBuf)
	cp1, err := conflictMw.CreateFormFile("files", "before-conflict.txt")
	require.NoError(t, err)
	_, err = io.WriteString(cp1, "saved first")
	require.NoError(t, err)
	require.NoError(t, conflictMw.WriteField("dir", "other-dir"))
	require.NoError(t, conflictMw.Close())

	conflictReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload?workspaceId="+wsID, &conflictBuf)
	conflictReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	conflictReq.Header.Set("Content-Type", conflictMw.FormDataContentType())
	conflictResp, err := http.DefaultClient.Do(conflictReq)
	require.NoError(t, err)
	var conflictOut struct {
		OK       bool `json:"ok"`
		Partial  bool `json:"partial"`
		Uploaded []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"uploaded"`
	}
	require.NoError(t, json.NewDecoder(conflictResp.Body).Decode(&conflictOut))
	_ = conflictResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, conflictResp.StatusCode)
	require.False(t, conflictOut.OK)
	require.True(t, conflictOut.Partial)
	require.Len(t, conflictOut.Uploaded, 1)
	require.Equal(t, "before-conflict.txt", conflictOut.Uploaded[0].Name)

	// 8. [T-21] Two-file upload where second file fails reports the first committed file explicitly.
	var partialBuf bytes.Buffer
	partialMw := multipart.NewWriter(&partialBuf)
	require.NoError(t, partialMw.WriteField("workspaceId", wsID))
	pf1, err := partialMw.CreateFormFile("files", "first-ok.txt")
	require.NoError(t, err)
	_, err = io.WriteString(pf1, "ok content")
	require.NoError(t, err)
	pf2, err := partialMw.CreateFormFile("files", "..")
	require.NoError(t, err)
	_, err = io.WriteString(pf2, "bad name")
	require.NoError(t, err)
	require.NoError(t, partialMw.Close())

	partialReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &partialBuf)
	partialReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	partialReq.Header.Set("Content-Type", partialMw.FormDataContentType())
	partialResp, err := http.DefaultClient.Do(partialReq)
	require.NoError(t, err)
	var partialOut struct {
		OK       bool `json:"ok"`
		Partial  bool `json:"partial"`
		Uploaded []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"uploaded"`
	}
	require.NoError(t, json.NewDecoder(partialResp.Body).Decode(&partialOut))
	_ = partialResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, partialResp.StatusCode)
	require.False(t, partialOut.OK)
	require.True(t, partialOut.Partial)
	require.Len(t, partialOut.Uploaded, 1)
	require.Equal(t, "first-ok.txt", partialOut.Uploaded[0].Name)

	t.Run("normalized duplicate keeps first committed file", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		require.NoError(t, mw.WriteField("workspaceId", wsID))
		for i, name := range []string{"one/shared.txt", `two\shared.txt`} {
			part, err := mw.CreateFormFile("files", name)
			require.NoError(t, err)
			_, err = io.WriteString(part, []string{"first", "second"}[i])
			require.NoError(t, err)
		}
		require.NoError(t, mw.Close())
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &body)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusConflict, resp.StatusCode)
		var result struct {
			Partial  bool
			Uploaded []struct{ Path string }
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		require.True(t, result.Partial)
		require.Len(t, result.Uploaded, 1)
		require.Equal(t, "shared.txt", result.Uploaded[0].Path)
		data, err := os.ReadFile(filepath.Join(expectedWsPath, "shared.txt"))
		require.NoError(t, err)
		require.Equal(t, "first", string(data))
	})

	t.Run("unique=1 assigns random image names and avoids overwriting across batches", func(t *testing.T) {
		uploadUnique := func(files []struct {
			name string
			body string
		}) (int, []struct {
			Name string `json:"name"`
			Path string `json:"path"`
			Size int64  `json:"size"`
		}) {
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			require.NoError(t, mw.WriteField("workspaceId", wsID))
			require.NoError(t, mw.WriteField("dir", "uploads"))
			require.NoError(t, mw.WriteField("unique", "1"))
			for _, f := range files {
				part, err := mw.CreateFormFile("files", f.name)
				require.NoError(t, err)
				_, err = io.WriteString(part, f.body)
				require.NoError(t, err)
			}
			require.NoError(t, mw.Close())
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload?workspaceId="+wsID+"&dir=uploads&unique=1", &body)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+loginRes.Token)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			var out struct {
				OK       bool `json:"ok"`
				Uploaded []struct {
					Name string `json:"name"`
					Path string `json:"path"`
					Size int64  `json:"size"`
				} `json:"uploaded"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
			return resp.StatusCode, out.Uploaded
		}

		// Same-batch duplicate clipboard images both succeed with distinct random names.
		status, firstBatch := uploadUnique([]struct {
			name string
			body string
		}{
			{name: "image.png", body: "png-one"},
			{name: "image.png", body: "png-two"},
		})
		require.Equal(t, http.StatusOK, status)
		require.Len(t, firstBatch, 2)
		require.NotEqual(t, firstBatch[0].Path, firstBatch[1].Path)
		for _, item := range firstBatch {
			require.True(t, strings.HasPrefix(item.Name, "img-"), "expected random img- prefix, got %q", item.Name)
			require.True(t, strings.HasSuffix(item.Name, ".png"))
			require.Equal(t, "uploads/"+item.Name, item.Path)
		}

		// Subsequent upload of image.png gets a third distinct random name without overwriting earlier images.
		status, secondBatch := uploadUnique([]struct {
			name string
			body string
		}{
			{name: "image.png", body: "png-three"},
		})
		require.Equal(t, http.StatusOK, status)
		require.Len(t, secondBatch, 1)
		require.NotEqual(t, firstBatch[0].Path, secondBatch[0].Path)
		require.NotEqual(t, firstBatch[1].Path, secondBatch[0].Path)

		got1, err := os.ReadFile(filepath.Join(expectedWsPath, filepath.FromSlash(firstBatch[0].Path)))
		require.NoError(t, err)
		require.Equal(t, "png-one", string(got1))
		got2, err := os.ReadFile(filepath.Join(expectedWsPath, filepath.FromSlash(firstBatch[1].Path)))
		require.NoError(t, err)
		require.Equal(t, "png-two", string(got2))
		got3, err := os.ReadFile(filepath.Join(expectedWsPath, filepath.FromSlash(secondBatch[0].Path)))
		require.NoError(t, err)
		require.Equal(t, "png-three", string(got3))

		// Pre-randomized image name is preserved when free, and re-randomized on disk collision.
		status, fixed1 := uploadUnique([]struct {
			name string
			body string
		}{{name: "img-deadbeef.png", body: "fixed-a"}})
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "uploads/img-deadbeef.png", fixed1[0].Path)

		status, fixed2 := uploadUnique([]struct {
			name string
			body string
		}{{name: "img-deadbeef.png", body: "fixed-b"}})
		require.Equal(t, http.StatusOK, status)
		require.NotEqual(t, "uploads/img-deadbeef.png", fixed2[0].Path)
		require.True(t, strings.HasPrefix(fixed2[0].Name, "img-"))
		gotFixedA, err := os.ReadFile(filepath.Join(expectedWsPath, "uploads", "img-deadbeef.png"))
		require.NoError(t, err)
		require.Equal(t, "fixed-a", string(gotFixedA))
		gotFixedB, err := os.ReadFile(filepath.Join(expectedWsPath, filepath.FromSlash(fixed2[0].Path)))
		require.NoError(t, err)
		require.Equal(t, "fixed-b", string(gotFixedB))

		// Non-image files keep original name on first upload and append random suffix on collision.
		status, txt1 := uploadUnique([]struct {
			name string
			body string
		}{{name: "notes.txt", body: "v1"}})
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "uploads/notes.txt", txt1[0].Path)

		status, txt2 := uploadUnique([]struct {
			name string
			body string
		}{{name: "notes.txt", body: "v2"}})
		require.Equal(t, http.StatusOK, status)
		require.NotEqual(t, "uploads/notes.txt", txt2[0].Path)
		require.True(t, strings.HasPrefix(txt2[0].Name, "notes-"))
		require.True(t, strings.HasSuffix(txt2[0].Name, ".txt"))
		gotV1, err := os.ReadFile(filepath.Join(expectedWsPath, "uploads", "notes.txt"))
		require.NoError(t, err)
		require.Equal(t, "v1", string(gotV1))
		gotV2, err := os.ReadFile(filepath.Join(expectedWsPath, filepath.FromSlash(txt2[0].Path)))
		require.NoError(t, err)
		require.Equal(t, "v2", string(gotV2))

		// Conflicting late unique field after file part must be rejected cleanly.
		var lateBuf bytes.Buffer
		lateMw := multipart.NewWriter(&lateBuf)
		lp, err := lateMw.CreateFormFile("files", "late-check.txt")
		require.NoError(t, err)
		_, err = io.WriteString(lp, "ok")
		require.NoError(t, err)
		require.NoError(t, lateMw.WriteField("unique", "0"))
		require.NoError(t, lateMw.Close())
		lateReq, err := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload?workspaceId="+wsID+"&dir=uploads&unique=1", &lateBuf)
		require.NoError(t, err)
		lateReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
		lateReq.Header.Set("Content-Type", lateMw.FormDataContentType())
		lateResp, err := http.DefaultClient.Do(lateReq)
		require.NoError(t, err)
		_ = lateResp.Body.Close()
		require.Equal(t, http.StatusBadRequest, lateResp.StatusCode)
	})
}

// [T-20] Reconnecting to /api/stream with afterSeq ahead of snapshotSeq must emit EventControlResync
// and close the stream; invalid afterSeq must be rejected with HTTP 400.
func TestTransport_EventStreamFutureCursorTriggersResync(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "test-admin-pass-123"
	cfg.SandboxMode = "disabled"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var loginRes struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginRes))
	_ = resp.Body.Close()

	headers := http.Header{
		"Authorization": []string{"Bearer " + loginRes.Token},
		"Origin":        []string{srv.URL},
	}

	// 1. Non-numeric afterSeq is rejected with 400 before upgrade.
	badURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/stream?afterSeq=not-a-number"
	_, badResp, dialErr := websocket.DefaultDialer.Dial(badURL, headers)
	require.Error(t, dialErr)
	require.NotNil(t, badResp)
	require.Equal(t, http.StatusBadRequest, badResp.StatusCode)
	_ = badResp.Body.Close()

	// 2. Future cursor (afterSeq=9999 > snapshotSeq) receives EventControlResync and stream closes.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/stream?afterSeq=9999"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	var ev journal.Event
	require.NoError(t, conn.ReadJSON(&ev))
	require.Equal(t, journal.EventControlResync, ev.Kind)
	require.Less(t, ev.Seq, uint64(9999))

	// Server must close the stream immediately after emitting resync.
	_, _, readErr := conn.ReadMessage()
	require.Error(t, readErr)
}
