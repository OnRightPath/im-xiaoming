package acp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestProviderCatalogAndLookup(t *testing.T) {
	catalog := ProviderCatalog()
	require.GreaterOrEqual(t, len(catalog), 10)

	foundIDs := map[string]bool{}
	for _, tpl := range catalog {
		foundIDs[tpl.ID] = true
		require.NotEmpty(t, tpl.Name)
	}
	for _, expected := range []string{"antigravity", "codex", "kimi", "claude", "minimax", "opencode", "pi", "gemini", "copilot", "custom-acp"} {
		require.True(t, foundIDs[expected], "missing provider template %q", expected)
	}

	require.Equal(t, "minimax", LookupProvider(&store.AgentRecord{Backend: "custom-acp", Command: "/usr/local/bin/mcode"}).ID)
	require.Equal(t, "codex", LookupProvider(&store.AgentRecord{Backend: "codex", Command: "/bin/npx"}).ID)
	require.Equal(t, "pi", LookupProvider(&store.AgentRecord{Backend: "custom", Command: "/usr/bin/npx", Args: []string{"-y", "pi-acp@latest"}}).ID)
}

func TestAdapter_TestAgentDiagnosticsAndAuthRequired(t *testing.T) {
	tmp := t.TempDir()
	ad := NewAdapter(nil, nil)
	defer ad.CloseAll()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: tmp}

	// 1. Missing binary fails immediately with clear diagnostics.
	missing := ad.TestAgent(context.Background(), tc, &store.AgentRecord{
		ID:      "missing-cli",
		Backend: "custom-acp",
		Command: filepath.Join(tmp, "does-not-exist"),
	}, tmp)
	require.False(t, missing.OK)
	require.False(t, missing.CommandFound)
	require.False(t, missing.Reachable)
	require.NotEmpty(t, missing.Error)

	// 2. Fixture ACP agent requiring auth returns reachable=true, authRequired=true, authMethods populated.
	fixtureBin := authFixture(t, "acp")
	unauth := ad.TestAgent(context.Background(), tc, &store.AgentRecord{
		ID:      "fixture-unauth",
		Backend: "custom-acp",
		Command: fixtureBin,
	}, tmp)
	require.False(t, unauth.OK)
	require.True(t, unauth.CommandFound)
	require.True(t, unauth.Reachable)
	require.True(t, unauth.AuthRequired)
	require.Len(t, unauth.AuthMethods, 1)
	require.Equal(t, "fixture-key", unauth.AuthMethods[0].ID)

	// 3. Fixture ACP agent with valid credential env succeeds.
	okRes := ad.TestAgent(context.Background(), tc, &store.AgentRecord{
		ID:      "fixture-ok",
		Backend: "custom-acp",
		Command: fixtureBin,
		Env:     map[string]string{"FIXTURE_API_KEY": "fixture"},
	}, tmp)
	require.True(t, okRes.OK)
	require.True(t, okRes.Reachable)
	require.False(t, okRes.AuthRequired)
	require.Empty(t, okRes.Error)
}

func TestAdapter_EvictAgentAndConfigHashAndMCPFiltering(t *testing.T) {
	tmp := t.TempDir()
	ctrl, err := store.NewControlStore(tmp)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID: "stdio-all", Name: "Stdio All", Transport: "stdio", Command: "/bin/echo", Args: []string{"ok"},
		Env: map[string]string{"FOO": "bar"}, Enabled: true, ApplyToAll: true,
	}))
	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID: "http-only-a1", Name: "HTTP A1", Transport: "http", URL: "https://mcp.example.com/rpc",
		Headers: map[string]string{"Authorization": "Bearer secret"}, Enabled: true, ApplyToAll: false, AgentIDs: []string{"a1"},
	}))
	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID: "sse-all", Name: "SSE All", Transport: "sse", URL: "https://mcp.example.com/sse",
		Enabled: true, ApplyToAll: true,
	}))
	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID: "disabled-one", Name: "Disabled", Transport: "stdio", Command: "/bin/false",
		Enabled: false, ApplyToAll: true,
	}))

	ad := NewAdapter(nil, nil)
	ad.SetControlStore(ctrl)
	defer ad.CloseAll()

	// Verify MCP capability gating & per-agent targeting.
	cNoRemote := &connClient{adapter: ad, agent: &store.AgentRecord{ID: "a1"}, mcpCapHTTP: false, mcpCapSSE: false}
	mcps := cNoRemote.sessionMCPServers()
	require.Len(t, mcps, 1)
	require.NotNil(t, mcps[0].Stdio)
	require.Equal(t, "stdio-all", mcps[0].Stdio.Name)

	cWithRemote := &connClient{adapter: ad, agent: &store.AgentRecord{ID: "a1"}, mcpCapHTTP: true, mcpCapSSE: true}
	mcps = cWithRemote.sessionMCPServers()
	require.Len(t, mcps, 3)

	cOtherAgent := &connClient{adapter: ad, agent: &store.AgentRecord{ID: "a2"}, mcpCapHTTP: true, mcpCapSSE: true}
	mcps = cOtherAgent.sessionMCPServers()
	require.Len(t, mcps, 2, "a2 should receive stdio-all and sse-all, not http-only-a1")

	// Verify config hash changes when agent args/env or MCP servers change.
	ag := &store.AgentRecord{ID: "a1", Backend: "custom-acp", Command: "/bin/true", Args: []string{"v1"}}
	h1 := ad.computeConnConfigHash(ag)
	ag2 := &store.AgentRecord{ID: "a1", Backend: "custom-acp", Command: "/bin/true", Args: []string{"v2"}}
	h2 := ad.computeConnConfigHash(ag2)
	require.NotEqual(t, h1, h2)

	require.NoError(t, ctrl.DeleteMCPServer("sse-all"))
	h3 := ad.computeConnConfigHash(ag)
	require.NotEqual(t, h1, h3, "MCP mutation must change config hash")

	// Verify EvictAgent clears metaCache and respects includeInFlight.
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}
	idleConn := &connClient{adapter: ad, tc: tc, threadID: "t-idle"}
	busyConn := &connClient{adapter: ad, tc: tc, threadID: "t-busy"}
	busyConn.inFlight.Store(1)
	ad.mu.Lock()
	ad.conns[poolKey{userID: 1, threadID: "t-idle", agentID: "a1"}] = idleConn
	ad.conns[poolKey{userID: 1, threadID: "t-busy", agentID: "a1"}] = busyConn
	ad.metaCache[catalogueKey{userID: tc.UserID, agentID: "a1"}] = cachedAgentMeta{observed: time.Now(), meta: &actor.AgentMeta{AgentID: "a1"}}
	ad.mu.Unlock()

	stats := ad.AgentPoolStats()
	require.Equal(t, 2, stats["a1"].ActiveConns)
	require.Equal(t, 1, stats["a1"].InFlightConns)

	require.Equal(t, 1, ad.EvictAgent("a1", false))
	require.False(t, ad.HasLiveMeta(tc, "a1"))
	stats = ad.AgentPoolStats()
	require.Equal(t, 1, stats["a1"].ActiveConns)

	require.Equal(t, 1, ad.EvictAgent("a1", true))
	stats = ad.AgentPoolStats()
	require.Equal(t, 0, stats["a1"].ActiveConns)
}

func TestAgentAuth_ClonedIsolatedCodexHomeAllowedAndCrossPathRejected(t *testing.T) {
	dataDir := t.TempDir()
	ad := NewAdapter(nil, nil)
	s := NewAgentAuth(ad, "", dataDir, nil)
	t.Cleanup(s.Close)

	clonedHome := filepath.Join(s.AgentHomesDir(), "codex-clone-1")
	otherHome := filepath.Join(s.AgentHomesDir(), "codex-clone-2")
	require.NoError(t, os.MkdirAll(clonedHome, 0o700))
	require.NoError(t, os.MkdirAll(otherHome, 0o700))

	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}
	ag := &store.AgentRecord{
		ID: "codex-clone-1", Backend: "codex", AdminOnly: true, Enabled: false,
		Command: "/bin/true",
		Env:     map[string]string{"CODEX_HOME": clonedHome, "CODEX_PATH": authFixture(t, "codex")},
	}
	dir, err := s.validateCodexHome(tc, ag)
	require.NoError(t, err)
	require.Equal(t, clonedHome, dir)
	require.True(t, s.HasIsolatedHome(ag))

	// Admin still inspects local auth state even when agent is disabled (pre-launch setup).
	st, _, canManage := s.QuickState(tc, ag)
	require.Equal(t, "signedOut", st)
	require.True(t, canManage)

	// Pointing codex-clone-1 to another agent's home must still be rejected.
	ag.Env["CODEX_HOME"] = otherHome
	_, err = s.validateCodexHome(tc, ag)
	require.ErrorIs(t, err, ErrAuthUnsupported)
}

func TestMiniMaxCustomLoginAndLegacyModel(t *testing.T) {
	ag := &store.AgentRecord{Backend: "custom-acp", Command: "/usr/bin/mcode"}
	methods := loginMethods(ag, nil)
	require.Len(t, methods, 1)
	require.Equal(t, []string{"login", "--no-browser"}, methods[0].args)
	require.Equal(t, "terminal", methods[0].Kind)
	const legacy = "m:minimax:MiniMax-M4:v:thinking"
	const current = "minimax/MiniMax-M4"
	meta := &actor.AgentMeta{ConfigOptions: []actor.ConfigOption{{ID: "model", CurrentValue: current}}}
	require.Equal(t, current, resolveMiniMaxModel(ag, meta, legacy))
	meta.ConfigOptions[0].Options = []actor.OptionChoice{{Value: legacy}}
	require.Equal(t, legacy, resolveMiniMaxModel(ag, meta, legacy))
	require.Equal(t, legacy, resolveMiniMaxModel(ag, nil, legacy))
}

func TestTruncateUTF8PreservesRuneBoundaries(t *testing.T) {
	s := strings.Repeat("中", 200) // 600 bytes, 3 bytes per rune
	tail := truncateUTF8Tail(s, 10)
	require.True(t, utf8.ValidString(tail))
	require.LessOrEqual(t, len(tail), 10)
	require.Equal(t, "中中中", tail)

	prefix := truncateUTF8Prefix(s, 10)
	require.True(t, utf8.ValidString(prefix))
	require.LessOrEqual(t, len(prefix), 10)
	require.Equal(t, "中中中", prefix)
}
