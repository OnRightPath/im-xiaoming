package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

func TestIsolatedCapabilitiesDeniedEvenForAdmin(t *testing.T) {
	dir := t.TempDir()
	c := connClient{tc: &tenant.Context{Role: tenant.RoleAdmin, WorkspaceRoot: dir}, agent: &store.AgentRecord{Backend: "isolated"}, cwd: dir}
	if _, err := c.ReadTextFile(t.Context(), sdk.ReadTextFileRequest{Path: "/etc/passwd"}); err == nil {
		t.Fatal("read escaped")
	}
	if _, err := c.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: "file", Content: "x"}); err == nil {
		t.Fatal("write escaped")
	}
	if _, err := c.CreateTerminal(t.Context(), sdk.CreateTerminalRequest{Command: "true"}); err == nil {
		t.Fatal("terminal escaped")
	}
	if len(c.sessionMCPServers()) != 0 {
		t.Fatal("host MCP leaked")
	}
	a := NewAdapter(policy.NewGate(nil), nil)
	ag := &store.AgentRecord{ID: "isolated-missing", Command: "true", Enabled: true}
	if _, err := a.ProbeAgent(t.Context(), c.tc, ag, dir, "", "", actor.ProbeCached); err == nil {
		t.Fatal("missing profile fell back to native")
	}
}

func TestIsolatedBackgroundTurnRequiresProjectGrant(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), nil)
	_, err := a.RunTurn(t.Context(), actor.RunRequest{Tenant: &tenant.Context{Role: tenant.RoleAdmin}, Agent: &store.AgentRecord{Backend: "isolated"}, Profile: actor.ProfileReview})
	if err == nil {
		t.Fatal("isolated background turn bypassed the grant")
	}
}

func TestGuestProbeNeedsNoCredentials(test *testing.T) {
	adapter := NewAdapter(policy.NewGate(nil), nil)
	profiles, err := isolated.Load("../../../deploy/isolated/kvm/profiles.json")
	require.NoError(test, err)
	adapter.profiles = profiles
	agent := &store.AgentRecord{ID: "isolated-claude-kvm", Backend: "isolated", Command: "isolated:isolated-claude-kvm", Enabled: true, AdminOnly: true}
	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}
	plan, err := adapter.prepareIsolation(test.Context(), admin, agent, true)
	require.NoError(test, err)
	require.Empty(test, plan.secret)
	require.Empty(test, plan.profile.Credential)
	require.Empty(test, plan.profile.SOCKS)
	require.Empty(test, plan.profile.Hosts)
	require.NotNil(test, plan.profile.KVM)
	_, err = adapter.IsolationTarget(test.Context(), admin, agent)
	require.ErrorContains(test, err, "隔离凭据服务不可用")
}

func TestClaudeIsolatedHandshake(t *testing.T) {
	config := os.Getenv("IM_TEST_ISOLATED")
	if config == "" {
		t.Skip("set IM_TEST_ISOLATED to an installed profile list")
	}
	profiles, err := isolated.Load(config)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAdapter(policy.NewGate(nil), nil)
	a.profiles = profiles
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	ag := &store.AgentRecord{ID: "isolated-claude", Backend: "isolated", Command: "isolated:isolated-claude", AdminOnly: true, Enabled: true}
	res := a.TestAgent(ctx, &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}, ag, dir)
	t.Logf("reachable=%v version=%s protocol=%d authRequired=%v err=%s", res.Reachable, res.AgentVersion, res.ProtocolVersion, res.AuthRequired, res.Error)
	if !res.Reachable || !res.OK && !res.AuthRequired {
		t.Fatalf("probe failed: %s %s", res.Error, res.Stderr)
	}
}

func TestIsolationRevisionAndLaunchInvalidation(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), nil)
	dir := t.TempDir()
	auth := NewAgentAuth(a, "", dir, nil)
	defer auth.Close()
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	ag := &store.AgentRecord{ID: "isolated-test", Command: "isolated:isolated-test", Backend: "isolated", AdminOnly: true, Enabled: true}
	p := isolated.Profile{ID: ag.ID, Name: "Test", Image: "sha256:" + strings.Repeat("a", 64), Command: []string{"test"}, Credential: "ANTHROPIC_API_KEY", SOCKS: "127.0.0.1:1234", Hosts: []string{"api.anthropic.com"}}
	a.profiles = map[string]isolated.Profile{ag.ID: p}
	a.profilesFile = filepath.Join(dir, "profiles.json")
	require.NoError(t, auth.saveSecrets(tc, ag, map[string]string{p.Credential: "test-value"}))
	rev, err := a.IsolationTarget(t.Context(), tc, ag)
	require.NoError(t, err)
	req := actor.RunRequest{Tenant: tc, Agent: ag, Profile: actor.ProfileChat, Files: map[string]runner.File{}, IsolationRevision: rev.Revision}
	public, err := json.Marshal(rev)
	require.NoError(t, err)
	require.NotContains(t, string(public), rev.Revision)
	require.NotContains(t, string(public), "test-value")
	ctx, release, err := a.beginGuest(t.Context(), req)
	require.NoError(t, err)
	defer release()
	old := p.Clone()
	p.SSH = "test-remote"
	_, err = a.UpdateIsolatedProfile(p)
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	release()
	_, err = a.spawnIsolated(t.Context(), req)
	require.ErrorContains(t, err, "重新授权")
	_, err = a.UpdateIsolatedProfile(old)
	require.NoError(t, err)
	rev2, err := a.IsolationTarget(t.Context(), tc, ag)
	require.NoError(t, err)
	require.NotEqual(t, rev, rev2)
	ctx, release, err = a.beginGuest(t.Context(), req)
	require.NoError(t, err)
	defer release()
	finish, err := a.beginAuthChange(auth.binding(tc, ag), ag.ID)
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	_, err = a.IsolationTarget(t.Context(), tc, ag)
	require.ErrorIs(t, err, ErrAuthBusy)
	finish()
	rev3, err := a.IsolationTarget(t.Context(), tc, ag)
	require.NoError(t, err)
	require.NotEqual(t, rev2, rev3)
	require.NoError(t, auth.saveSecrets(tc, ag, map[string]string{p.Credential: "changed"}))
	rev4, err := a.IsolationTarget(t.Context(), tc, ag)
	require.NoError(t, err)
	require.NotEqual(t, rev3, rev4)
	release()
	require.Empty(t, a.guestRuns)
	require.Empty(t, a.guestSlots.waiting)
	require.Zero(t, a.guestSlots.active)
	require.Zero(t, a.guestSlots.used)
}

func TestRelayBindingAndSharedSandbox(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	a := NewAdapter(policy.NewGate(nil), nil)
	a.SetControlStore(ctrl)
	defer a.CloseAll()
	auth := NewAgentAuth(a, "", dir, nil)
	auth.SetControlStore(ctrl)
	defer auth.Close()
	p := isolated.Profile{ID: "isolated-claude", Name: "Claude", Command: []string{"claude-agent-acp"}, Image: "sha256:" + strings.Repeat("b", 64), Credential: "ANTHROPIC_API_KEY", SOCKS: "127.0.0.1:1234", Hosts: []string{"api.anthropic.com", "relay.example.org"}}
	a.profiles = map[string]isolated.Profile{p.ID: p}
	a.profilesFile = filepath.Join(dir, "profiles.json")
	relay := &store.RelayProfile{ID: "relay", Provider: "claude", BaseURL: "https://relay.example.org", APIKey: "first-value"}
	require.NoError(t, ctrl.UpsertRelayProfile(relay))
	ag := &store.AgentRecord{ID: "isolated-claude-2", Backend: "isolated", Command: "isolated:" + p.ID, RelayID: relay.ID, Enabled: true, AdminOnly: true}
	require.NoError(t, ctrl.CreateAgent(ag))
	require.Error(t, ctrl.CreateAgent(&store.AgentRecord{ID: ag.ID, Command: "bad"}))
	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	target, err := a.IsolationTarget(t.Context(), admin, ag)
	require.NoError(t, err)
	require.Equal(t, []string{"relay.example.org"}, target.Hosts)
	require.Equal(t, p, a.IsolatedProfiles()[0])
	plan, err := a.prepareIsolation(t.Context(), admin, ag, true)
	require.NoError(t, err)
	require.Empty(t, plan.secret)
	require.Empty(t, plan.profile.Hosts)
	local := &store.AgentRecord{ID: "claude-2", Backend: "claude", Command: "claude-agent-acp", RelayID: relay.ID, AdminOnly: true, Enabled: true}
	require.NoError(t, ctrl.CreateAgent(local))
	env := map[string]string{"ANTHROPIC_AUTH_TOKEN": "old", "CLAUDE_CODE_OAUTH_TOKEN": "other"}
	require.NoError(t, a.injectClaudeRelay(actor.RunRequest{Tenant: admin, Agent: local}, env))
	require.Empty(t, env["ANTHROPIC_AUTH_TOKEN"])
	require.Empty(t, env["CLAUDE_CODE_OAUTH_TOKEN"])
	require.Equal(t, relay.BaseURL, env["ANTHROPIC_BASE_URL"])
	require.Equal(t, relay.APIKey, env["ANTHROPIC_API_KEY"])
	require.Error(t, a.injectClaudeRelay(actor.RunRequest{Tenant: &tenant.Context{Role: tenant.RoleUser}, Agent: local}, env))
	hash := a.computeConnConfigHash(local)
	relay.APIKey = "new-value"
	require.NoError(t, ctrl.UpsertRelayProfile(relay))
	require.NotEqual(t, hash, a.computeConnConfigHash(local))
	req := actor.RunRequest{Tenant: admin, Agent: ag, Profile: actor.ProfileChat, IsolationRevision: target.Revision}
	_, err = a.spawnIsolated(t.Context(), req)
	require.ErrorContains(t, err, "重新授权")
	ctx, release, err := a.beginGuest(t.Context(), req)
	require.NoError(t, err)
	defer release()
	p.Hosts = []string{"api.anthropic.com"}
	_, err = a.UpdateIsolatedProfile(p)
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	_, err = a.IsolationTarget(t.Context(), admin, ag)
	require.ErrorContains(t, err, "中转域名")
}
