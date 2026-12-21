package store_test

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/store"
)

func TestControlStore_UserAgentDefaultsPartialUpdateClearAndIsolation(t *testing.T) {
	ctrl, err := store.NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer ctrl.Close()

	ag := &store.AgentRecord{
		ID:            "antigravity",
		Name:          "Antigravity",
		Backend:       "antigravity",
		Command:       "/bin/true",
		DefaultModel:  "gemini-4-neon",
		DefaultEffort: "high",
		Enabled:       true,
	}
	require.NoError(t, ctrl.UpsertAgent(ag))

	// No user override -> falls back to agent defaults.
	m, e := store.ResolveAgentDefaults(ag, nil)
	require.Equal(t, "gemini-4-neon", m)
	require.Equal(t, "high", e)

	// Setting only defaultModel preserves unset defaultEffort (inherits agent's "high").
	model1 := "claude-opus-4.6"
	pref, err := ctrl.SetUserAgentDefault(1, "antigravity", &model1, nil)
	require.NoError(t, err)
	require.NotNil(t, pref.DefaultModel)
	require.Nil(t, pref.DefaultEffort)
	m, e = store.ResolveAgentDefaults(ag, pref)
	require.Equal(t, "claude-opus-4.6", m)
	require.Equal(t, "high", e)

	// Setting only defaultEffort preserves previously saved defaultModel.
	effort1 := "xhigh"
	pref, err = ctrl.SetUserAgentDefault(1, "antigravity", nil, &effort1)
	require.NoError(t, err)
	m, e = store.ResolveAgentDefaults(ag, pref)
	require.Equal(t, "claude-opus-4.6", m)
	require.Equal(t, "xhigh", e)

	// Explicitly clearing defaultModel with "" overrides agent's defaultModel to "".
	empty := ""
	pref, err = ctrl.SetUserAgentDefault(1, "antigravity", &empty, nil)
	require.NoError(t, err)
	m, e = store.ResolveAgentDefaults(ag, pref)
	require.Equal(t, "", m)
	require.Equal(t, "xhigh", e)

	// Tenant isolation: user 2 still has no overrides.
	user2Map, err := ctrl.ListUserAgentDefaults(2)
	require.NoError(t, err)
	require.Empty(t, user2Map)

	// Deleting an agent cleans up its user_agent_defaults rows.
	require.NoError(t, ctrl.DeleteAgent("antigravity"))
	user1Map, err := ctrl.ListUserAgentDefaults(1)
	require.NoError(t, err)
	require.Empty(t, user1Map)
}

func TestControlStore_DeleteAgentRollsBackDefaultsOnFailure(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))
	model := "gpt-5"
	_, err = ctrl.SetUserAgentDefault(1, "codex", &model, nil)
	require.NoError(t, err)

	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer rawDB.Close()

	_, err = rawDB.Exec(`CREATE TRIGGER block_agent_delete BEFORE DELETE ON agents
		BEGIN SELECT RAISE(ABORT, 'agent delete blocked'); END`)
	require.NoError(t, err)

	err = ctrl.DeleteAgent("codex")
	require.ErrorContains(t, err, "agent delete blocked")

	// Both the agent and user_agent_defaults must survive rollback.
	ag, err := ctrl.GetAgent("codex")
	require.NoError(t, err)
	require.Equal(t, "codex", ag.ID)

	defs, err := ctrl.ListUserAgentDefaults(1)
	require.NoError(t, err)
	require.Contains(t, defs, "codex")

	_, err = rawDB.Exec(`DROP TRIGGER block_agent_delete`)
	require.NoError(t, err)

	require.NoError(t, ctrl.DeleteAgent("codex"))
	_, err = ctrl.GetAgent("codex")
	require.ErrorIs(t, err, store.ErrNotFound)
	defs, err = ctrl.ListUserAgentDefaults(1)
	require.NoError(t, err)
	require.Empty(t, defs)
}

func TestControlStore_PatchUserPartialAtomicAndRollback(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	u := &store.UserRecord{
		Username:     "alice",
		PasswordHash: "hash-v1",
		DisplayName:  "Alice",
		Role:         "user",
	}
	require.NoError(t, ctrl.CreateUser(u))
	require.NoError(t, ctrl.SaveToken("tok-1", u.ID, time.Now().UTC().Add(time.Hour)))

	// Concurrent independent profile and quota updates must not clobber each other.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		limit := 42.0
		_, err := ctrl.PatchUser(u.ID, store.UserPatch{QuotaLimitDay: &limit})
		require.NoError(t, err)
	}()
	go func() {
		defer wg.Done()
		dn := "Alice Updated"
		_, err := ctrl.PatchUser(u.ID, store.UserPatch{DisplayName: &dn})
		require.NoError(t, err)
	}()
	wg.Wait()

	got, err := ctrl.GetUserByID(u.ID)
	require.NoError(t, err)
	require.Equal(t, "Alice Updated", got.DisplayName)
	require.Equal(t, 42.0, got.QuotaLimitDay)

	// Failure during token revocation must roll back profile and password updates atomically.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer rawDB.Close()

	_, err = rawDB.Exec(`CREATE TRIGGER block_token_delete BEFORE DELETE ON auth_tokens
		BEGIN SELECT RAISE(ABORT, 'token revoke blocked'); END`)
	require.NoError(t, err)

	newDN := "Should Rollback"
	newHash := "hash-v2"
	_, err = ctrl.PatchUser(u.ID, store.UserPatch{
		DisplayName:  &newDN,
		PasswordHash: &newHash,
		RevokeTokens: true,
	})
	require.ErrorContains(t, err, "token revoke blocked")

	afterFail, err := ctrl.GetUserByID(u.ID)
	require.NoError(t, err)
	require.Equal(t, "Alice Updated", afterFail.DisplayName)
	require.Equal(t, "hash-v1", afterFail.PasswordHash)
	tokUser, err := ctrl.ResolveToken("tok-1")
	require.NoError(t, err)
	require.Equal(t, u.ID, tokUser.ID)

	_, err = rawDB.Exec(`DROP TRIGGER block_token_delete`)
	require.NoError(t, err)

	updated, err := ctrl.PatchUser(u.ID, store.UserPatch{
		DisplayName:  &newDN,
		PasswordHash: &newHash,
		RevokeTokens: true,
	})
	require.NoError(t, err)
	require.Equal(t, "Should Rollback", updated.DisplayName)
	require.Equal(t, "hash-v2", updated.PasswordHash)
	_, err = ctrl.ResolveToken("tok-1")
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestControlStore_RemoveAgentFromMCPServersAtomicRollback(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID:         "mcp-1",
		Name:       "MCP 1",
		Transport:  "stdio",
		Command:    "/bin/true",
		Enabled:    true,
		ApplyToAll: false,
		AgentIDs:   []string{"agent-a", "agent-b"},
	}))
	require.NoError(t, ctrl.UpsertMCPServer(&store.MCPServerRecord{
		ID:         "mcp-2",
		Name:       "MCP 2",
		Transport:  "stdio",
		Command:    "/bin/true",
		Enabled:    true,
		ApplyToAll: false,
		AgentIDs:   []string{"AGENT-A", "agent-c"},
	}))

	// Fail on updating the second row to verify atomic rollback of the first row.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer rawDB.Close()

	_, err = rawDB.Exec(`CREATE TRIGGER block_mcp2_update BEFORE UPDATE ON mcp_servers
		WHEN OLD.id = 'mcp-2'
		BEGIN SELECT RAISE(ABORT, 'mcp2 update blocked'); END`)
	require.NoError(t, err)

	err = ctrl.RemoveAgentFromMCPServers("agent-a")
	require.ErrorContains(t, err, "mcp2 update blocked")

	m1, err := ctrl.GetMCPServer("mcp-1")
	require.NoError(t, err)
	require.Equal(t, []string{"agent-a", "agent-b"}, m1.AgentIDs, "first row update must roll back when second row fails")

	_, err = rawDB.Exec(`DROP TRIGGER block_mcp2_update`)
	require.NoError(t, err)

	require.NoError(t, ctrl.RemoveAgentFromMCPServers("agent-a"))
	m1, err = ctrl.GetMCPServer("mcp-1")
	require.NoError(t, err)
	require.Equal(t, []string{"agent-b"}, m1.AgentIDs)
	m2, err := ctrl.GetMCPServer("mcp-2")
	require.NoError(t, err)
	require.Equal(t, []string{"agent-c"}, m2.AgentIDs)
}
