package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestCodexDefaultLoginIsIndependentFromTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	terminal := filepath.Join(home, ".codex")
	legacy := fakeCodexLogin("external", -time.Hour)
	writeLogin(t, terminal, "auth.json", legacy)
	writeLogin(t, terminal, "config.toml", "model = \"example\"\n")
	writeLogin(t, terminal, "sessions/old.jsonl", "history")
	alias := filepath.Join(home, "alias")
	require.NoError(t, os.Symlink(terminal, alias))
	a := NewAdapter(nil, nil)
	a.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	admin, member := testAdminTenant(t), sharedMember(t)
	ag := &store.AgentRecord{ID: "codex", Enabled: true, Backend: "codex", Env: map[string]string{"CODEX_PATH": authFixture(t, "codex")}}
	custom := &store.AgentRecord{ID: "custom", Enabled: true, Backend: "custom-acp", Command: "npx", Args: []string{"-y", "@agentclientprotocol/codex-acp@latest"}, Env: map[string]string{"CODEX_HOME": alias}}
	owner, err := auth.validateCodexHome(admin, ag)
	require.NoError(t, err)
	require.NotEqual(t, terminal, owner)
	require.Equal(t, "codex:"+owner, auth.binding(member, custom))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	unlock, err := account.Lock(ctx, "codex", map[string]string{"CODEX_HOME": terminal})
	require.NoError(t, err)
	defer unlock()

	status := auth.Status(ctx, admin, ag)
	require.Equal(t, "signedOut", status.State)
	require.Equal(t, codexDefaultHint, status.Hint)
	require.NoFileExists(t, filepath.Join(owner, "auth.json"))
	require.FileExists(t, filepath.Join(owner, "config.toml"))
	writeLogin(t, owner, "auth.json", fakeCodexLoginWithRefresh("private", time.Now().Add(24*time.Hour), time.Now()))
	for _, tc := range []*tenant.Context{admin, member} {
		_, err := a.syncSharedAuth(ctx, tc, custom, AuthPolicySharedRO)
		require.NoError(t, err)
		env := map[string]string{}
		sharedEnv(tc, custom, AuthPolicySharedRO, env)
		raw, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "auth.json"))
		require.NoError(t, err)
		require.Contains(t, string(raw), "private")
		require.NotContains(t, string(raw), "external")
		require.False(t, containsHostRefresh(raw))
		if tc.IsAdmin() {
			require.FileExists(t, filepath.Join(env["CODEX_HOME"], "sessions/old.jsonl"))
			require.Equal(t, terminal, env["CODEX_SQLITE_HOME"])
		} else {
			require.NoFileExists(t, filepath.Join(env["CODEX_HOME"], "sessions/old.jsonl"))
		}
	}
	q, err := auth.QuotaEnv(ctx, member, custom)
	require.NoError(t, err)
	require.Equal(t, owner, q[account.HostCodexHomeEnv])
	flow, err := auth.Logout(admin, ag)
	require.NoError(t, err)
	waitAuthPhase(t, auth, admin, ag, flow.ID, "succeeded")
	got, err := os.ReadFile(filepath.Join(terminal, "auth.json"))
	require.NoError(t, err)
	require.Equal(t, legacy, string(got))
	require.NoFileExists(t, filepath.Join(owner, "auth.json"))
	require.NoFileExists(t, filepath.Join(q["CODEX_HOME"], "auth.json"))
	env := map[string]string{}
	sharedEnv(admin, ag, AuthPolicySharedRO, env)
	require.NoFileExists(t, filepath.Join(env["CODEX_HOME"], "auth.json"))
	require.FileExists(t, filepath.Join(env["CODEX_HOME"], "sessions/old.jsonl"))
}

func TestCodexPersonalMigrationSingleOwnerAndNoReimport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	data := t.TempDir()
	member := sharedMember(t)
	runtime := nonAdminCodexHome(member)
	writeLogin(t, runtime, "auth.json", fakeCodexLogin("old", -time.Hour))
	writeLogin(t, runtime, "config.toml", "model = \"local\"\n")
	writeLogin(t, runtime, "sessions/one", "preserved")
	ag := &store.AgentRecord{ID: "member", Backend: "codex", Enabled: true, Env: map[string]string{"OPENAI_API_KEY": "admin-key"}}
	var calls atomic.Int32
	adapters := []*Adapter{NewAdapter(nil, nil), NewAdapter(nil, nil)}
	for _, a := range adapters {
		auth := NewAgentAuth(a, "", data, nil)
		t.Cleanup(auth.Close)
		a.refreshHost = func(ctx context.Context, provider string, native *store.AgentRecord) {
			calls.Add(1)
			dir := native.Env["CODEX_HOME"]
			if provider != "codex" || dir == runtime || !strings.HasPrefix(dir, data+"/") || codexEnvKey(native.Env) != "" {
				t.Error("personal renewal used the wrong owner")
				return
			}
			raw, err := os.ReadFile(filepath.Join(runtime, "auth.json"))
			if err != nil || containsHostRefresh(raw) {
				t.Error("personal refresh token left in sandbox")
			}
			fresh := fakeCodexLoginWithRefresh("rotated", time.Now().Add(24*time.Hour), time.Now())
			if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(fresh), 0600); err != nil {
				t.Error(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			a := adapters[i%2]
			other := *ag
			other.ID = fmt.Sprint(i)
			if i%4 < 2 {
				if _, err := a.syncSharedAuth(ctx, member, &other, AuthPolicyIsolated); err != nil {
					t.Error(err)
				}
			} else if _, err := a.agentAuth.QuotaEnv(ctx, member, &other); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
	auth := adapters[0].agentAuth
	owner, err := auth.validateCodexHome(member, ag)
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(owner, "auth.json"))
	require.NoError(t, err)
	require.Contains(t, string(raw), "host-only")
	raw, err = os.ReadFile(filepath.Join(runtime, "auth.json"))
	require.NoError(t, err)
	require.False(t, containsHostRefresh(raw))
	require.Contains(t, string(raw), "rotated")
	require.FileExists(t, filepath.Join(runtime, "sessions/one"))
	env := map[string]string{"CODEX_API_KEY": "admin-key", "CODEX_SQLITE_HOME": owner}
	sharedEnv(member, ag, AuthPolicyIsolated, env)
	injectCodexEnv(member, env, AuthPolicyIsolated)
	require.Equal(t, runtime, env["CODEX_HOME"])
	require.Empty(t, codexEnvKey(env))
	require.Empty(t, env["CODEX_SQLITE_HOME"])
	other := sharedMember(t)
	other.UserID++
	require.NotEqual(t, auth.binding(member, ag), auth.binding(other, ag))
	require.NoError(t, os.Remove(filepath.Join(owner, "auth.json")))
	writeLogin(t, runtime, "auth.json", fakeCodexLogin("stale", -time.Hour))
	_, err = adapters[1].syncSharedAuth(ctx, member, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(owner, "auth.json"))
	require.NoFileExists(t, filepath.Join(runtime, "auth.json"))
	require.EqualValues(t, 1, calls.Load())
}

func TestCodexDefaultImportsOnlyStaticKeyOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	terminal := filepath.Join(home, ".codex")
	login := `{"OPENAI_API_KEY":"fixture","tokens":{"refresh_token":"terminal-only"}}`
	writeLogin(t, terminal, "auth.json", login)
	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	tc := testAdminTenant(t)
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Env: map[string]string{"CODEX_PATH": authFixture(t, "codex")}}
	owner, err := auth.validateCodexHome(tc, ag)
	require.NoError(t, err)
	require.Equal(t, "configured", auth.Status(context.Background(), tc, ag).State)
	raw, err := os.ReadFile(filepath.Join(owner, "auth.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"auth_mode":"apikey","OPENAI_API_KEY":"fixture"}`, string(raw))
	flow, err := auth.Logout(tc, ag)
	require.NoError(t, err)
	waitAuthPhase(t, auth, tc, ag, flow.ID, "succeeded")
	require.Equal(t, "signedOut", auth.Status(context.Background(), tc, ag).State)
	require.NoFileExists(t, filepath.Join(owner, "auth.json"))
	raw, err = os.ReadFile(filepath.Join(terminal, "auth.json"))
	require.NoError(t, err)
	require.Equal(t, login, string(raw))
}

func TestCodexRejectedAndRemovedLoginRetainsReason(t *testing.T) {
	a := NewAdapter(nil, nil)
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	tc := testAdminTenant(t)
	dir := t.TempDir()
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Env: map[string]string{"CODEX_HOME": dir}}
	writeLogin(t, dir, "auth.json", fakeCodexLogin("expired", -time.Hour))
	a.refreshHost = func(context.Context, string, *store.AgentRecord) {
		require.NoError(t, os.Remove(filepath.Join(dir, "auth.json")))
	}
	for range 2 {
		_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
		require.ErrorIs(t, err, errRenewRejected)
		status := auth.Status(context.Background(), tc, ag)
		require.Equal(t, "signedOut", status.State)
		require.Equal(t, errRenewRejected.Error(), status.Hint)
	}
}

func TestCodexActiveRotationRetiresOnlyAfterTurn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := NewAdapter(nil, nil)
	defer a.CloseAll()
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("codex", "ok")
	ag.Backend = "codex"
	owner, err := auth.validateCodexHome(tc, ag)
	require.NoError(t, err)
	writeLogin(t, owner, "auth.json", fakeCodexLogin("initial", 3*time.Hour))
	req := actor.RunRequest{Tenant: tc, Agent: ag, CWD: tc.WorkspaceRoot, ThreadID: "waiting-for-approval", Profile: actor.ProfileChat}
	ctx := context.Background()
	l, err := a.prepareLaunch(ctx, req)
	require.NoError(t, err)
	c, err := a.reserve(ctx, req, l, false)
	require.NoError(t, err)
	require.True(t, a.maintainAuthOnce(ctx, tc, ag, l, c))
	require.False(t, c.retired)
	writeLogin(t, owner, "auth.json", fakeCodexLogin("updated", 4*time.Hour))
	require.True(t, a.maintainAuthOnce(ctx, tc, ag, l, c))
	require.True(t, c.retired)
	require.True(t, c.isAlive())
	a.release(l.key, c, true)
	select {
	case <-c.waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("old login still held after the turn")
	}
	next, err := a.acquireConn(ctx, req)
	require.NoError(t, err)
	require.NotSame(t, c, next)
	require.NotEqual(t, l.config, next.configHash)
	a.release(l.key, next, true)
}

func TestCodexPersonalOwnerOnlyMountedForAuth(t *testing.T) {
	sb := sandbox.NewEngine(sandbox.ModeStrict, false)
	if !sb.CanIsolate() {
		t.Skip("bwrap unavailable")
	}
	t.Setenv("HOME", t.TempDir())
	tc := sharedMember(t)
	a := NewAdapter(nil, sb)
	defer a.CloseAll()
	auth := NewAgentAuth(a, "", t.TempDir(), nil)
	defer auth.Close()
	bin := filepath.Join(t.TempDir(), "fake-codex")
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_PATH": bin}}
	owner, err := auth.validateCodexHome(tc, ag)
	require.NoError(t, err)
	writeLogin(t, nonAdminCodexHome(tc), "auth.json", fakeCodexLogin("member", -time.Hour))
	script := fmt.Sprintf(`#!/bin/sh
set -eu
test "$CODEX_HOME" = "%s"
grep -q host-only "$CODEX_HOME/auth.json"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}' ;;
    *'"method":"account/read"'*)
      echo '%s' > "$CODEX_HOME/auth.json"
      echo '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
      ;;
  esac
done
`, owner, fakeCodexLogin("fresh", time.Hour*5))
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	_, err = a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
	require.NoError(t, err)
	env := map[string]string{}
	sharedEnv(tc, ag, AuthPolicyIsolated, env)
	spec, err := sb.WrapCommandWithMounts(tc, tc.WorkspaceRoot, "/bin/sh", []string{"-c", `test ! -e "$1/auth.json" && grep -q fresh "$CODEX_HOME/auth.json" && ! grep -q host-only "$CODEX_HOME/auth.json"`, "sh", owner}, env, buildAgentSandboxMounts(tc, ag, AuthPolicyIsolated))
	require.NoError(t, err)
	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir, cmd.Env = spec.Dir, spec.Env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestCodexRenewalFailureIsClassifiedAndRedacted(t *testing.T) {
	for _, test := range []struct {
		name, reply, diagnostic string
		want                    error
	}{
		{"revoked", `{"id":2,"error":{"message":"refresh token was revoked (private-detail)"}}`, "", errRenewRejected},
		{"network", `{"id":2,"error":{"message":"connection refused (private-detail)"}}`, "", errRenewNetwork},
		{"stderr", `{"id":2,"result":{"account":null,"requiresOpenaiAuth":true}}`, "refresh_token_reused private-detail", errRenewRejected},
		{"unchanged", `{"id":2,"result":{"account":{"type":"chatgpt"}}}`, "", errRenewUnchanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := NewAdapter(nil, nil)
			auth := NewAgentAuth(a, "", t.TempDir(), nil)
			defer auth.Close()
			tc := testAdminTenant(t)
			dir := t.TempDir()
			bin := filepath.Join(t.TempDir(), "fake-codex")
			script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}' ;;
    *'"method":"account/read"'*)
      echo '%s' >&2
      echo '%s'
      ;;
  esac
done
`, test.diagnostic, test.reply)
			require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
			ag := &store.AgentRecord{ID: "codex", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_HOME": dir, "CODEX_PATH": bin}}
			key := auth.binding(tc, ag)
			writeLogin(t, dir, "auth.json", fakeCodexLoginWithRefresh("a", time.Now().Add(-time.Minute), time.Now().Add(-8*24*time.Hour)))
			_, err := a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
			require.ErrorIs(t, err, errCodexLogin)
			require.ErrorIs(t, err, test.want)
			require.NotContains(t, err.Error(), "private-detail")
			status := auth.Status(context.Background(), tc, ag)
			require.Equal(t, test.want.Error(), status.Hint)
			require.NotEqual(t, "connected", status.State)
			f := a.renewalFailure(key)
			f.retry = time.Now().Add(-time.Second)
			require.Equal(t, errors.Is(test.want, errRenewRejected), f.blocked())
			// A new login clears even a permanent rejection immediately.
			writeLogin(t, dir, "auth.json", fakeCodexLoginWithRefresh("b", time.Now().Add(time.Hour*5), time.Now()))
			_, err = a.syncSharedAuth(context.Background(), tc, ag, AuthPolicyIsolated)
			require.NoError(t, err)
			require.Nil(t, a.renewalFailure(key).cause)
			require.Empty(t, auth.Status(context.Background(), tc, ag).Hint)
		})
	}
}
