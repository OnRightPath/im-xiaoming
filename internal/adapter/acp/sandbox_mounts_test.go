package acp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestBuildAgentSandboxMounts_IsolatedDefaultZeroHostCredentialsAndZeroRW(t *testing.T) {
	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        4,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws-alice"),
		SkillsRoot:    filepath.Join(tmp, "skills-alice"),
		RuntimeRoot:   filepath.Join(tmp, "runtime-alice"),
	}

	// Admin gets no extra bwrap mounts (runs directly).
	adminTC := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin}
	require.Nil(t, buildAgentSandboxMounts(adminTC, &store.AgentRecord{ID: "codex", Backend: "codex"}, AuthPolicyIsolated))

	agents := []*store.AgentRecord{
		{ID: "codex", Backend: "codex", Command: "/home/u/.local/share/im-xiaoming/codex-acp-bin/npx"},
		{ID: "antigravity", Backend: "antigravity", Command: "/home/u/.local/bin/agy"},
		{ID: "kimi", Backend: "kimi", Command: "/home/u/.kimi-code/bin/kimi"},
		{ID: "claude", Backend: "claude", Command: "/home/u/.local/bin/claude"},
		{ID: "pi", Backend: "pi", Command: "/usr/bin/npx"},
		{ID: "opencode", Backend: "opencode", Command: "/home/u/.local/bin/opencode"},
		{ID: "minimax", Backend: "minimax", Command: "/home/u/.local/bin/mcode"},
		{ID: "commandcode", Backend: "commandcode", Command: "/home/u/.local/bin/cmdc"},
	}

	for _, ag := range agents {
		mounts := buildAgentSandboxMounts(tc, ag, AuthPolicyIsolated)
		for _, m := range mounts {
			require.True(t, m.ReadOnly, "agent %s must NEVER receive RW host mount: %+v", ag.ID, m)
			require.NotContains(t, m.Src, "agent-accounts")
			require.NotContains(t, m.Src, "auth.json")
			require.NotContains(t, m.Src, "credentials")
			require.NotContains(t, m.Src, "oauth")
			require.NotContains(t, m.Src, "acp_token")
			require.NotContains(t, m.Src, "config.yaml")
			require.NotContains(t, m.Src, "config.toml")
			require.NotContains(t, m.Src, "hooks.json")
			require.NotContains(t, m.Src, "mcp_config.json")
		}
	}
}

func TestBuildAgentSandboxMounts_SharedROStagesLeafAuthAndNeverMountsHostAuthRW(t *testing.T) {
	tmp := t.TempDir()
	fakeHostCodex := filepath.Join(tmp, "host-codex")
	require.NoError(t, os.MkdirAll(fakeHostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fakeHostCodex, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-test"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(fakeHostCodex, "history.jsonl"), []byte("admin-secret-chat\n"), 0o600))

	tc := &tenant.Context{
		UserID:        4,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws-alice"),
		SkillsRoot:    filepath.Join(tmp, "skills-alice"),
		RuntimeRoot:   filepath.Join(tmp, "runtime-alice"),
	}
	require.NoError(t, tc.EnsureDirs())

	// Codex stages ONLY auth.json & config.toml into tenant's isolated .codex; never mounts host .codex or copies history.
	ad := NewAdapter(nil, nil)
	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Env: map[string]string{"CODEX_HOME": fakeHostCodex}}
	_, err := ad.syncSharedAuth(context.Background(), tc, ag, AuthPolicySharedRO)
	require.NoError(t, err)
	codexMounts := buildAgentSandboxMounts(tc, ag, AuthPolicySharedRO)
	for _, m := range codexMounts {
		require.True(t, m.ReadOnly, "shared-ro must NEVER return RW mount: %+v", m)
		require.NotContains(t, m.Src, "agent-accounts")
		require.NotEqual(t, fakeHostCodex, m.Src, "must not mount entire host .codex directory")
	}
	stagedAuth := filepath.Join(tc.RuntimeRoot, sharedDir(LookupProvider(ag), ag), "home", ".codex", "auth.json")
	raw, err := os.ReadFile(stagedAuth)
	require.NoError(t, err)
	require.Contains(t, string(raw), "sk-test")
	// Admin history must NEVER be staged into tenant runtime.
	_, histErr := os.Stat(filepath.Join(tc.RuntimeRoot, sharedDir(LookupProvider(ag), ag), "home", ".codex", "history.jsonl"))
	require.True(t, os.IsNotExist(histErr))

	// Modifying the tenant's staged copy must NEVER affect the host file.
	require.NoError(t, os.WriteFile(stagedAuth, []byte("tenant-tampered"), 0o600))
	hostRaw, err := os.ReadFile(filepath.Join(fakeHostCodex, "auth.json"))
	require.NoError(t, err)
	require.Contains(t, string(hostRaw), "sk-test")

	// Admin-only agent-accounts must never be staged or mounted even in shared-ro mode.
	teamDir := filepath.Join(tmp, "agent-accounts", "codex-1")
	require.NoError(t, os.MkdirAll(teamDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(teamDir, "auth.json"), []byte("team-secret"), 0o600))
	tc2 := &tenant.Context{
		UserID:        5,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws-bob"),
		SkillsRoot:    filepath.Join(tmp, "skills-bob"),
		RuntimeRoot:   filepath.Join(tmp, "runtime-bob"),
	}
	require.NoError(t, tc2.EnsureDirs())
	team := &store.AgentRecord{ID: "codex-team", Backend: "codex", Env: map[string]string{"CODEX_HOME": teamDir}}
	_, err = ad.syncSharedAuth(context.Background(), tc2, team, AuthPolicySharedRO)
	require.ErrorIs(t, err, ErrAuthUnsupported)
	teamMounts := buildAgentSandboxMounts(tc2, team, AuthPolicySharedRO)
	for _, m := range teamMounts {
		require.True(t, m.ReadOnly)
		require.NotContains(t, m.Src, "agent-accounts")
	}
	_, teamStagedErr := os.Stat(filepath.Join(tc2.RuntimeRoot, sharedDir(LookupProvider(team), team), "home", ".codex", "auth.json"))
	require.True(t, os.IsNotExist(teamStagedErr))

	// Antigravity mounts only immutable bin/builtin RO, never ~/.gemini or hooks/mcp/conversations.
	agMounts := buildAgentSandboxMounts(tc, &store.AgentRecord{ID: "antigravity", Backend: "antigravity", Command: "/home/u/.local/bin/agy"}, AuthPolicySharedRO)
	for _, m := range agMounts {
		require.True(t, m.ReadOnly, "antigravity mount must be read-only: %+v", m)
		require.False(t, strings.HasSuffix(m.Src, "/.gemini"), "must not mount entire ~/.gemini dir")
		require.NotContains(t, m.Src, "hooks.json")
		require.NotContains(t, m.Src, "mcp_config.json")
		require.NotContains(t, m.Src, "conversations")
	}

	// Claude never mounts ~/.claude or settings.json.
	claudeMounts := buildAgentSandboxMounts(tc, &store.AgentRecord{ID: "claude", Backend: "claude", Command: "/home/u/.local/bin/claude"}, AuthPolicySharedRO)
	for _, m := range claudeMounts {
		require.True(t, m.ReadOnly)
		require.False(t, strings.HasSuffix(m.Src, "/.claude"))
		require.NotContains(t, m.Src, "settings.json")
	}
}

func TestCodexRuntimeFollowsRegisteredLauncherAcrossInstallNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".local", "share", "renamed-runtime")
	launcher := filepath.Join(root, "codex-acp-bin", "npx")
	require.NoError(t, os.MkdirAll(filepath.Dir(launcher), 0700))
	require.NoError(t, os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0700))

	cmd, _, _, ok := LookupProviderByID("codex").ResolveLaunch(home, true)
	require.True(t, ok)
	require.Equal(t, launcher, cmd)
	require.Equal(t, root, codexACPRuntimeRoot(cmd))
	require.Empty(t, codexACPRuntimeRoot(filepath.Join(home, "codex-acp-bin", "npx")))

	tc := &tenant.Context{
		UserID: 4, Username: "alice", Role: tenant.RoleUser,
		WorkspaceRoot: filepath.Join(home, "workspace"),
		SkillsRoot:    filepath.Join(home, "skills"),
		RuntimeRoot:   filepath.Join(home, "runtime"),
	}
	mounts := buildAgentSandboxMounts(tc, &store.AgentRecord{
		ID: "codex", Backend: "codex", Command: cmd,
	}, AuthPolicySharedRO)
	require.Contains(t, mounts, sandbox.MountSpec{Src: root, Dst: root, ReadOnly: true})
	for _, mount := range mounts {
		require.NotEqual(t, filepath.Join(home, ".local", "share", "im-xiaoming"), mount.Src)
	}
}

func TestInjectCodexEnv_IsolatesNonAdminCodexHome(t *testing.T) {
	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        7,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}
	env := map[string]string{"CODEX_HOME": "/host/admin/.codex"}
	injectCodexEnv(tc, env, AuthPolicyIsolated)

	require.Equal(t, filepath.Join(tc.RuntimeRoot, "home", ".codex"), env["CODEX_HOME"])
	require.Empty(t, env["IM_XIAOMING_HOST_CODEX_HOME"])
	require.Empty(t, env["OPENAI_API_KEY"])
}

func TestSandbox_WithMountsKeepsOtherTenantWorkspaceHidden(t *testing.T) {
	eng := sandbox.NewEngine(sandbox.ModeStrict, false)
	_, ok := eng.Probe()
	if !ok {
		t.Skip("bwrap unavailable in this environment")
	}

	tmp := t.TempDir()
	aliceWS := filepath.Join(tmp, "ws-alice")
	bobWS := filepath.Join(tmp, "ws-bob")
	require.NoError(t, os.MkdirAll(aliceWS, 0o755))
	require.NoError(t, os.MkdirAll(bobWS, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(aliceWS, "ok.txt"), []byte("alice-data"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bobWS, "secret.txt"), []byte("bob-secret"), 0o644))

	tc := &tenant.Context{
		UserID:        4,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: aliceWS,
		SkillsRoot:    filepath.Join(tmp, "skills-alice"),
		RuntimeRoot:   filepath.Join(tmp, "runtime-alice"),
	}

	script := "cat ok.txt && test ! -e " + bobWS + "/secret.txt"
	spec, err := eng.WrapCommandWithMounts(tc, aliceWS, "/bin/sh", []string{"-c", script}, nil, nil)
	require.NoError(t, err)
	require.True(t, spec.Sandboxed)

	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	require.Equal(t, "alice-data", strings.TrimSpace(string(out)))
}

func TestLiveNonAdminAgentProbesInStrictBwrap(t *testing.T) {
	if os.Getenv("IM_XIAOMING_LIVE_NONADMIN_PROBE") == "" {
		t.Skip("set IM_XIAOMING_LIVE_NONADMIN_PROBE=1 to probe live host ACP agents as non-admin")
	}
	dataDir := os.Getenv("IM_XIAOMING_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.Getenv("HOME"), ".im-xiaoming")
	}
	ctrl, err := store.NewControlStore(dataDir)
	require.NoError(t, err)
	defer ctrl.Close()

	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        999,
		Username:      "smoke-nonadmin",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}
	ad := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeStrict, false))
	ad.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	defer ad.CloseAll()

	agents, err := ctrl.ListAgents()
	require.NoError(t, err)
	for _, ag := range agents {
		if !ag.Enabled || ag.AdminOnly || ag.ID == "commandcode" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		meta, err := ad.ProbeAgent(ctx, tc, ag, tc.WorkspaceRoot, "", "", actor.ProbeCached)
		cancel()
		require.NoError(t, err, "agent %s (%s) failed non-admin bwrap probe", ag.ID, ag.Name)
		t.Logf("OK %s (%s): modes=%d opts=%d", ag.ID, ag.Name, len(meta.Modes), len(meta.ConfigOptions))
	}
}

func TestLiveNonAdminAgentTurnsInStrictBwrap(t *testing.T) {
	if os.Getenv("IM_XIAOMING_LIVE_NONADMIN_TURN") == "" {
		t.Skip("set IM_XIAOMING_LIVE_NONADMIN_TURN=1 to run live non-admin turns in strict bwrap")
	}
	dataDir := os.Getenv("IM_XIAOMING_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.Getenv("HOME"), ".im-xiaoming")
	}
	ctrl, err := store.NewControlStore(dataDir)
	require.NoError(t, err)
	defer ctrl.Close()

	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        999,
		Username:      "smoke-nonadmin",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}
	require.NoError(t, tc.EnsureDirs())

	ad := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeStrict, false))
	ad.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	defer ad.CloseAll()

	filterRaw := strings.TrimSpace(os.Getenv("IM_XIAOMING_LIVE_NONADMIN_AGENTS"))
	filter := map[string]bool{}
	if filterRaw != "" {
		for _, id := range strings.Split(filterRaw, ",") {
			if s := strings.TrimSpace(id); s != "" {
				filter[s] = true
			}
		}
	}

	agents, err := ctrl.ListAgents()
	require.NoError(t, err)
	tested := 0
	for _, ag := range agents {
		if !ag.Enabled || ag.AdminOnly {
			continue
		}
		if len(filter) > 0 && !filter[ag.ID] {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		var out strings.Builder
		res, runErr := ad.RunTurn(ctx, actor.RunRequest{
			Tenant:         tc,
			ThreadID:       "live-turn-" + ag.ID,
			Agent:          ag,
			CWD:            tc.WorkspaceRoot,
			Profile:        actor.ProfileChat,
			Model:          ag.DefaultModel,
			ThinkingEffort: ag.DefaultEffort,
			Prompt:         "Reply with exactly one word: PONG",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					data, _ := ev.Data.(map[string]string)
					out.WriteString(data["text"])
				}
			},
		})
		cancel()
		require.NoError(t, runErr, "agent %s (%s) failed live non-admin turn", ag.ID, ag.Name)
		require.Equal(t, "end_turn", res.StopReason)
		require.True(t, strings.TrimSpace(out.String()) == "PONG", "agent %s did not return the test response", ag.ID)
		tested++
		t.Logf("PASS %s: model=%s effort=%s stop=%s", ag.ID, ag.DefaultModel, ag.DefaultEffort, res.StopReason)
	}
	require.Positive(t, tested, "no enabled member agent matched the requested filter")
}

func TestAgyKeepsAgentAPIBinTenantWritable(t *testing.T) {
	host := t.TempDir()
	t.Setenv("HOME", host)
	rel := filepath.Join(".gemini", "antigravity-cli", "bin")
	require.NoError(t, os.MkdirAll(filepath.Join(host, rel), 0700))
	tc := &tenant.Context{Role: tenant.RoleUser, RuntimeRoot: t.TempDir()}
	ag := &store.AgentRecord{ID: "antigravity", Backend: "antigravity"}
	for _, policy := range []string{AuthPolicyIsolated, AuthPolicySharedRO} {
		for _, m := range buildAgentSandboxMounts(tc, ag, policy) {
			require.NotEqual(t, filepath.Join(host, rel), m.Src)
			require.False(t, strings.HasSuffix(m.Dst, rel))
			require.True(t, m.ReadOnly)
		}
	}
}

func TestAgyRuntimeInStrictScopedSandbox(t *testing.T) {
	sb := sandbox.NewEngine(sandbox.ModeStrict, false)
	if !sb.CanIsolate() {
		t.Skip("bwrap unavailable")
	}
	host := t.TempDir()
	t.Setenv("HOME", host)
	for _, path := range []string{"antigravity/bin", "antigravity-cli/builtin", "antigravity-cli/bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(host, ".gemini", path), 0700))
	}
	ag := &store.AgentRecord{ID: "antigravity", Backend: "antigravity"}
	for _, role := range []string{tenant.RoleUser, tenant.RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			root := t.TempDir()
			tc := (&tenant.Context{Role: role, WorkspaceRoot: t.TempDir(), RuntimeRoot: t.TempDir()}).WithSharedWorkspace(root, true)
			require.NoError(t, tc.EnsureDirs())
			env := map[string]string{}
			sharedEnv(tc, ag, AuthPolicySharedRO, env)
			mounts := buildAgentSandboxMounts(tc, ag, AuthPolicySharedRO)
			script := `set -eu
dir="$HOME/.gemini/antigravity-cli/bin"
mkdir -p "$dir"
tmp=$(mktemp "$dir/.agentapi.XXXXXX.tmp")
mv "$tmp" "$dir/agentapi"
test -f "$dir/agentapi"
! touch ./denied
test ! -f ./denied
`
			spec, err := sb.WrapCommandWithMounts(tc, root, "/bin/sh", []string{"-c", script}, env, mounts)
			require.NoError(t, err)
			require.True(t, spec.Sandboxed)
			cmd := exec.Command(spec.Binary, spec.Args...)
			cmd.Dir, cmd.Env = spec.Dir, spec.Env
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			require.FileExists(t, filepath.Join(env["HOME"], ".gemini", "antigravity-cli", "bin", "agentapi"))
			require.NoFileExists(t, filepath.Join(host, ".gemini", "antigravity-cli", "bin", "agentapi"))
		})
	}
}
