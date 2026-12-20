package workbench_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func TestAdminACPManagement_EnvPatchCloneRestartMCPAndEviction(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)

	acpAdapter := acp.NewAdapter(gate, sb)
	acpAdapter.SetControlStore(ctrl)
	defer acpAdapter.CloseAll()

	rt := actor.NewRuntime(j, p, ws, gate, ctrl, acpAdapter)
	defer rt.Close()

	cfg := config.Default()
	cfg.DataDir = dir
	svc := workbench.NewService(cfg, ctrl, j, p, ws, gate, rt, nil)
	svc.SetSystemController(acpAdapter, nil, sb)
	profilePath := filepath.Join(dir, "isolated-agents.json")
	require.NoError(t, os.WriteFile(profilePath, []byte(`[{"id":"isolated-claude","name":"Claude","image":"local/claude:1","command":["claude-agent-acp"],"hosts":["api.anthropic.com"],"socks":"127.0.0.1:9050"}]`), 0o600))
	require.NoError(t, acpAdapter.RegisterIsolated(profilePath))
	authSvc := acp.NewAgentAuth(acpAdapter, "", dir, nil)
	authSvc.SetControlStore(ctrl)
	defer authSvc.Close()
	svc.SetAgentAuthInspector(authSvc)

	adminTC := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	userTC := &tenant.Context{UserID: 2, Username: "member", Role: tenant.RoleUser, WorkspaceRoot: dir}
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.clone", json.RawMessage(`{"sourceId":"missing-agent","newId":"clone-missing"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)

	_, err = svc.Dispatch(context.Background(), userTC, "admin.isolated.profile.update", json.RawMessage(`{"id":"isolated-claude"}`))
	require.ErrorIs(t, err, tenant.ErrForbidden)
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.isolated.profile.update", json.RawMessage(`{
		"id":"isolated-claude","image":"local/claude:2","command":["claude-agent-acp"],
		"ssh":"claude-local","socks":"0.0.0.0:9050","hosts":["api.anthropic.com"],"credential":"CLAUDE_API_KEY"
	}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	require.Equal(t, "local/claude:1", acpAdapter.IsolatedProfiles()[0].Image, "invalid update must not change runtime config")

	profileRes, err := svc.Dispatch(context.Background(), adminTC, "admin.isolated.profile.update", json.RawMessage(`{
		"id":"isolated-claude","image":"local/claude:2","command":["claude-agent-acp"],
		"ssh":"claude-local","socks":"127.0.0.1:9051","hosts":["api.anthropic.com"],"credential":"CLAUDE_API_KEY"
	}`))
	require.NoError(t, err)
	require.Equal(t, true, profileRes["ok"])
	updatedProfile := acpAdapter.IsolatedProfiles()[0]
	require.Equal(t, "local/claude:2", updatedProfile.Image)
	require.Equal(t, "127.0.0.1:9051", updatedProfile.SOCKS)
	require.Equal(t, "CLAUDE_API_KEY", updatedProfile.Credential)
	storedProfiles, err := os.ReadFile(profilePath)
	require.NoError(t, err)
	require.Contains(t, string(storedProfiles), "local/claude:2")
	profileInfo, err := os.Stat(profilePath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), profileInfo.Mode().Perm())

	// Switching off leaves no active grants. Preserve only the server's last valid
	// choices, including across another save and a full reload of the file.
	for range 2 {
		_, err = svc.Dispatch(t.Context(), adminTC, "admin.isolated.profile.update", json.RawMessage(`{
			"id":"isolated-claude","image":"local/claude:2","command":["claude-agent-acp"],
			"paused":{"ssh":"other","socks":"8.8.8.8:1080","credential":"untrusted"}
		}`))
		require.NoError(t, err)
	}
	require.NoError(t, acpAdapter.RegisterIsolated(profilePath))
	offline := acpAdapter.IsolatedProfiles()[0]
	require.Empty(t, offline.SSH)
	require.Empty(t, offline.Credential)
	require.Empty(t, offline.SOCKS)
	require.Empty(t, offline.Hosts)
	require.Equal(t, isolated.PausedOptions{SSH: updatedProfile.SSH, Credential: updatedProfile.Credential,
		SOCKS: updatedProfile.SOCKS, Hosts: updatedProfile.Hosts}, offline.Paused)
	offline.Paused.Hosts[0] = "wrong.example"
	require.Equal(t, updatedProfile.Hosts, acpAdapter.IsolatedProfiles()[0].Paused.Hosts)
	restore, err := json.Marshal(updatedProfile)
	require.NoError(t, err)
	_, err = svc.Dispatch(t.Context(), adminTC, "admin.isolated.profile.update", restore)
	require.NoError(t, err)
	require.Equal(t, updatedProfile, acpAdapter.IsolatedProfiles()[0])

	// 1. Upsert rejects invalid agent ID on creation.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.upsert", json.RawMessage(`{"id":"bad id/..","command":"/bin/true"}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	// 2. Create agent with full args, envSet, specialty, systemPrompt.
	res, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.upsert", json.RawMessage(`{
		"id":"codex-main",
		"name":"Codex Main",
		"backend":"codex",
		"command":"/bin/true",
		"args":["-y","@agentclientprotocol/codex-acp@latest"],
		"envSet":{"OPENAI_API_KEY":"sk-keep-me","CUSTOM_FLAG":"1"},
		"specialty":"核心研发",
		"defaultModel":"gpt-5",
		"defaultEffort":"high",
		"systemPrompt":"Be concise."
	}`))
	require.NoError(t, err)
	view, ok := res["agent"].(store.AdminAgentView)
	require.True(t, ok)
	require.True(t, view.CommandFound)
	require.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp@latest"}, view.Args)
	require.Equal(t, []string{"CUSTOM_FLAG", "OPENAI_API_KEY"}, view.EnvKeys)

	// 3. Incremental envSet + envUnset preserves untouched write-only secrets and args.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.upsert", json.RawMessage(`{
		"id":"codex-main",
		"name":"Codex Main v2",
		"backend":"codex",
		"command":"/bin/true",
		"envSet":{"EXTRA_KEY":"hello"},
		"envUnset":["CUSTOM_FLAG"]
	}`))
	require.NoError(t, err)
	saved, err := ctrl.GetAgent("codex-main")
	require.NoError(t, err)
	require.Equal(t, "sk-keep-me", saved.Env["OPENAI_API_KEY"])
	require.Equal(t, "hello", saved.Env["EXTRA_KEY"])
	_, stillHasFlag := saved.Env["CUSTOM_FLAG"]
	require.False(t, stillHasFlag)
	require.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp@latest"}, saved.Args)

	// 4. Clone in isolated mode creates dedicated agent-homes directory and strips source secrets.
	cloneRes, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.clone", json.RawMessage(`{
		"sourceId":"codex-main",
		"newId":"codex-alt",
		"name":"Codex Alt Account",
		"mode":"isolated"
	}`))
	require.NoError(t, err)
	clonedView := cloneRes["agent"].(store.AdminAgentView)
	require.True(t, clonedView.AdminOnly)
	require.True(t, clonedView.HasIsolatedHome)

	clonedRec, err := ctrl.GetAgent("codex-alt")
	require.NoError(t, err)
	require.Empty(t, clonedRec.Env["OPENAI_API_KEY"], "isolated clone must not copy source API key")
	expectedHome := filepath.Join(dir, "agent-homes", "codex-alt")
	require.Equal(t, expectedHome, clonedRec.Env["CODEX_HOME"])
	st, statErr := os.Stat(expectedHome)
	require.NoError(t, statErr)
	require.True(t, st.IsDir())

	// 5. Clone in persona mode copies env and customizes specialty/systemPrompt.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.clone", json.RawMessage(`{
		"sourceId":"codex-main",
		"newId":"codex-reviewer",
		"name":"Code Reviewer",
		"mode":"persona",
		"specialty":"严格代码审阅",
		"systemPrompt":"Review every PR carefully.",
		"adminOnly":false
	}`))
	require.NoError(t, err)
	reviewerRec, err := ctrl.GetAgent("codex-reviewer")
	require.NoError(t, err)
	require.Equal(t, "sk-keep-me", reviewerRec.Env["OPENAI_API_KEY"])
	require.Equal(t, "严格代码审阅", reviewerRec.Specialty)
	require.Equal(t, "Review every PR carefully.", reviewerRec.SystemPrompt)
	require.False(t, reviewerRec.AdminOnly)

	// 6. Non-admin forbidden from clone/restart/test/discover/mcp.
	for _, cmd := range []string{"admin.agent.clone", "admin.agent.restart", "admin.agent.test", "admin.agent.discover", "admin.mcp.upsert", "admin.mcp.delete"} {
		_, err = svc.Dispatch(context.Background(), userTC, cmd, json.RawMessage(`{}`))
		require.ErrorIs(t, err, tenant.ErrForbidden, cmd)
	}

	// 7. MCP CRUD validates reserved names, URLs, and cleans up deleted agent references.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.mcp.upsert", json.RawMessage(`{
		"id":"privacy-exec","transport":"stdio","command":"/bin/true"
	}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	_, err = svc.Dispatch(context.Background(), adminTC, "admin.mcp.upsert", json.RawMessage(`{
		"id":"docs-http","name":"Docs MCP","transport":"http","url":"https://docs.example.com/mcp",
		"headerSet":{"Authorization":"Bearer tok123"},
		"applyToAll":false,"agentIds":["codex-reviewer","codex-main"]
	}`))
	require.NoError(t, err)
	mcpRec, err := ctrl.GetMCPServer("docs-http")
	require.NoError(t, err)
	require.Equal(t, "Bearer tok123", mcpRec.Headers["Authorization"])
	require.Equal(t, []string{"codex-reviewer", "codex-main"}, mcpRec.AgentIDs)

	// Deleting codex-reviewer removes it from MCP agentIds automatically.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.delete", json.RawMessage(`{"id":"codex-reviewer"}`))
	require.NoError(t, err)
	mcpRecAfter, err := ctrl.GetMCPServer("docs-http")
	require.NoError(t, err)
	require.Equal(t, []string{"codex-main"}, mcpRecAfter.AgentIDs)

	// 8. Test command works for missing binary draft & discover returns catalog.
	testRes, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.test", json.RawMessage(`{
		"command":"/definitely/not/existing/acp-bin","backend":"custom-acp"
	}`))
	require.NoError(t, err)
	tr := testRes["result"].(*acp.AgentTestResult)
	require.False(t, tr.OK)
	require.False(t, tr.CommandFound)

	discRes, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.discover", json.RawMessage(`{}`))
	require.NoError(t, err)
	require.NotEmpty(t, discRes["templates"])

	// 9. Restart command succeeds on existing agent.
	restartRes, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.restart", json.RawMessage(`{"id":"codex-main","force":true}`))
	require.NoError(t, err)
	require.Equal(t, true, restartRes["ok"])
}

func TestCreateACPWithSavedRelayAndSandbox(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	gate := policy.NewGate(nil)
	ad := acp.NewAdapter(gate, nil)
	ad.SetControlStore(ctrl)
	defer ad.CloseAll()
	cfg := config.Default()
	cfg.DataDir = dir
	svc := workbench.NewService(cfg, ctrl, nil, nil, nil, gate, nil, nil)
	svc.SetSystemController(ad, nil, nil)
	auth := acp.NewAgentAuth(ad, "", dir, nil)
	auth.SetControlStore(ctrl)
	defer auth.Close()
	svc.SetAgentAuthInspector(auth)
	file := filepath.Join(dir, "isolated-agents.json")
	require.NoError(t, os.WriteFile(file, []byte(`[{"id":"isolated-claude","name":"Claude","image":"local/claude:2","command":["claude-agent-acp"],"hosts":["api.anthropic.com","relay.example.org"],"socks":"127.0.0.1:9050","credential":"ANTHROPIC_API_KEY"}]`), 0600))
	require.NoError(t, ad.RegisterIsolated(file))
	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	call := func(cmd, raw string) map[string]any {
		res, err := svc.Dispatch(t.Context(), admin, cmd, json.RawMessage(raw))
		require.NoError(t, err)
		data, err := json.Marshal(res)
		require.NoError(t, err)
		require.NotContains(t, string(data), "persisted-test-key")
		return res
	}
	deny := func(cmd, raw string) {
		_, err := svc.Dispatch(t.Context(), admin, cmd, json.RawMessage(raw))
		require.Error(t, err, raw)
	}
	const create = "admin.agent.create"
	const relay = "admin.relay.upsert"
	call(relay, `{"id":"other","provider":"codex","baseUrl":"https://relay.example.org","apiKey":"persisted-test-key"}`)
	res := call(relay, `{"id":"anth","name":"My relay","provider":"claude","baseUrl":"https://Relay.example.org/v1/","apiKey":"persisted-test-key"}`)
	require.Equal(t, "https://relay.example.org", res["relay"].(store.RelayView).BaseURL)
	deny(relay, `{"id":"anth","provider":"claude","baseUrl":"https://elsewhere.example.org"}`)
	deny(relay, `{"id":"anth","provider":"codex","baseUrl":"https://relay.example.org","apiKey":"replacement"}`)
	const payload = `{"id":"isolated-claude-2","name":"Review","backend":"claude","sandboxId":"isolated-claude","relayId":"anth","adminOnly":true}`
	_, err = svc.Dispatch(t.Context(), &tenant.Context{Role: tenant.RoleUser}, create, json.RawMessage(payload))
	require.ErrorIs(t, err, tenant.ErrForbidden)
	created := call(create, payload)["agent"].(store.AdminAgentView)
	require.True(t, created.AdminOnly)
	require.Equal(t, "isolated", created.Backend)
	require.Equal(t, "isolated-claude", created.SandboxID)
	require.Equal(t, "My relay", created.AuthDetail)
	require.False(t, created.CanManageAuth)
	require.Empty(t, created.EnvKeys)
	deny(create, payload)
	deny(create, `{"id":"isolated-claude","backend":"claude","command":"no"}`)
	deny(create, `{"id":"isolated-3","backend":"claude","sandboxId":"missing","adminOnly":true}`)
	deny(create, `{"id":"isolated-3","backend":"codex","sandboxId":"isolated-claude","adminOnly":true}`)
	deny(create, `{"id":"isolated-3","backend":"claude","sandboxId":"isolated-claude","adminOnly":true,"command":"sh"}`)
	deny(create, `{"id":"isolated-3","backend":"claude","sandboxId":"isolated-claude","adminOnly":true,"envSet":{"KEY":"foo"}}`)
	deny(create, `{"id":"local","backend":"claude","command":"claude-agent-acp","relayId":"other","adminOnly":true}`)
	deny(create, `{"id":"local","backend":"claude","command":"claude-agent-acp","relayId":"anth"}`)
	deny("admin.agent.upsert", `{"id":"isolated-claude-2","backend":"claude","command":"claude-agent-acp"}`)
	deny("admin.agent.test", `{"id":"isolated-claude-2","command":"sh"}`)
	deny("admin.relay.delete", `{"id":"anth"}`)
	call("admin.agent.upsert", `{"id":"isolated-claude-2","backend":"isolated","command":"isolated:isolated-claude","enabled":false}`)
	saved, err := ctrl.GetAgent(created.ID)
	require.NoError(t, err)
	require.False(t, saved.Enabled)
	require.Equal(t, "anth", saved.RelayID)
	require.Equal(t, "isolated-claude", saved.SandboxID())
	require.NoError(t, ad.RegisterIsolated(file))
	require.Len(t, ad.IsolatedProfiles(), 1)
	call(create, `{"id":"local","backend":"claude","command":"claude-agent-acp","relayId":"anth","adminOnly":true}`)
	call(create, `{"id":"codex-new","backend":"codex","command":"codex-acp","relayId":"other","adminOnly":true}`)
	codex, err := ctrl.GetAgent("codex-new")
	require.NoError(t, err)
	require.Empty(t, codex.RelayID)
	require.Equal(t, filepath.Join(dir, "agent-homes", "codex-new"), codex.Env["CODEX_HOME"])
	key, err := os.ReadFile(filepath.Join(codex.Env["CODEX_HOME"], "auth.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"CODEX_API_KEY":"persisted-test-key"}`, string(key))
	status := auth.Status(t.Context(), admin, codex)
	require.Len(t, status.RelayProfiles, 1)
	require.Equal(t, "other", status.RelayProfiles[0].ID)
	_, err = auth.ApplyRelay(t.Context(), admin, codex, acp.RelayApplyRequest{ProfileID: "anth"})
	require.ErrorIs(t, err, acp.ErrRelayInvalid)
	_, err = auth.ApplyRelay(t.Context(), admin, codex, acp.RelayApplyRequest{ProfileID: "other", BaseURL: "https://different.example.org"})
	require.ErrorIs(t, err, acp.ErrRelayInvalid)
}
