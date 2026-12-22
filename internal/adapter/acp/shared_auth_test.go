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
