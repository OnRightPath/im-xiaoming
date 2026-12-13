package workbench_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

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

func TestAdminAgentReorder_PersistsOrderAndEnforcesAdminOnly(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "antigravity", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex-relay", Name: "Codex Relay", Backend: "codex", Command: "/bin/true", Enabled: true, AdminOnly: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	adminTC := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	userTC := &tenant.Context{UserID: 2, Username: "member", Role: tenant.RoleUser, WorkspaceRoot: dir}

	// Non-admin cannot reorder agents.
	_, err = svc.Dispatch(context.Background(), userTC, "admin.agent.reorder", json.RawMessage(`{"ids":["codex-relay","codex","antigravity"]}`))
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// Empty ids rejected.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.reorder", json.RawMessage(`{"ids":[]}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	// Admin reorders agents (including unknown/duplicate IDs gracefully ignored and missing agents appended).
	res, err := svc.Dispatch(context.Background(), adminTC, "admin.agent.reorder", json.RawMessage(`{"ids":["codex-relay","unknown-id","codex-relay","antigravity"]}`))
	require.NoError(t, err)
	agents, ok := res["agents"].([]store.AdminAgentView)
	require.True(t, ok)
	require.Len(t, agents, 3)
	require.Equal(t, []string{"codex-relay", "antigravity", "codex"}, []string{agents[0].ID, agents[1].ID, agents[2].ID})
	require.Equal(t, []int{1, 2, 3}, []int{agents[0].SortOrder, agents[1].SortOrder, agents[2].SortOrder})

	// Updating an existing agent preserves its sort order.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.upsert", json.RawMessage(`{"id":"codex-relay","name":"Codex Relay","backend":"codex","command":"/bin/true","enabled":true,"adminOnly":true}`))
	require.NoError(t, err)

	// Adding a brand-new agent appends it at the end instead of jumping to the top.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.agent.upsert", json.RawMessage(`{"id":"kimi","name":"Kimi","backend":"kimi","command":"/bin/true","enabled":true}`))
	require.NoError(t, err)

	listed, err := ctrl.ListAgents()
	require.NoError(t, err)
	gotIDs := make([]string, 0, len(listed))
	for _, ag := range listed {
		gotIDs = append(gotIDs, ag.ID)
	}
	require.Equal(t, []string{"codex-relay", "antigravity", "codex", "kimi"}, gotIDs)
}

func TestAdminUserUpdate_AtomicPatchAndPreservesPrivacy(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	member := &store.UserRecord{
		Username:       "bob",
		PasswordHash:   "initial-hash",
		DisplayName:    "Bob",
		Role:           tenant.RoleUser,
		WorkspaceRoot:  filepath.Join(dir, "workspaces", "bob"),
		SkillsRoot:     filepath.Join(dir, "skills", "bob"),
		PrivacyEnabled: true,
	}
	require.NoError(t, ctrl.CreateUser(member))
	require.NoError(t, ctrl.SaveToken("bob-tok", member.ID, time.Now().UTC().Add(time.Hour)))
	require.NoError(t, ctrl.SetUserPrivacyEnabled(member.ID, false))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	adminTC := &tenant.Context{UserID: 999, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	// Updating display name must preserve member's privacy_enabled=false.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.user.update", json.RawMessage(
		fmt.Sprintf(`{"id":%d,"displayName":"Bob Renamed"}`, member.ID),
	))
	require.NoError(t, err)
	got, err := ctrl.GetUserByID(member.ID)
	require.NoError(t, err)
	require.Equal(t, "Bob Renamed", got.DisplayName)
	require.False(t, got.PrivacyEnabled)

	// Rejecting token revocation must fail the command and roll back profile + password changes.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer rawDB.Close()
	_, err = rawDB.Exec(`CREATE TRIGGER block_tok_del BEFORE DELETE ON auth_tokens
		BEGIN SELECT RAISE(ABORT, 'cannot revoke token'); END`)
	require.NoError(t, err)

	_, err = svc.Dispatch(context.Background(), adminTC, "admin.user.update", json.RawMessage(
		fmt.Sprintf(`{"id":%d,"displayName":"Partial","password":"newpassword123"}`, member.ID),
	))
	require.ErrorContains(t, err, "cannot revoke token")

	afterFail, err := ctrl.GetUserByID(member.ID)
	require.NoError(t, err)
	require.Equal(t, "Bob Renamed", afterFail.DisplayName)
	require.Equal(t, "initial-hash", afterFail.PasswordHash)
}
