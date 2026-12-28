package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const kimiFile = ".kimi-code/credentials/kimi-code.json"

func writeLogin(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
	require.NoError(t, os.WriteFile(p, []byte(body), 0600))
}

func fakeKimi(access string, expires time.Duration) string {
	return fmt.Sprintf(`{"access_token":%q,"refresh_token":"host-only","expires_at":%d,"expires_in":900}`, access, time.Now().Add(expires).Unix())
}

func sharedMember(t *testing.T) *tenant.Context {
	tc := testAdminTenant(t)
	tc.Role = tenant.RoleUser
	return tc
}

func TestSharedAuthKimiRotation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeLogin(t, home, kimiFile, fakeKimi("old", 6*time.Minute))
	writeLogin(t, home, ".kimi-code/credentials/backup.json", fakeKimi("unrelated", time.Hour))
	a := NewAdapter(nil, nil)
	var calls atomic.Int32
	fresh := fakeKimi("new", 15*time.Minute)
	a.refreshHost = func(ctx context.Context, id string, ag *store.AgentRecord) {
		calls.Add(1)
		if id != "kimi" {
			t.Errorf("unexpected provider %q", id)
		}
		if err := os.WriteFile(filepath.Join(home, kimiFile), []byte(fresh), 0600); err != nil {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		tc := sharedMember(t)
		ag := &store.AgentRecord{ID: fmt.Sprint(i), Backend: "kimi"}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicySharedRO)
			if err != nil {
				t.Error(err)
				return
			}
			env := map[string]string{}
			sharedEnv(tc, ag, AuthPolicySharedRO, env)
			data, err := os.ReadFile(filepath.Join(env["HOME"], kimiFile))
			if err != nil {
				t.Error(err)
				return
			}
			if string(data) == "" || !containsAccessOnly(data) {
				t.Error("wrong member snapshot")
			}
			if _, err := os.Stat(filepath.Join(env["HOME"], ".kimi-code/credentials/backup.json")); !os.IsNotExist(err) {
				t.Error("copied unrelated file")
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
	raw, err := os.ReadFile(filepath.Join(home, kimiFile))
	require.NoError(t, err)
	require.Equal(t, fresh, string(raw))
}

func containsAccessOnly(data []byte) bool {
	var obj map[string]any
	return json.Unmarshal(data, &obj) == nil && obj["access_token"] == "new" && obj["refresh_token"] == "" && obj["expires_in"] == float64(0)
}

func TestSharedAuthHostWinsAndRevocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewAdapter(nil, nil)
	a.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	tc := sharedMember(t)
	ag := &store.AgentRecord{ID: "kimi", Backend: "kimi", Enabled: true}
	writeLogin(t, home, kimiFile, fakeKimi("new", time.Hour))
	writeLogin(t, filepath.Join(tc.RuntimeRoot, "home"), kimiFile, "personal")
	syncLogin := func() string {
		h, err := a.syncSharedAuth(context.Background(), tc, ag, a.NonAdminAuthPolicy())
		require.NoError(t, err)
		return h
	}
	rev := syncLogin()
	env := map[string]string{}
	sharedEnv(tc, ag, AuthPolicySharedRO, env)
	staged := filepath.Join(env["HOME"], kimiFile)
	writeLogin(t, env["HOME"], kimiFile, fakeKimi("tampered", time.Hour))
	future := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(staged, future, future))
	require.Equal(t, rev, syncLogin())
	data, err := os.ReadFile(staged)
	require.NoError(t, err)
	require.True(t, containsAccessOnly(data))
	writeLogin(t, home, kimiFile, `{"access_token":"","refresh_token":"","expires_at":0}`)
	require.NotEqual(t, rev, syncLogin())
	require.NoFileExists(t, staged)
	a.metaCache[catalogueKey{userID: tc.UserID, agentID: ag.ID}] = cachedAgentMeta{observed: time.Now(), meta: &actor.AgentMeta{}}
	st, _, _ := auth.QuickState(tc, ag)
	require.Equal(t, "signedOut", st)
	raw, err := os.ReadFile(filepath.Join(tc.RuntimeRoot, "home", kimiFile))
	require.NoError(t, err)
	require.Equal(t, "personal", string(raw))
}

func TestSharedAuthProviderFormats(t *testing.T) {
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1234567890}`)) + ".fake"
	for _, test := range []struct{ provider, file, content string }{
		{"codex", ".codex/auth.json", `{"tokens":{"access_token":"` + jwt + `","refresh_token":"host-only"}}`},
		{"claude", ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"access","refreshToken":"host-only","expiresAt":1234567890000}}`},
		{"antigravity", ".gemini/antigravity-cli/antigravity-oauth-token-unified", `{"token":{"access_token":"access","refresh_token":"host-only","expiry":"2009-02-13T23:31:30Z"}}`},
		{"antigravity", ".gemini/antigravity-cli/antigravity-oauth-token", `{"token":{"access_token":"access","refresh_token":"host-only","expiry":"2009-02-13T23:31:30Z"}}`},
		{"gemini", ".gemini/oauth_creds.json", `{"access_token":"access","refresh_token":"host-only","expiry_date":1234567890000}`},
		{"opencode", ".local/share/opencode/auth.json", `{"provider":{"access":"access","refresh":"host-only","expires":1234567890000}}`},
		{"pi", ".pi/agent/auth.json", `[{"access":"access","refresh":"host-only","expires":1234567890000}]`},
	} {
		t.Run(test.provider, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			writeLogin(t, home, test.file, test.content)
			d := LookupProviderByID(test.provider)
			s, err := hostSnapshot(d, &store.AgentRecord{Backend: test.provider}, time.Now())
			require.NoError(t, err)
			require.True(t, s.renew)
			require.True(t, s.expired)
			for _, raw := range s.files {
				require.NotContains(t, string(raw), "host-only")
			}
		})
	}
}

func TestSharedAuthCanceledAndIsolated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := NewAdapter(nil, nil)
	tc := sharedMember(t)
	ag := &store.AgentRecord{ID: "kimi", Backend: "kimi"}
	unlock, err := account.Lock(context.Background(), "kimi", nil)
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = a.syncSharedAuth(ctx, tc, ag, AuthPolicySharedRO)
	require.ErrorIs(t, err, context.Canceled)
	for _, policy := range []string{AuthPolicyIsolated, AuthPolicySharedRO} {
		if policy == AuthPolicySharedRO {
			tc.Role = tenant.RoleAdmin
		}
		rev, err := a.syncSharedAuth(ctx, tc, ag, policy)
		require.NoError(t, err)
		require.Empty(t, rev)
	}
	require.NoDirExists(t, filepath.Join(tc.RuntimeRoot, "shared"))
}

func TestSharedAuthPooledRebind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	a.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	defer a.CloseAll()
	tc := sharedMember(t)
	ag := helperAgentRecord("kimi", "ok")
	ag.Backend = "kimi"
	req := actor.RunRequest{Tenant: tc, Agent: ag, CWD: tc.WorkspaceRoot, ThreadID: "th"}
	get := func() *connClient {
		c, err := a.acquireConn(context.Background(), req)
		require.NoError(t, err)
		c.inFlight.Add(-1)
		return c
	}
	writeLogin(t, home, kimiFile, fakeKimi("first", time.Hour))
	c := get()
	require.Same(t, c, get())
	writeLogin(t, home, kimiFile, fakeKimi("second", time.Hour))
	require.NotSame(t, c, get())
}

func TestSharedAuthNeverWritesOutsideTenant(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeLogin(t, home, kimiFile, fakeKimi("secret", time.Hour))
	tc := sharedMember(t)
	require.NoError(t, tc.EnsureDirs())
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(tc.RuntimeRoot, "shared")))
	_, err := NewAdapter(nil, nil).syncSharedAuth(context.Background(), tc, &store.AgentRecord{Backend: "kimi"}, AuthPolicySharedRO)
	require.Error(t, err)
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.Empty(t, entries)
}

// Exercise the production native-CLI path with an isolated home and a local
// usage endpoint. No real account, provider traffic or model prompt is needed.
func TestSharedAuthNativeKimi(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeLogin(t, home, kimiFile, fakeKimi("old", -time.Minute))
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/oauth/usage" || r.Header.Get("Authorization") != "Bearer local-fixture" {
			http.Error(w, "unexpected request", 400)
			return
		}
		calls.Add(1)
		if err := os.WriteFile(filepath.Join(home, kimiFile), []byte(fakeKimi("new", 15*time.Minute)), 0600); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	bin := filepath.Join(home, "kimi")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = web ] || exit 1\necho '"+srv.URL+"/#token=local-fixture'\nexec sleep 5\n"), 0700))
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	a := NewAdapter(nil, nil)
	tc := sharedMember(t)
	ag := &store.AgentRecord{Backend: "kimi"}
	_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicySharedRO)
	require.NoError(t, err)
	require.EqualValues(t, 1, calls.Load())
	data, err := os.ReadFile(filepath.Join(tc.RuntimeRoot, "shared", "kimi", "home", kimiFile))
	require.NoError(t, err)
	require.True(t, containsAccessOnly(data))
}

func TestSharedAuthFailedRenewal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeLogin(t, home, kimiFile, fakeKimi("old", -time.Minute))
	a := NewAdapter(nil, nil)
	calls := 0
	a.refreshHost = func(context.Context, string, *store.AgentRecord) { calls++ }
	tc := sharedMember(t)
	ag := &store.AgentRecord{Backend: "kimi"}
	_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicySharedRO)
	require.ErrorIs(t, err, errSharedLogin)
	_, err = a.syncSharedAuth(context.Background(), sharedMember(t), ag, AuthPolicySharedRO)
	require.ErrorIs(t, err, errSharedLogin)
	require.Equal(t, 1, calls)
	data, err := os.ReadFile(filepath.Join(home, kimiFile))
	require.NoError(t, err)
	require.Contains(t, string(data), "host-only")
}

func TestSharedAgyUnifiedSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const dir = ".gemini/antigravity-cli/"
	const legacy = dir + "antigravity-oauth-token"
	const unified = dir + agyUnifiedToken
	const marker = dir + agyUnifiedSession
	const body = `{"auth_method":"consumer","unified":true,"token":{"access_token":"%s","refresh_token":"host-only","expiry":%q}}`
	writeLogin(t, home, unified, fmt.Sprintf(body, "old", time.Now().Add(time.Hour).Format(time.RFC3339)))
	writeLogin(t, home, marker, "never-copy-marker-content")
	a := NewAdapter(nil, nil)
	defer a.CloseAll()
	tc := sharedMember(t)
	ag := &store.AgentRecord{ID: "antigravity", Backend: "antigravity"}
	env := map[string]string{}
	sharedEnv(tc, ag, AuthPolicySharedRO, env)
	member := env["HOME"]
	// Existing installations may have a synthesized non-unified credential.
	writeLogin(t, member, legacy, `{"unified":false}`)
	syncLogin := func() string {
		t.Helper()
		rev, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicySharedRO)
		require.NoError(t, err)
		return rev
	}
	first := syncLogin()
	require.NoFileExists(t, filepath.Join(member, legacy))
	data, err := os.ReadFile(filepath.Join(member, marker))
	require.NoError(t, err)
	require.Empty(t, data)
	checkToken := func(access string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(member, unified))
		require.NoError(t, err)
		require.NotContains(t, string(data), "host-only")
		var doc struct {
			Unified bool
			Token   struct {
				Access  string `json:"access_token"`
				Refresh string `json:"refresh_token"`
			}
		}
		require.NoError(t, json.Unmarshal(data, &doc))
		require.True(t, doc.Unified)
		require.Equal(t, access, doc.Token.Access)
		require.Equal(t, "managed-by-host", doc.Token.Refresh)
	}
	checkToken("old")
	require.Equal(t, first, syncLogin())
	writeLogin(t, home, unified, fmt.Sprintf(body, "old", time.Now().Add(4*time.Minute+55*time.Second).Format(time.RFC3339)))
	a.refreshHost = func(context.Context, string, *store.AgentRecord) {
		writeLogin(t, home, unified, fmt.Sprintf(body, "new", time.Now().Add(time.Hour).Format(time.RFC3339)))
	}
	require.NotEqual(t, first, syncLogin())
	checkToken("new")
	// Follow the host back to a real legacy login, clearing stale unified state.
	require.NoError(t, os.Remove(filepath.Join(home, marker)))
	require.NoError(t, os.Remove(filepath.Join(home, unified)))
	writeLogin(t, home, legacy, `{"token":{"access_token":"legacy","refresh_token":"host-only"}}`)
	syncLogin()
	require.NoFileExists(t, filepath.Join(member, marker))
	require.NoFileExists(t, filepath.Join(member, unified))
	data, err = os.ReadFile(filepath.Join(member, legacy))
	require.NoError(t, err)
	require.JSONEq(t, `{"token":{"access_token":"legacy","refresh_token":""}}`, string(data))
}

func fakeCodexLogin(access string, expires time.Duration) string {
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(expires).Unix()))) + ".fake"
	return fmt.Sprintf(`{"tokens":{"access_token":%q,"refresh_token":"host-only","account_id":%q}}`, jwt, access)
}

func fakeCodexLoginWithRefresh(access string, expAt, lastRefresh time.Time) string {
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, expAt.Unix()))) + ".fake"
	return fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"access_token":%q,"refresh_token":"host-only","account_id":%q},"last_refresh":%q}`,
		jwt, access, lastRefresh.UTC().Format(time.RFC3339Nano))
}

func TestCodexAdminUsesAccessOnlyProjection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	host := filepath.Join(home, "agent-homes", "gmail")
	writeLogin(t, host, "auth.json", fakeCodexLogin("admin-access", 2*time.Hour))
	writeLogin(t, host, "config.toml", "model = \"gpt-5\"\n")
	writeLogin(t, host, "sessions/2026/rollout.jsonl", "existing-session")
	writeLogin(t, host, "AGENTS.md", "# host instructions\n")
	writeLogin(t, host, "AGENTS.override.md", "# override instructions\n")
	writeLogin(t, host, "memories/mem.md", "memory")
	writeLogin(t, host, "agents/reviewer.toml", "name = \"reviewer\"\n")
	writeLogin(t, host, "plugins/p1/plugin.json", "{}")
	writeLogin(t, host, "state_5.sqlite", "existing-state")
	writeLogin(t, host, "state_5.sqlite-wal", "wal")
	writeLogin(t, host, "state_5.sqlite-shm", "shm")
	writeLogin(t, host, "auth.json.bak", "secret-backup")
	writeLogin(t, host, "auth-backup.json", "secret-backup")
	writeLogin(t, host, ".env", "OPENAI_API_KEY=secret")
	writeLogin(t, host, ".env.local", "SECRET=1")

	dataDir := t.TempDir()
	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, "", dataDir, nil)
	defer auth.Close()
	tc := testAdminTenant(t)
	ag := &store.AgentRecord{
		ID: "gmail", Backend: "codex", AdminOnly: true,
		Env: map[string]string{"CODEX_HOME": host, "HOME": filepath.Join(home, "preserved-home")},
	}

	// Pre-plant legacy symlinks that older versions created; they must be cleaned up.
	env := map[string]string{"CODEX_HOME": host, "HOME": ag.Env["HOME"]}
	sharedEnv(tc, ag, AuthPolicyIsolated, env)
	require.NoError(t, os.MkdirAll(env["CODEX_HOME"], 0o700))
	require.NoError(t, os.Symlink(filepath.Join(host, "state_5.sqlite"), filepath.Join(env["CODEX_HOME"], "state_5.sqlite")))
	require.NoError(t, os.Symlink(filepath.Join(host, "state_5.sqlite-wal"), filepath.Join(env["CODEX_HOME"], "state_5.sqlite-wal")))
	require.NoError(t, os.Symlink(filepath.Join(host, "sqlite"), filepath.Join(env["CODEX_HOME"], "sqlite")))
	require.NoError(t, os.Symlink(filepath.Join(host, "session_index.jsonl.lock"), filepath.Join(env["CODEX_HOME"], "session_index.jsonl.lock")))

	rev, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	require.NotEmpty(t, rev)

	env = map[string]string{"CODEX_HOME": host, "HOME": ag.Env["HOME"]}
	sharedEnv(tc, ag, AuthPolicyIsolated, env)
	require.Equal(t, ag.Env["HOME"], env["HOME"])
	require.NotEqual(t, host, env["CODEX_HOME"])
	require.Equal(t, canonicalAuthPath(host), env["CODEX_SQLITE_HOME"])

	raw, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "auth.json"))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "host-only")
	require.Contains(t, string(raw), "admin-access")

	for rel, expected := range map[string]string{
		"sessions/2026/rollout.jsonl": "existing-session",
		"AGENTS.md":                   "# host instructions\n",
		"AGENTS.override.md":          "# override instructions\n",
		"memories/mem.md":             "memory",
		"agents/reviewer.toml":        "name = \"reviewer\"\n",
		"plugins/p1/plugin.json":      "{}",
	} {
		got, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], rel))
		require.NoError(t, err, rel)
		require.Equal(t, expected, string(got), rel)
	}
	for _, excluded := range []string{
		"state_5.sqlite", "state_5.sqlite-wal", "state_5.sqlite-shm", "sqlite",
		"session_index.jsonl.lock", "auth.json.bak", "auth-backup.json",
		".env", ".env.local", ".im-xiaoming-account.lock",
	} {
		_, lstatErr := os.Lstat(filepath.Join(env["CODEX_HOME"], excluded))
		require.True(t, os.IsNotExist(lstatErr), "excluded entry %s must not exist in projected CODEX_HOME", excluded)
	}

	// Deleting an optional host file cleans up its symlink on the next sync.
	require.NoError(t, os.Remove(filepath.Join(host, "AGENTS.override.md")))
	_, err = a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	_, lstatErr := os.Lstat(filepath.Join(env["CODEX_HOME"], "AGENTS.override.md"))
	require.True(t, os.IsNotExist(lstatErr))

	hostRaw, err := os.ReadFile(filepath.Join(host, "auth.json"))
	require.NoError(t, err)
	require.Contains(t, string(hostRaw), "host-only")

	// QuotaEnv stages into server-private secretsDir/quota, never tc.RuntimeRoot.
	quotaEnv, err := auth.QuotaEnv(context.Background(), tc, ag)
	require.NoError(t, err)
	require.True(t, account.IsProjectedCodex(quotaEnv))
	require.Equal(t, canonicalAuthPath(host), quotaEnv[account.HostCodexHomeEnv])
	require.NotEqual(t, host, quotaEnv["CODEX_HOME"])
	require.NotEqual(t, env["CODEX_HOME"], quotaEnv["CODEX_HOME"])
	require.Contains(t, quotaEnv["CODEX_HOME"], filepath.Join(dataDir, "agent-auth", "quota"))
	qRaw, err := os.ReadFile(filepath.Join(quotaEnv["CODEX_HOME"], "auth.json"))
	require.NoError(t, err)
	require.NotContains(t, string(qRaw), "host-only")
	require.Contains(t, string(qRaw), "admin-access")
	_, sessErr := os.Lstat(filepath.Join(quotaEnv["CODEX_HOME"], "sessions"))
	require.True(t, os.IsNotExist(sessErr), "quota staging dir should not symlink admin sessions")
}

func TestCodexQuotaEnvIsolationAndProviderConsistency(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	host := filepath.Join(home, ".codex")
	writeLogin(t, host, "auth.json", fakeCodexLogin("host-access", time.Hour))
	writeLogin(t, host, "config.toml", "model = \"gpt-5\"\n")

	dataDir := t.TempDir()
	a := NewAdapter(nil, nil)
	a.SetNonAdminAuthPolicy(AuthPolicyIsolated)
	auth := NewAgentAuth(a, "", dataDir, nil)
	defer auth.Close()

	member := sharedMember(t)
	sharedCodex := &store.AgentRecord{ID: "codex-shared", Backend: "codex", Enabled: true}

	// A member's quota and chat use the same private source. Neither
	// the terminal nor the default administrator account may be used.
	private, err := auth.validateCodexHome(member, sharedCodex)
	require.NoError(t, err)
	writeLogin(t, private, "auth.json", fakeCodexLogin("member-access", 2*time.Hour))
	writeLogin(t, private, "config.toml", "model = \"member-only\"\n")
	qEnv, err := auth.QuotaEnv(context.Background(), member, sharedCodex)
	require.NoError(t, err)
	require.True(t, account.IsProjectedCodex(qEnv))
	require.Equal(t, private, qEnv[account.HostCodexHomeEnv])
	require.Contains(t, qEnv["CODEX_HOME"], filepath.Join(dataDir, "agent-auth", "quota"))
	require.NoDirExists(t, filepath.Join(member.RuntimeRoot, "shared"))
	require.NoFileExists(t, filepath.Join(member.RuntimeRoot, "home", ".codex", "auth.json"))
	require.NoFileExists(t, filepath.Join(qEnv["CODEX_HOME"], "config.toml"))
	qRaw, err := os.ReadFile(filepath.Join(qEnv["CODEX_HOME"], "auth.json"))
	require.NoError(t, err)
	require.NotContains(t, string(qRaw), "host-only")
	require.NotContains(t, string(qRaw), "host-access")
	require.Contains(t, string(qRaw), "member-access")

	rev, err := a.syncSharedAuth(context.Background(), member, sharedCodex, AuthPolicyIsolated)
	require.NoError(t, err)
	require.NotEmpty(t, rev)
	raw, err := os.ReadFile(filepath.Join(nonAdminCodexHome(member), "auth.json"))
	require.NoError(t, err)
	require.JSONEq(t, string(qRaw), string(raw))
	require.NoDirExists(t, filepath.Join(member.RuntimeRoot, "shared"))

	// Non-admin cannot obtain QuotaEnv for AdminOnly or managed-account Codex agents.
	_, err = auth.QuotaEnv(context.Background(), member, &store.AgentRecord{ID: "team1", Backend: "codex", AdminOnly: true})
	require.ErrorIs(t, err, ErrAuthUnsupported)
	_, err = auth.QuotaEnv(context.Background(), member, &store.AgentRecord{
		ID: "managed", Backend: "codex",
		Env: map[string]string{"CODEX_HOME": filepath.Join(home, "agent-accounts", "team1")},
	})
	require.ErrorIs(t, err, ErrAuthUnsupported)

	// Custom ACP agent running codex-acp matches Codex via LookupProvider and gets projected.
	customCodexACP := &store.AgentRecord{ID: "custom-codex", Backend: "acp", Command: "/usr/local/bin/codex-acp"}
	qACP, err := auth.QuotaEnv(context.Background(), member, customCodexACP)
	require.NoError(t, err)
	require.True(t, account.IsProjectedCodex(qACP))
	require.Contains(t, qACP["CODEX_HOME"], filepath.Join(dataDir, "agent-auth", "quota"))

	// Non-Codex agent never gets CodexProjectedEnv even if spoofed in ag.Env.
	spoofedKimi := &store.AgentRecord{
		ID: "kimi", Backend: "kimi",
		Env: map[string]string{account.CodexProjectedEnv: "1", account.HostCodexHomeEnv: "/evil"},
	}
	qKimi, err := auth.QuotaEnv(context.Background(), member, spoofedKimi)
	require.NoError(t, err)
	require.False(t, account.IsProjectedCodex(qKimi))
	require.Empty(t, qKimi[account.HostCodexHomeEnv])
}

func TestCodexProactiveLastRefreshAndDeterministicClamp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	host := filepath.Join(home, "dedicated")
	d := LookupProviderByID("codex")
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Env: map[string]string{"CODEX_HOME": host}}

	baseNow := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// 1. Cover an entire pooled process lease, without renewing fresh short-lived tokens.
	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("a", baseNow.Add(10*time.Minute), baseNow.Add(-time.Hour)))
	s, err := hostSnapshot(d, ag, baseNow)
	require.NoError(t, err)
	require.True(t, s.renew)
	require.True(t, s.current)
	require.False(t, s.expired)

	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("a", baseNow.Add(55*time.Minute), baseNow.Add(-3*time.Hour)))
	s, err = hostSnapshot(d, ag, baseNow)
	require.NoError(t, err)
	require.True(t, s.renew)

	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("a", baseNow.Add(30*time.Minute), baseNow))
	s, err = hostSnapshot(d, ag, baseNow)
	require.NoError(t, err)
	require.False(t, s.renew)

	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("a", baseNow.Add(2*time.Hour), baseNow.Add(-time.Hour)))
	s, err = hostSnapshot(d, ag, baseNow)
	require.NoError(t, err)
	require.False(t, s.renew)

	// 2. Day 7 proactive refresh (before Codex CLI's 8-day threshold), even with 3 days left on JWT.
	expAt := baseNow.Add(3 * 24 * time.Hour)
	staleRefresh := baseNow.Add(-7*24*time.Hour - time.Minute)
	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("old", expAt, staleRefresh))
	s, err = hostSnapshot(d, ag, baseNow)
	require.NoError(t, err)
	require.True(t, s.renew)
	require.True(t, s.current)
	require.False(t, s.expired)

	// Verify syncSharedAuth triggers host renewal and adopts the fresh token.
	a := NewAdapter(nil, nil)
	tc := testAdminTenant(t)
	var renewCalls atomic.Int32
	a.refreshHost = func(context.Context, string, *store.AgentRecord) {
		renewCalls.Add(1)
		writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("fresh", time.Now().Add(10*24*time.Hour), time.Now()))
	}
	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("old", time.Now().Add(3*24*time.Hour), time.Now().Add(-7*24*time.Hour-time.Minute)))
	_, err = a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	require.EqualValues(t, 1, renewCalls.Load())
	env := map[string]string{"CODEX_HOME": host}
	sharedEnv(tc, ag, AuthPolicyIsolated, env)
	projBytes, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "auth.json"))
	require.NoError(t, err)
	require.Contains(t, string(projBytes), "fresh")
	require.False(t, containsHostRefresh(projBytes))

	// 3. Transient renewal failure at Day 8.5 with valid access_token (1.5 days left):
	//    - syncSharedAuth succeeds
	//    - projected last_refresh is clamped so age < 8 days (Codex CLI won't attempt doomed refresh)
	//    - snapshot bytes & SHA256 revision are 100% deterministic across turns (no pool thrashing!)
	day85Now := time.Now().Truncate(time.Second)
	day85Exp := day85Now.Add(36 * time.Hour)
	day85Last := day85Now.Add(-8*24*time.Hour - 12*time.Hour)
	writeLogin(t, host, "auth.json", fakeCodexLoginWithRefresh("still-valid", day85Exp, day85Last))

	s1, err := hostSnapshot(d, ag, day85Now)
	require.NoError(t, err)
	s2, err := hostSnapshot(d, ag, day85Now.Add(15*time.Second))
	require.NoError(t, err)
	require.Equal(t, s1.files["home/.codex/auth.json"], s2.files["home/.codex/auth.json"],
		"projected auth.json must be deterministic across turns to avoid connection pool thrashing")

	var projectedDoc map[string]any
	require.NoError(t, json.Unmarshal(s1.files["home/.codex/auth.json"], &projectedDoc))
	clampedTime, ok := parseCodexLastRefresh(projectedDoc)
	require.True(t, ok)
	require.False(t, clampedTime.After(day85Now), "clamped last_refresh must not be in the future")
	require.Less(t, day85Now.Sub(clampedTime), 8*24*time.Hour, "clamped last_refresh must stay below Codex CLI 8-day window")
	require.Less(t, day85Exp.Sub(clampedTime), 8*24*time.Hour, "clamped last_refresh must stay below 8-day window until JWT exp")

	a2 := NewAdapter(nil, nil)
	a2.refreshHost = func(context.Context, string, *store.AgentRecord) {} // transient failure
	rev1, err := a2.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	rev2, err := a2.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	require.Equal(t, rev1, rev2)
}

func TestCodexSymlinkedHostCanonicalLinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	realHost := filepath.Join(home, "real-codex")
	linkHost := filepath.Join(home, "link-codex")
	writeLogin(t, realHost, "auth.json", fakeCodexLogin("symlink-access", 2*time.Hour))
	writeLogin(t, realHost, "AGENTS.md", "# canonical agents\n")
	require.NoError(t, os.Symlink(realHost, linkHost))

	a := NewAdapter(nil, nil)
	tc := testAdminTenant(t)
	agLink := &store.AgentRecord{ID: "codex-link", Backend: "codex", Env: map[string]string{"CODEX_HOME": linkHost}}
	agReal := &store.AgentRecord{ID: "codex-real", Backend: "codex", Env: map[string]string{"CODEX_HOME": realHost}}

	// Pre-create a symlink pointing through linkHost (non-canonical alias) to simulate upgrade.
	env := map[string]string{"CODEX_HOME": linkHost}
	sharedEnv(tc, agLink, AuthPolicyIsolated, env)
	require.NoError(t, os.MkdirAll(env["CODEX_HOME"], 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(realHost, "sessions"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(linkHost, "sessions"), filepath.Join(env["CODEX_HOME"], "sessions")))

	rev1, err := a.syncSharedAuth(context.Background(), tc, agLink, AuthPolicyIsolated)
	require.NoError(t, err)
	rev2, err := a.syncSharedAuth(context.Background(), tc, agReal, AuthPolicyIsolated)
	require.NoError(t, err)
	require.Equal(t, rev1, rev2)

	target, err := os.Readlink(filepath.Join(env["CODEX_HOME"], "sessions"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(canonicalAuthPath(realHost), "sessions"), target)

	gotAgents, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "AGENTS.md"))
	require.NoError(t, err)
	require.Equal(t, "# canonical agents\n", string(gotAgents))

	// A symlink pointing outside host must still fail with ErrAuthUnsupported.
	require.NoError(t, os.Remove(filepath.Join(env["CODEX_HOME"], "AGENTS.md")))
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "evil"), filepath.Join(env["CODEX_HOME"], "AGENTS.md")))
	_, err = a.syncSharedAuth(context.Background(), tc, agReal, AuthPolicyIsolated)
	require.ErrorIs(t, err, ErrAuthUnsupported)
}

func TestCodexAPIKeyCustomProviderCommentsAndErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewAdapter(nil, nil)
	var renewCalled atomic.Int32
	a.refreshHost = func(context.Context, string, *store.AgentRecord) { renewCalled.Add(1) }
	tc := testAdminTenant(t)

	// 1. Valid API key in auth.json alongside expired OAuth tokens must NOT fail.
	keyHost := filepath.Join(home, "codex-apikey")
	expiredJWT := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1234567890}`)) + ".fake"
	writeLogin(t, keyHost, "auth.json", fmt.Sprintf(`{"OPENAI_API_KEY":"sk-live","tokens":{"access_token":%q,"refresh_token":"host-only"}}`, expiredJWT))
	cfg := "cli_auth_credentials_store = \"keyring\"\n# refresh_token = \"comment-must-not-trigger\"\nmodel = \"gpt-5\" # auto refresh: ok\n"
	writeLogin(t, keyHost, "config.toml", cfg)
	agKey := &store.AgentRecord{ID: "codex-key", Backend: "codex", Env: map[string]string{"CODEX_HOME": keyHost}}
	_, err := a.syncSharedAuth(context.Background(), tc, agKey, AuthPolicyIsolated)
	require.NoError(t, err)
	require.Zero(t, renewCalled.Load())
	env := map[string]string{}
	sharedEnv(tc, agKey, AuthPolicyIsolated, env)
	projected := env["CODEX_HOME"]
	raw, err := os.ReadFile(filepath.Join(projected, "auth.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-live"}`, string(raw))
	raw, err = os.ReadFile(filepath.Join(projected, "config.toml"))
	require.NoError(t, err)
	require.Contains(t, string(raw), `cli_auth_credentials_store = "file"`)
	raw, err = os.ReadFile(filepath.Join(keyHost, "config.toml"))
	require.NoError(t, err)
	require.Equal(t, cfg, string(raw))

	writeLogin(t, keyHost, "auth.json", fakeCodexLogin("expired", -time.Hour))
	agKey.Env["OPENAI_API_KEY"] = "env-key"
	_, err = a.syncSharedAuth(context.Background(), tc, agKey, AuthPolicyIsolated)
	require.NoError(t, err)
	require.Zero(t, renewCalled.Load())
	sharedEnv(tc, agKey, AuthPolicyIsolated, env)
	require.NotEqual(t, projected, env["CODEX_HOME"])
	require.NoFileExists(t, filepath.Join(env["CODEX_HOME"], "auth.json"))
	require.FileExists(t, filepath.Join(projected, "auth.json"))

	// 2. Uncommented refresh_token in config.toml MUST still be rejected.
	badCfgHost := filepath.Join(home, "codex-badcfg")
	writeLogin(t, badCfgHost, "config.toml", "refresh_token = \"secret#inside\"\n")
	_, err = a.syncSharedAuth(context.Background(), tc, &store.AgentRecord{ID: "bad", Backend: "codex", Env: map[string]string{"CODEX_HOME": badCfgHost}}, AuthPolicyIsolated)
	require.ErrorIs(t, err, ErrAuthUnsupported)

	// 3. Custom model_provider with requires_openai_auth = false alongside expired tokens must NOT fail or renew.
	customHost := filepath.Join(home, "codex-custom")
	writeLogin(t, customHost, "auth.json", fakeCodexLogin("expired", -time.Hour))
	writeLogin(t, customHost, "config.toml", "model_provider = \"local_vllm\"\n\n[model_providers.local_vllm]\nbase_url = \"http://127.0.0.1:8000/v1\"\nrequires_openai_auth = false\n")
	custom := &store.AgentRecord{ID: "custom", Backend: "codex", Env: map[string]string{"CODEX_HOME": customHost}}
	_, err = a.syncSharedAuth(context.Background(), tc, custom, AuthPolicyIsolated)
	require.NoError(t, err)
	require.Zero(t, renewCalled.Load())
	sharedEnv(tc, custom, AuthPolicyIsolated, env)
	require.NoFileExists(t, filepath.Join(env["CODEX_HOME"], "auth.json"))

	// 4. Expired admin / AdminOnly Codex account returns errCodexLogin (not "共享账号").
	expHost := filepath.Join(home, "codex-expired")
	writeLogin(t, expHost, "auth.json", fakeCodexLogin("expired", -time.Hour))
	agAdmin := &store.AgentRecord{ID: "codex-exp", Backend: "codex", AdminOnly: true, Env: map[string]string{"CODEX_HOME": expHost}}
	_, err = a.syncSharedAuth(context.Background(), tc, agAdmin, AuthPolicyIsolated)
	require.ErrorIs(t, err, errCodexLogin)
	require.NotContains(t, err.Error(), "共享账号")

	// 5. Shared non-admin member still receives errSharedLogin.
	member := sharedMember(t)
	agShared := &store.AgentRecord{ID: "codex-shared-exp", Backend: "codex", Env: map[string]string{"CODEX_HOME": expHost}}
	_, err = a.syncSharedAuth(context.Background(), member, agShared, AuthPolicySharedRO)
	require.ErrorIs(t, err, errSharedLogin)
}

func TestCodexRenewHostPreservesCodexPathAdminOnlyAndFileStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	managedRoot := filepath.Join(home, "agent-accounts")
	teamHome := filepath.Join(managedRoot, "team1")
	writeLogin(t, teamHome, "auth.json", fakeCodexLogin("expired", -time.Hour))

	argsLog := filepath.Join(home, "codex-args.txt")
	freshAuth := fakeCodexLogin("renewed", 2*time.Hour)
	fakeCodex := filepath.Join(home, "fake-codex")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > %q
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"id":1,"result":{}}\n'
      ;;
    *'"method":"account/read"'*)
      printf '%%s' %q > "$CODEX_HOME/auth.json"
      printf '{"id":2,"result":{"account":{"type":"chatgpt"},"requiresOpenaiAuth":true}}\n'
      ;;
  esac
done
`, argsLog, freshAuth)
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o700))

	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, managedRoot, t.TempDir(), nil)
	defer auth.Close()
	tc := testAdminTenant(t)

	// Managed AdminOnly account with custom CODEX_PATH must renew using CODEX_PATH and file store.
	ag := &store.AgentRecord{
		ID: "team1", Backend: "codex", AdminOnly: true,
		Env: map[string]string{"CODEX_HOME": teamHome, "CODEX_PATH": fakeCodex},
	}
	_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)

	loggedArgs, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	require.Contains(t, string(loggedArgs), `cli_auth_credentials_store="file"`)

	hostRaw, err := os.ReadFile(filepath.Join(teamHome, "auth.json"))
	require.NoError(t, err)
	require.Contains(t, string(hostRaw), "renewed")

	// Non-AdminOnly custom CODEX_HOME (not ~/.codex) also passes file credentials store.
	customHome := filepath.Join(home, "custom-codex")
	writeLogin(t, customHome, "auth.json", fakeCodexLogin("expired", -time.Hour))
	require.NoError(t, os.Remove(argsLog))
	agCustom := &store.AgentRecord{
		ID: "custom", Backend: "codex",
		Env: map[string]string{"CODEX_HOME": customHome, "CODEX_PATH": fakeCodex},
	}
	_, err = a.syncSharedAuth(context.Background(), tc, agCustom, AuthPolicyIsolated)
	require.NoError(t, err)
	loggedArgs, err = os.ReadFile(argsLog)
	require.NoError(t, err)
	require.Contains(t, string(loggedArgs), `cli_auth_credentials_store="file"`)
}

func TestCodexAdminConcurrentRotationHasSingleOwner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	host := filepath.Join(home, "agent-accounts", "shared")
	writeLogin(t, host, "auth.json", fakeCodexLogin("old", 30*time.Second))
	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	var calls atomic.Int32
	a.refreshHost = func(context.Context, string, *store.AgentRecord) {
		calls.Add(1)
		writeLogin(t, host, "auth.json", fakeCodexLogin("new", 2*time.Hour))
	}
	tc := testAdminTenant(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		ag := &store.AgentRecord{ID: fmt.Sprintf("codex-%d", i), Backend: "codex", Env: map[string]string{"CODEX_HOME": host}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated); err != nil {
				t.Error(err)
				return
			}
			env := map[string]string{}
			sharedEnv(tc, ag, AuthPolicyIsolated, env)
			raw, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "auth.json"))
			if err != nil {
				t.Error(err)
				return
			}
			if string(raw) == "" || containsHostRefresh(raw) {
				t.Error("projected Codex credential contains the host refresh token")
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
}

func containsHostRefresh(raw []byte) bool {
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return true
	}
	var visit func(any) bool
	visit = func(v any) bool {
		switch value := v.(type) {
		case []any:
			for _, item := range value {
				if visit(item) {
					return true
				}
			}
		case map[string]any:
			for key, item := range value {
				if key == "refresh_token" && item != "" {
					return true
				}
				if visit(item) {
					return true
				}
			}
		}
		return false
	}
	return visit(doc)
}

func TestCodexAdminAuthCommandKeepsHostCredential(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	host := filepath.Join(home, ".codex")
	writeLogin(t, host, "auth.json", fakeCodexLogin("access", 2*time.Hour))
	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	tc := testAdminTenant(t)
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Env: map[string]string{"CODEX_HOME": host}}
	private, err := auth.validateCodexHome(tc, ag)
	require.NoError(t, err)
	require.NotEqual(t, host, private)
	unlock, err := auth.lockAuth(context.Background(), tc, ag)
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd, cleanup, err := auth.authCommand(ctx, tc, ag, "/bin/true", nil, map[string]string{"CODEX_HOME": private}, false)
	require.NoError(t, err)
	defer cleanup()
	require.Contains(t, cmd.Env, "CODEX_HOME="+private)
}
