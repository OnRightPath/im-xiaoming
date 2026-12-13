package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/privacyfs"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestACP_PrivacyEndToEnd_PromptFileAndRestartPersistence(t *testing.T) {
	if !privacyfs.IsAvailable() {
		t.Skip("FUSE unavailable on host")
	}

	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))

	// Seed a workspace text file containing sensitive info.
	seedPath := filepath.Join(wsDir, "client.txt")
	require.NoError(t, os.WriteFile(seedPath, []byte("姓名：张伟\n手机：13812345678\n身份证：11010519491231002X\n"), 0o644))

	// Build a minimal real ACP agent script? Better: use acp-studio-agent AND a direct shell test via CreateTerminal/FUSE.
	studioBin := buildStudioAgent(t)

	j := journal.NewEngine(filepath.Join(tmp, "data"))
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	gate := policy.NewGate(proj)
	sb := sandbox.NewEngine(sandbox.ModeAuto, false)

	vaultDir := filepath.Join(tmp, "vaults")
	mountRoot := filepath.Join(tmp, "pfs-mounts")
	guard := privacy.NewGuard(privacy.Config{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:20205", // uses live PasteGuard if up, else deterministic local rules
		VaultDir: vaultDir,
	})

	adapter := acp.NewAdapter(gate, sb)
	adapter.SetPrivacyGuard(guard, mountRoot)
	defer adapter.CloseAll()

	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: wsDir,
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
		AllowedAgents: []string{"*"},
	}
	ag := &store.AgentRecord{
		ID:      "studio-pilot",
		Name:    "Studio Pilot",
		Backend: "acp-studio",
		Command: studioBin,
		Args:    []string{"--persona=pilot"},
		Enabled: true,
	}

	var streamed strings.Builder
	res, err := adapter.RunTurn(context.Background(), actor.RunRequest{
		Tenant:      tc,
		ThreadID:    "th-e2e-privacy",
		Agent:       ag,
		CWD:         wsDir,
		Profile:     actor.ProfileChat,
		Prompt:      "请确认：我叫张伟，手机 13812345678，邮箱 zhangwei@example.com，身份证 11010519491231002X",
		AutoApprove: true,
		OnEvent: func(ev actor.StreamEvent) {
			if ev.Type == "text_delta" {
				if m, ok := ev.Data.(map[string]string); ok {
					streamed.WriteString(m["text"])
				}
			}
		},
	})
	require.NoError(t, err)
	require.NotNil(t, res)

	// acp-studio-agent echoes back what it received in its prompt; after streaming unmask,
	// the user must receive the restored original PII with zero leftover placeholders!
	reply := streamed.String()
	require.Contains(t, reply, "张伟")
	require.Contains(t, reply, "13812345678")
	require.Contains(t, reply, "zhangwei@example.com")
	require.Contains(t, reply, "11010519491231002X")
	require.NotContains(t, reply, "[[PERSON_")
	require.NotContains(t, reply, "[[PHONE_")
	require.NotContains(t, reply, "[[EMAIL_")
	require.NotContains(t, reply, "[[ID_CARD_")

	// Shut down adapter -> FUSE mountpoint must be cleanly unmounted and removed.
	adapter.CloseAll()
	leftovers, err := os.ReadDir(mountRoot)
	if err == nil {
		require.Empty(t, leftovers, "expected zero leftover FUSE mountpoints after CloseAll")
	}

	// Simulate server restart: brand new Guard reading same VaultDir still unmasks old placeholders.
	guardAfterRestart := privacy.NewGuard(privacy.Config{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:20205",
		VaultDir: vaultDir,
	})
	defer guardAfterRestart.Close()
	restored := guardAfterRestart.UnmaskText(1, "th-e2e-privacy", `已收到 \[\[PERSON_1\]\]（[[PHONE_1]]）的申请`)
	require.Equal(t, "已收到 张伟（13812345678）的申请", restored)
}

func TestApp_UserPrivacyTogglePersistenceAndEviction(t *testing.T) {
	t.Setenv("IM_XIAOMING_PRIVACY_ENABLED", "true")
	studioBin := buildStudioAgent(t)
	tmp := t.TempDir()

	newCfg := func() config.Config {
		cfg := config.Default()
		cfg.DataDir = filepath.Join(tmp, "data")
		cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
		cfg.BootstrapPass = "test-privacy-toggle-pass"
		cfg.StudioAgentBin = studioBin
		cfg.PrivacyEnabled = true
		cfg.PrivacyEndpoint = "http://127.0.0.1:1" // fast deterministic fallback without external dependency
		cfg.PrivacyFailClosed = false
		return cfg
	}

	c, err := app.Build(newCfg())
	require.NoError(t, err)
	srv := httptest.NewServer(c.Handler())

	login := func(baseURL string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": "test-privacy-toggle-pass"})
		resp, err := http.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var res struct {
			Token string `json:"token"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&res))
		require.NotEmpty(t, res.Token)
		return res.Token
	}

	doJSON := func(baseURL, token, method, path string, body any) map[string]any {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, baseURL+path, rdr)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "request %s %s failed", method, path)
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}

	waitForTurns := func(baseURL, token string, wantCount int) {
		t.Helper()
		require.Eventually(t, func() bool {
			q := doJSON(baseURL, token, "GET", "/api/query/thread?id=thread-welcome", nil)
			turns := q["turns"].([]any)
			if len(turns) < wantCount {
				return false
			}
			last := turns[len(turns)-1].(map[string]any)
			return last["status"] == "done"
		}, 10*time.Second, 80*time.Millisecond)
	}

	token := login(srv.URL)

	// 1. Default state: privacy protection is ON.
	boot1 := doJSON(srv.URL, token, "GET", "/api/query/bootstrap", nil)
	p1 := boot1["kernel"].(map[string]any)["privacy"].(map[string]any)
	require.Equal(t, true, p1["enabled"])
	require.Equal(t, true, p1["serverEnabled"])
	require.Equal(t, true, p1["userEnabled"])

	// 2. Run a turn containing PII while privacy is ON -> maskedTurns increments and conn is pooled.
	doJSON(srv.URL, token, "POST", "/api/cmd", map[string]any{
		"type":    "thread.send",
		"payload": map[string]any{"threadId": "thread-welcome", "content": "我的手机是 13812345678"},
	})
	waitForTurns(srv.URL, token, 2)
	maskedAfterOn := c.Privacy.Status(context.Background())["maskedTurns"].(int64)
	require.GreaterOrEqual(t, maskedAfterOn, int64(1))

	// 3. Toggle privacy OFF -> idle pooled ACP conn is evicted immediately and status reflects disabled.
	offRes := doJSON(srv.URL, token, "POST", "/api/cmd", map[string]any{
		"type":    "user.privacy.set",
		"payload": map[string]any{"enabled": false},
	})
	require.Equal(t, false, offRes["privacyEnabled"])
	require.GreaterOrEqual(t, int(offRes["evictedConnections"].(float64)), 1)
	pOff := offRes["privacy"].(map[string]any)
	require.Equal(t, false, pOff["enabled"])
	require.Equal(t, true, pOff["serverEnabled"])
	require.Equal(t, false, pOff["userEnabled"])

	// 4. Send another turn containing PII while privacy is OFF -> maskedTurns must NOT increment.
	doJSON(srv.URL, token, "POST", "/api/cmd", map[string]any{
		"type":    "thread.send",
		"payload": map[string]any{"threadId": "thread-welcome", "content": "另一个手机号 13900139000"},
	})
	waitForTurns(srv.URL, token, 4)
	require.Equal(t, maskedAfterOn, c.Privacy.Status(context.Background())["maskedTurns"].(int64))

	// 5. Simulate server restart with same DataDir -> user's OFF preference persists!
	srv.Close()
	c.Close()

	c2, err := app.Build(newCfg())
	require.NoError(t, err)
	defer c2.Close()
	srv2 := httptest.NewServer(c2.Handler())
	defer srv2.Close()

	me := doJSON(srv2.URL, token, "GET", "/api/auth/me", nil)
	require.Equal(t, false, me["user"].(map[string]any)["privacyEnabled"])

	boot2 := doJSON(srv2.URL, token, "GET", "/api/query/bootstrap", nil)
	p2 := boot2["kernel"].(map[string]any)["privacy"].(map[string]any)
	require.Equal(t, false, p2["enabled"])
	require.Equal(t, true, p2["serverEnabled"])
	require.Equal(t, false, p2["userEnabled"])

	// 6. Toggle privacy back ON -> subsequent turn masks PII again!
	onRes := doJSON(srv2.URL, token, "POST", "/api/cmd", map[string]any{
		"type":    "user.privacy.set",
		"payload": map[string]any{"enabled": true},
	})
	require.Equal(t, true, onRes["privacyEnabled"])
	require.Equal(t, true, onRes["privacy"].(map[string]any)["enabled"])

	doJSON(srv2.URL, token, "POST", "/api/cmd", map[string]any{
		"type":    "thread.send",
		"payload": map[string]any{"threadId": "thread-welcome", "content": "恢复保护后手机 13700137000"},
	})
	waitForTurns(srv2.URL, token, 6)
	require.GreaterOrEqual(t, c2.Privacy.Status(context.Background())["maskedTurns"].(int64), int64(1))
}
