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
	if _, err := a.ProbeAgent(t.Context(), c.tc, ag, dir, "", ""); err == nil {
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
	_, err = a.spawnIsolated(t.Context(), req, false)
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
