package transport_test

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
	"im-xiaoming/internal/transport"
)

func TestTransport_SecurityHardeningSuite(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "test-admin-pass-123"
	cfg.SandboxMode = "strict"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	// Seed an agent with secret Env to verify it is NEVER leaked to non-admins or cleartext admin overview.
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "secret-agent", Name: "Secret Agent", Backend: "acp", Command: "/usr/bin/true",
		Env: map[string]string{"OPENAI_API_KEY": "sk-top-secret-999"}, DefaultModel: "gpt-5", Enabled: true,
	}))

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// Login as admin.
	loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cookies := resp.Cookies()
	require.NotEmpty(t, cookies)
	var loginRes struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginRes))
	_ = resp.Body.Close()

	// 1. Security headers (including CSP).
	require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	require.Equal(t, "DENY", resp.Header.Get("X-Frame-Options"))
	require.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src 'self'")
	require.Contains(t, resp.Header.Get("Content-Security-Policy"), "script-src 'self'")

	// 1b. Dedicated interactive whiteboard & V4 preview sandbox hosts get isolated zero-network CSP & SAMEORIGIN framing.
	for _, sbPath := range []string{"/whiteboard-sandbox.html", "/preview-sandbox.html"} {
		sbResp, err := http.Get(srv.URL + sbPath)
		require.NoError(t, err)
		_ = sbResp.Body.Close()
		require.Equal(t, http.StatusOK, sbResp.StatusCode, sbPath)
		require.Equal(t, "nosniff", sbResp.Header.Get("X-Content-Type-Options"), sbPath)
		require.Equal(t, "SAMEORIGIN", sbResp.Header.Get("X-Frame-Options"), sbPath)
		require.Contains(t, sbResp.Header.Get("Content-Security-Policy"), "sandbox allow-scripts", sbPath)
		require.Contains(t, sbResp.Header.Get("Content-Security-Policy"), "default-src 'none'", sbPath)
		require.Contains(t, sbResp.Header.Get("Content-Security-Policy"), "connect-src 'none'", sbPath)
		require.Contains(t, sbResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'", sbPath)
	}

	// 2. Query-string ?token= rejected.
	qResp, err := http.Get(srv.URL + "/api/auth/me?token=" + loginRes.Token)
	require.NoError(t, err)
	_ = qResp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, qResp.StatusCode)

	// 3. Cross-origin Cookie POST /api/cmd rejected (CSRF defense).
	csrfReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", strings.NewReader(`{"type":"thread.create","payload":{}}`))
	csrfReq.AddCookie(cookies[0])
	csrfReq.Header.Set("Origin", "https://evil.example.com")
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	require.NoError(t, err)
	_ = csrfResp.Body.Close()
	require.Equal(t, http.StatusForbidden, csrfResp.StatusCode)

	// 4. Cross-origin WebSocket upgrade rejected (CSWSH defense).
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/stream?afterSeq=0"
	hdr := http.Header{}
	hdr.Set("Origin", "https://evil.example.com")
	hdr.Set("Cookie", cookies[0].Name+"="+cookies[0].Value)
	_, wsResp, wsErr := websocket.DefaultDialer.Dial(wsURL, hdr)
	require.Error(t, wsErr)
	if wsResp != nil {
		require.Equal(t, http.StatusForbidden, wsResp.StatusCode)
	}

	// 5. Bootstrap & Admin Overview NEVER leak plaintext AgentRecord.Env secrets.
	bootReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/bootstrap", nil)
	bootReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	bootResp, err := http.DefaultClient.Do(bootReq)
	require.NoError(t, err)
	var rawBoot bytes.Buffer
	_, _ = rawBoot.ReadFrom(bootResp.Body)
	_ = bootResp.Body.Close()
	require.NotContains(t, rawBoot.String(), "sk-top-secret-999")
	require.NotContains(t, rawBoot.String(), "/usr/bin/true")

	ovReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/admin/overview", nil)
	ovReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	ovResp, err := http.DefaultClient.Do(ovReq)
	require.NoError(t, err)
	var rawOv bytes.Buffer
	_, _ = rawOv.ReadFrom(ovResp.Body)
	_ = ovResp.Body.Close()
	require.NotContains(t, rawOv.String(), "sk-top-secret-999")
	require.Contains(t, rawOv.String(), "OPENAI_API_KEY")

	// 6. Git diff flag injection (--output=...) rejected with 400.
	diffReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/git/diff?workspaceId=ws-default&from=--output=/tmp/pwn&to=deadbeef", nil)
	diffReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	diffResp, err := http.DefaultClient.Do(diffReq)
	require.NoError(t, err)
	_ = diffResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, diffResp.StatusCode)

	// 7. Forged permission.decide rejected with 404 (cannot pollute Journal).
	permBody := `{"type":"thread.permission.decide","payload":{"threadId":"thread-welcome","turnId":"t1","requestId":"forged-id","optionId":"allow_once"}}`
	permReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", strings.NewReader(permBody))
	permReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	permResp, err := http.DefaultClient.Do(permReq)
	require.NoError(t, err)
	_ = permResp.Body.Close()
	require.Equal(t, http.StatusNotFound, permResp.StatusCode)

	// 8. Skill name validation allows dots, blocks traversal.
	saveSkill := func(name string) int {
		body, _ := json.Marshal(map[string]any{"type": "skills.save", "payload": map[string]string{"name": name, "content": "# test"}})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		return r.StatusCode
	}
	require.Equal(t, http.StatusOK, saveSkill("my.v2-skill"))
	require.Equal(t, http.StatusBadRequest, saveSkill("../escape"))
	require.Equal(t, http.StatusBadRequest, saveSkill("a..b"))

	// 9. Dangling symlink inside workspace fails closed with ErrPathEscape.
	wsDir := filepath.Join(tmp, "user-ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(tmp, "outside-does-not-exist"), filepath.Join(wsDir, "dangling")))
	_, escErr := tenant.ResolveInside(wsDir, "dangling")
	require.ErrorIs(t, escErr, tenant.ErrPathEscape)

	// 10. Symlink inside writable SkillsRoot pointing to host secret MUST NOT be read by /api/query/skills.
	hostSecret := filepath.Join(tmp, "host-secret.txt")
	require.NoError(t, os.WriteFile(hostSecret, []byte("HOST_SECRET_CONTENT_42"), 0o600))
	evilSkillDir := filepath.Join(cfg.DataDir, "skills", cfg.BootstrapAdmin, "evil-link")
	require.NoError(t, os.MkdirAll(evilSkillDir, 0o755))
	require.NoError(t, os.Symlink(hostSecret, filepath.Join(evilSkillDir, "SKILL.md")))

	skReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/skills", nil)
	skReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	skResp, err := http.DefaultClient.Do(skReq)
	require.NoError(t, err)
	var rawSkills bytes.Buffer
	_, _ = rawSkills.ReadFrom(skResp.Body)
	_ = skResp.Body.Close()
	require.Equal(t, http.StatusOK, skResp.StatusCode)
	require.NotContains(t, rawSkills.String(), "HOST_SECRET_CONTENT_42")

	// 11. Named pipe (FIFO) in workspace MUST fail immediately with ErrNotRegularFile (never hang).
	fifoPath := filepath.Join(wsDir, "hang.fifo")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o644))
	_, _, fifoErr := tenant.ReadRegularFileInRoot(wsDir, "hang.fifo", 1024)
	require.ErrorIs(t, fifoErr, tenant.ErrNotRegularFile)
}

func TestTransport_AdminUserPasswordReset(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "admin-pass-123"
	cfg.SandboxMode = "strict"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	login := func(username, password string) (int, string) {
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		var out struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Token
	}

	execCmd := func(token, cmdType string, payload any) (int, map[string]any) {
		body, _ := json.Marshal(map[string]any{"type": cmdType, "payload": payload})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, adminToken := login(cfg.BootstrapAdmin, cfg.BootstrapPass)
	require.Equal(t, http.StatusOK, code)

	// Create a normal user.
	code, createRes := execCmd(adminToken, "admin.user.create", map[string]any{
		"username": "alice",
		"password": "old-password-1",
		"role":     "user",
	})
	require.Equal(t, http.StatusOK, code)
	userObj := createRes["user"].(map[string]any)
	aliceID := int64(userObj["id"].(float64))

	// Alice logs in with initial password.
	code, aliceOldToken := login("alice", "old-password-1")
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, aliceOldToken)

	// Non-admin cannot reset passwords.
	code, _ = execCmd(aliceOldToken, "admin.user.update", map[string]any{
		"id":       aliceID,
		"password": "hacked-password",
	})
	require.Equal(t, http.StatusForbidden, code)

	// Too-short password rejected.
	code, _ = execCmd(adminToken, "admin.user.update", map[string]any{
		"id":       aliceID,
		"password": "12345",
	})
	require.Equal(t, http.StatusBadRequest, code)

	// Admin resets Alice's password.
	code, _ = execCmd(adminToken, "admin.user.update", map[string]any{
		"id":       aliceID,
		"password": "new-password-2",
	})
	require.Equal(t, http.StatusOK, code)

	// Alice's previous token MUST be revoked.
	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+aliceOldToken)
	meResp, err := http.DefaultClient.Do(meReq)
	require.NoError(t, err)
	_ = meResp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, meResp.StatusCode)

	// Old password fails, new password succeeds.
	code, _ = login("alice", "old-password-1")
	require.Equal(t, http.StatusUnauthorized, code)
	code, aliceNewToken := login("alice", "new-password-2")
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, aliceNewToken)

	t.Run("delete family member", func(t *testing.T) {
		admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
		require.NoError(t, err)
		code, created := execCmd(adminToken, "admin.user.create", map[string]any{
			"username": "other-admin", "password": "admin-pass-456", "role": "admin",
		})
		require.Equal(t, http.StatusOK, code)
		otherID := int64(created["user"].(map[string]any)["id"].(float64))
		remove := func(token string, id int64, want int) {
			t.Helper()
			status, res := execCmd(token, "admin.user.delete", map[string]any{"id": id})
			require.Equal(t, want, status, res)
		}
		remove(aliceNewToken, aliceID, http.StatusForbidden)
		remove(aliceNewToken, otherID, http.StatusForbidden)
		remove(adminToken, admin.ID, http.StatusForbidden)
		remove(adminToken, otherID, http.StatusForbidden)
		remove(adminToken, 0, http.StatusBadRequest)

		file := filepath.Join(userObj["workspaceRoot"].(string), "keep.txt")
		require.NoError(t, os.WriteFile(file, []byte("keep"), 0o600))
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/stream"
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + aliceNewToken}})
		require.NoError(t, err)
		defer conn.Close()
		remove(adminToken, aliceID, http.StatusOK)
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, _, err = conn.ReadMessage()
		require.True(t, websocket.IsCloseError(err, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure), "%v", err)

		remove(aliceNewToken, otherID, http.StatusUnauthorized)
		remove(adminToken, aliceID, http.StatusNotFound)
		code, _ = login("alice", "new-password-2")
		require.Equal(t, http.StatusUnauthorized, code)
		_, err = c.Control.GetUserByID(aliceID)
		require.ErrorIs(t, err, store.ErrNotFound)
		users, err := c.Control.ListUsers()
		require.NoError(t, err)
		require.Len(t, users, 2)
		require.FileExists(t, file)
		code, _ = execCmd(adminToken, "admin.user.create", map[string]any{
			"username": "alice", "password": "different-user",
		})
		require.Equal(t, http.StatusBadRequest, code)
	})
}

func TestTransport_OriginSchemeUploadAndRawFileHardening(t *testing.T) {
	// 1. IsAllowedOrigin enforces http/https scheme, rejects malformed origins, and requires https on TLS/forwarded-https.
	authSvc := transport.NewAuthService(config.Default(), nil)
	checkOrigin := func(origin, host, fwdProto string, isTLS bool) bool {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/cmd", nil)
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if fwdProto != "" {
			req.Header.Set("X-Forwarded-Proto", fwdProto)
		}
		if isTLS {
			req.TLS = &tls.ConnectionState{}
		}
		return authSvc.IsAllowedOrigin(req)
	}

	require.True(t, checkOrigin("", "app.example.com", "", false))
	require.True(t, checkOrigin("http://app.example.com", "app.example.com", "", false))
	require.True(t, checkOrigin("https://app.example.com", "app.example.com", "", true))
	require.True(t, checkOrigin("https://app.example.com", "app.example.com", "https", false))
	require.True(t, checkOrigin("https://app.example.com", "app.example.com", "https, http", false))

	require.False(t, checkOrigin("javascript://app.example.com", "app.example.com", "", false))
	require.False(t, checkOrigin("ftp://app.example.com", "app.example.com", "", false))
	require.False(t, checkOrigin("file://app.example.com", "app.example.com", "", false))
	require.False(t, checkOrigin("http://user@app.example.com", "app.example.com", "", false))
	require.False(t, checkOrigin("http://app.example.com/extra", "app.example.com", "", false))
	require.False(t, checkOrigin("http://app.example.com?a=1", "app.example.com", "", false))
	require.False(t, checkOrigin("http://app.example.com", "app.example.com", "", true), "http origin must be rejected on TLS request")
	require.False(t, checkOrigin("http://app.example.com", "app.example.com", "https", false), "http origin must be rejected when X-Forwarded-Proto is https")
	require.False(t, checkOrigin("http://app.example.com", "app.example.com", "https, http", false))

	// 2. End-to-end checks for /api/query/file/raw, /api/workspace/upload, /api/cmd, and /api/agent-auth relay errors.
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "hardening-pass-123"
	cfg.SandboxMode = "disabled"
	managedRoot := filepath.Join(tmp, "agent-accounts")
	cfg.ManagedCodexAccountsDir = managedRoot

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

	wsDir := filepath.Join(cfg.WorkspaceBaseDir, cfg.BootstrapAdmin)
	require.NoError(t, os.MkdirAll(wsDir, 0o755))

	// 2a. Unknown extension containing HTML payload must NOT be sniffed as text/html on /api/query/file/raw.
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "payload.pwn"), []byte("<!doctype html><html><body><script>alert(1)</script></body></html>"), 0o644))
	rawReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/file/raw?workspaceId=ws-default&path=payload.pwn", nil)
	rawReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	rawResp, err := http.DefaultClient.Do(rawReq)
	require.NoError(t, err)
	_ = rawResp.Body.Close()
	require.Equal(t, http.StatusOK, rawResp.StatusCode)
	require.Equal(t, "application/octet-stream", rawResp.Header.Get("Content-Type"))

	// 2b. XML file on /api/query/file/raw must force Content-Disposition: attachment.
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "doc.xml"), []byte("<root/>"), 0o644))
	xmlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/file/raw?workspaceId=ws-default&path=doc.xml", nil)
	xmlReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	xmlResp, err := http.DefaultClient.Do(xmlReq)
	require.NoError(t, err)
	_ = xmlResp.Body.Close()
	require.Equal(t, http.StatusOK, xmlResp.StatusCode)
	require.Contains(t, xmlResp.Header.Get("Content-Disposition"), "attachment")

	// Active document formats stay attachments even for range requests.
	// Media and PDF previews retain inline streaming.
	for _, name := range []string{"drawing.SVG", "page.html", "feed.atom", "clip.mp4", "notes.pdf"} {
		require.NoError(t, os.WriteFile(filepath.Join(wsDir, name), []byte("sample"), 0o644))
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/query/file/raw?workspaceId=ws-default&path="+name, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		req.Header.Set("Range", "bytes=0-2")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusPartialContent, resp.StatusCode, name)
		require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
		disp := resp.Header.Get("Content-Disposition")
		switch name {
		case "clip.mp4", "notes.pdf":
			require.Empty(t, disp, name)
		case "feed.atom":
			if resp.Header.Get("Content-Type") != "application/octet-stream" {
				require.Contains(t, disp, "attachment", name)
			}
		default:
			require.Contains(t, disp, "attachment", name)
		}
	}

	// 2c. FIFO on /api/query/file/raw and /api/query/file fails immediately with 400.
	fifoPath := filepath.Join(wsDir, "raw-hang.fifo")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o644))
	for _, ep := range []string{"/api/query/file/raw", "/api/query/file"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+ep+"?workspaceId=ws-default&path=raw-hang.fifo", nil)
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = r.Body.Close()
		require.Equal(t, http.StatusBadRequest, r.StatusCode, ep)
	}

	// 2d. Multi-slash traversal dir=//../outside on /api/workspace/upload is rejected with 403.
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	require.NoError(t, mw.WriteField("workspaceId", "ws-default"))
	require.NoError(t, mw.WriteField("dir", "//../outside"))
	p, err := mw.CreateFormFile("files", "evil.txt")
	require.NoError(t, err)
	_, _ = p.Write([]byte("x"))
	require.NoError(t, mw.Close())

	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload", &upBuf)
	upReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	require.NoError(t, err)
	_ = upResp.Body.Close()
	require.Equal(t, http.StatusForbidden, upResp.StatusCode)

	// 2e. Trailing JSON garbage on /api/cmd is rejected with 400.
	cmdReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", strings.NewReader(`{"type":"thread.create","payload":{}}{"extra":1}`))
	cmdReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	cmdResp, err := http.DefaultClient.Do(cmdReq)
	require.NoError(t, err)
	_ = cmdResp.Body.Close()
	require.Equal(t, http.StatusBadRequest, cmdResp.StatusCode)

	// 2f. Internal I/O error in /api/agent-auth/{id}/relay returns 500 without leaking host paths.
	acctHome := filepath.Join(managedRoot, "codex-err")
	require.NoError(t, os.MkdirAll(filepath.Join(acctHome, "config.toml"), 0o700)) // directory at config.toml triggers read failure
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-err", Name: "Codex Err", Backend: "codex", Enabled: true, AdminOnly: true,
		Command: "/bin/true", Env: map[string]string{"CODEX_HOME": acctHome},
	}))
	relayReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/agent-auth/codex-err/relay", strings.NewReader(`{"baseUrl":"https://relay.example.com","apiKey":"sk-1234"}`))
	relayReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	relayResp, err := http.DefaultClient.Do(relayReq)
	require.NoError(t, err)
	var relayErrBody bytes.Buffer
	_, _ = relayErrBody.ReadFrom(relayResp.Body)
	_ = relayResp.Body.Close()
	require.Equal(t, http.StatusInternalServerError, relayResp.StatusCode)
	require.NotContains(t, relayErrBody.String(), acctHome, "internal filesystem path must not leak in HTTP error")
}

func TestAuth_CookieSecureMatchesScheme(t *testing.T) {
	cases := []struct {
		name         string
		cookieSecure bool
		proto        string
		useTLS       bool
		wantSecure   bool
	}{
		{name: "enabled_plain_http", cookieSecure: true, wantSecure: false},
		{name: "enabled_forwarded_https", cookieSecure: true, proto: "https", wantSecure: true},
		{name: "enabled_forwarded_https_list", cookieSecure: true, proto: "https, http", wantSecure: true},
		{name: "enabled_direct_tls", cookieSecure: true, useTLS: true, wantSecure: true},
		{name: "disabled_forwarded_https", cookieSecure: false, proto: "https", wantSecure: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			cfg := config.Default()
			cfg.DataDir = filepath.Join(tmp, "data")
			cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
			cfg.BootstrapPass = "test-admin-pass-123"
			cfg.CookieSecure = tc.cookieSecure

			ctrl, err := store.NewControlStore(cfg.DataDir)
			require.NoError(t, err)
			defer ctrl.Close()

			auth := transport.NewAuthService(cfg, ctrl)
			_, err = auth.EnsureBootstrapAdmin()
			require.NoError(t, err)

			loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
			loginReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", bytes.NewReader(loginBody))
			if tc.proto != "" {
				loginReq.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if tc.useTLS {
				loginReq.TLS = &tls.ConnectionState{}
			}
			loginRec := httptest.NewRecorder()
			auth.HandleLogin(loginRec, loginReq)
			require.Equal(t, http.StatusOK, loginRec.Code)
			loginCookies := loginRec.Result().Cookies()
			require.Len(t, loginCookies, 1)
			require.Equal(t, tc.wantSecure, loginCookies[0].Secure, "login cookie Secure mismatch")

			logoutReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/logout", nil)
			logoutReq.AddCookie(loginCookies[0])
			if tc.proto != "" {
				logoutReq.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if tc.useTLS {
				logoutReq.TLS = &tls.ConnectionState{}
			}
			logoutRec := httptest.NewRecorder()
			auth.HandleLogout(logoutRec, logoutReq)
			require.Equal(t, http.StatusOK, logoutRec.Code)
			logoutCookies := logoutRec.Result().Cookies()
			require.Len(t, logoutCookies, 1)
			require.Equal(t, tc.wantSecure, logoutCookies[0].Secure, "logout cookie Secure mismatch")
		})
	}
}
