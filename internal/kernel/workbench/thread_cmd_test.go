package workbench_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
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

type spyTransport struct {
	cancels atomic.Int32
	resets  atomic.Int32
}

func (s *spyTransport) RunTurn(_ context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	return &actor.RunResult{ACPSessionID: "sid-" + req.Agent.ID, StopReason: "end_turn"}, nil
}
func (s *spyTransport) CancelThread(int64, string, string) { s.cancels.Add(1) }
func (s *spyTransport) ResetThread(int64, string)          { s.resets.Add(1) }
func (s *spyTransport) CloseAll()                          {}

func TestThreadUpdate_SwitchAgentHotSwapsAndWorkspaceResets(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "antigravity", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	tr := &spyTransport{}
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th1", "", "admin", projection.ThreadView{
		ID: "th1", WorkspaceID: "ws1", Title: "Demo", Kind: "direct", AgentID: "codex", ACPSessionID: "sid-codex",
	})
	require.NoError(t, err)

	// Updating model or title does NOT reset the active ACP connection/session.
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th1","model":"gpt-5"}`))
	require.NoError(t, err)
	require.Equal(t, int32(0), tr.resets.Load())

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th1")
	require.True(t, ok)
	require.Equal(t, "sid-codex", th.ACPSessionID)

	// Hot-swapping agent codex -> antigravity must NOT call ResetThread (preserves pooled connections),
	// preserves codex's session in ACPSessions, and leaves ACPSessionID empty for first-time antigravity.
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th1","agentId":"antigravity"}`))
	require.NoError(t, err)
	require.Equal(t, int32(0), tr.resets.Load())

	th, ok = st.GetThread("th1")
	require.True(t, ok)
	require.Equal(t, "antigravity", th.AgentID)
	require.Equal(t, "", th.ACPSessionID)
	require.Equal(t, "sid-codex", th.SessionIDFor("codex"))

	// Record antigravity session and hot-swap back to codex -> restores sid-codex seamlessly.
	_, err = j.Append(tc, journal.EventThreadUpdated, "ws1", "th1", "", "antigravity", map[string]any{
		"acpSessions": map[string]string{"antigravity": "sid-ag-1"},
	})
	require.NoError(t, err)
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th1","agentId":"codex"}`))
	require.NoError(t, err)
	th, ok = st.GetThread("th1")
	require.True(t, ok)
	require.Equal(t, "sid-codex", th.ACPSessionID)
	require.Equal(t, "sid-ag-1", th.SessionIDFor("antigravity"))

	// Register a second workspace and rebind thread workspaceId -> resets transport and clears ALL sessions.
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws2", "", "", "u1", map[string]any{
		"id": "ws2", "name": "项目二", "path": tc.WorkspaceRoot,
	})
	require.NoError(t, err)

	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th1","workspaceId":"ws2"}`))
	require.NoError(t, err)
	require.Equal(t, int32(1), tr.resets.Load())

	th, ok = st.GetThread("th1")
	require.True(t, ok)
	require.Equal(t, "ws2", th.WorkspaceID)
	require.Equal(t, "", th.ACPSessionID)
	require.Equal(t, "", th.SessionIDFor("codex"))
	require.Equal(t, "", th.SessionIDFor("antigravity"))
}

func TestThreadFork_PreservesCompactToolsPlanAndSnapshot(t *testing.T) {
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
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "src-th", "", "admin", projection.ThreadView{
		ID: "src-th", WorkspaceID: "ws1", Title: "Origin", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnUserMessage, "ws1", "src-th", "u1", "admin", map[string]string{"content": "修改配置"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnStarted, "ws1", "src-th", "a1", "codex", map[string]string{"actorName": "Codex"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnToolEvent, "ws1", "src-th", "a1", "codex", map[string]any{
		"toolCallId": "tc-1", "title": "edit_file", "kind": "edit", "status": "completed",
		"rawInput":  map[string]any{"file_path": "/abs/repo/config.go", "content": "HUGE FILE CONTENT SHOULD BE STRIPPED"},
		"rawOutput": "HUGE OUTPUT SHOULD BE STRIPPED",
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnPlanUpdated, "ws1", "src-th", "a1", "codex", []projection.PlanStep{
		{Content: "更新配置", Status: "completed"},
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventSnapshotCreated, "ws1", "src-th", "a1", "codex", projection.SnapshotView{
		ID: "snap-orig", WorkspaceID: "ws1", ThreadID: "src-th", TurnID: "a1",
		BeforeOID: "aaa", AfterOID: "bbb", ChangedFiles: []string{"config.go"}, Label: "Codex 回合快照",
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnTextDelta, "ws1", "src-th", "a1", "codex", map[string]string{"text": "已修改。"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnCompleted, "ws1", "src-th", "a1", "codex", map[string]any{"status": "done"})
	require.NoError(t, err)

	res, err := svc.Dispatch(context.Background(), tc, "thread.fork", json.RawMessage(`{"threadId":"src-th"}`))
	require.NoError(t, err)
	forked := res["thread"].(projection.ThreadView)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline(forked.ID)
	require.Len(t, turns, 2)
	assistant := turns[1]
	require.Len(t, assistant.Tools, 1)
	require.Equal(t, "edit_file", assistant.Tools[0].Title)
	require.NotNil(t, assistant.Tools[0].ActionContext)
	require.Contains(t, assistant.Tools[0].ActionContext.Paths, projection.ToolActionPath{Path: "/abs/repo/config.go", Explicit: true})
	require.Len(t, assistant.Plan, 1)
	require.Equal(t, "更新配置", assistant.Plan[0].Content)
	require.NotNil(t, assistant.Snapshot)
	require.Equal(t, []string{"config.go"}, assistant.Snapshot.ChangedFiles)
	require.Equal(t, forked.ID, assistant.Snapshot.ThreadID)
}

func TestUserAgentDefaultsSet_PersistsPerUserAndFeedsThreadCreate(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "antigravity", Command: "/bin/true",
		DefaultModel: "gemini-4-neon", DefaultEffort: "high", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "admin-only", Name: "Admin Only", Backend: "codex", Command: "/bin/true",
		DefaultModel: "gpt-6", DefaultEffort: "high", Enabled: true, AdminOnly: true,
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
	userA := &tenant.Context{UserID: 1, Username: "alice", Role: tenant.RoleUser, WorkspaceRoot: dir, AllowedAgents: []string{"*"}, AllowedModels: []string{"*"}}
	userB := &tenant.Context{UserID: 2, Username: "bob", Role: tenant.RoleUser, WorkspaceRoot: dir, AllowedAgents: []string{"*"}, AllowedModels: []string{"gemini-*"}}
	_, err = j.Append(userA, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "WS1", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(userB, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "WS1", "path": dir})
	require.NoError(t, err)

	// Non-admin cannot set defaults on admin-only agent.
	_, err = svc.Dispatch(context.Background(), userA, "user.agent_defaults.set", json.RawMessage(`{"agentId":"admin-only","defaultModel":"gpt-6"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)

	// Disallowed model rejected.
	_, err = svc.Dispatch(context.Background(), userB, "user.agent_defaults.set", json.RawMessage(`{"agentId":"antigravity","defaultModel":"claude-opus"}`))
	require.ErrorIs(t, err, policy.ErrModelDenied)

	// User A stars defaultModel and defaultEffort independently.
	res, err := svc.Dispatch(context.Background(), userA, "user.agent_defaults.set", json.RawMessage(`{"agentId":"antigravity","defaultModel":"claude-opus"}`))
	require.NoError(t, err)
	require.Equal(t, "claude-opus", res["defaultModel"])
	require.Equal(t, "high", res["defaultEffort"])

	res, err = svc.Dispatch(context.Background(), userA, "user.agent_defaults.set", json.RawMessage(`{"agentId":"antigravity","defaultEffort":"xhigh"}`))
	require.NoError(t, err)
	require.Equal(t, "claude-opus", res["defaultModel"])
	require.Equal(t, "xhigh", res["defaultEffort"])

	// Creating a thread without explicit model/effort inherits User A's starred defaults.
	createdA, err := svc.Dispatch(context.Background(), userA, "thread.create", json.RawMessage(`{"workspaceId":"ws1","agentId":"antigravity"}`))
	require.NoError(t, err)
	thA := createdA["thread"].(projection.ThreadView)
	require.Equal(t, "claude-opus", thA.Model)
	require.Equal(t, "xhigh", thA.ThinkingEffort)

	// User B is unaffected and inherits the agent's own defaults.
	createdB, err := svc.Dispatch(context.Background(), userB, "thread.create", json.RawMessage(`{"workspaceId":"ws1","agentId":"antigravity"}`))
	require.NoError(t, err)
	thB := createdB["thread"].(projection.ThreadView)
	require.Equal(t, "gemini-4-neon", thB.Model)
	require.Equal(t, "high", thB.ThinkingEffort)

	// User A explicitly clears both defaults -> new threads leave model & effort empty (provider native default).
	res, err = svc.Dispatch(context.Background(), userA, "user.agent_defaults.set", json.RawMessage(`{"agentId":"antigravity","defaultModel":"","defaultEffort":""}`))
	require.NoError(t, err)
	require.Equal(t, "", res["defaultModel"])
	require.Equal(t, "", res["defaultEffort"])

	createdCleared, err := svc.Dispatch(context.Background(), userA, "thread.create", json.RawMessage(`{"workspaceId":"ws1","agentId":"antigravity"}`))
	require.NoError(t, err)
	thCleared := createdCleared["thread"].(projection.ThreadView)
	require.Equal(t, "", thCleared.Model)
	require.Equal(t, "", thCleared.ThinkingEffort)
}

// [K-10]: thread.create must reject unknown or deleted workspaceId values while allowing empty workspaceId.
func TestThreadCreate_RejectsUnknownOrDeletedWorkspace(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	// Unknown workspace rejected.
	_, err = svc.Dispatch(context.Background(), tc, "thread.create", json.RawMessage(`{"workspaceId":"missing-ws","agentId":"codex"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)

	// Register then delete workspace -> rejected.
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws-del", "", "", "sys", map[string]string{"id": "ws-del", "name": "Temp", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventWorkspaceDeleted, "ws-del", "", "", "admin", map[string]string{"id": "ws-del"})
	require.NoError(t, err)
	_, err = svc.Dispatch(context.Background(), tc, "thread.create", json.RawMessage(`{"workspaceId":"ws-del","agentId":"codex"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)

	// Empty workspaceId explicitly allowed.
	res, err := svc.Dispatch(context.Background(), tc, "thread.create", json.RawMessage(`{"agentId":"codex"}`))
	require.NoError(t, err)
	th := res["thread"].(projection.ThreadView)
	require.Equal(t, "", th.WorkspaceID)
}

// [K-12]: Approval decisions must reserve the request, persist turn.permission.resolved
// with authoritative thread/turn metadata before releasing the waiting callback, and
// restore the reservation on persistence failure.

func TestThreadUpdate_EnablingAutoApprovalResolvesWaitingTool(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()
	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-auto", "", "admin", projection.ThreadView{
		ID: "th-auto", WorkspaceID: "ws1", Title: "Auto", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = p.StateFor(tc.UserID)
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnStarted, "ws1", "th-auto", "turn-auto", "codex", map[string]string{"actorName": "Codex"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnPermissionAsked, "ws1", "th-auto", "turn-auto", "codex", map[string]any{
		"requestId": "req-auto", "toolCallId": "tool-auto", "title": "run_command",
		"options": []map[string]any{{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"}},
	})
	require.NoError(t, err)
	// The current turn stream binds a live tool to its turn and marks the
	// allow-once option ready after the permission request is journaled.
	waitCh := gate.RegisterApproval("req-auto", tc.UserID, "th-auto")
	gate.AttachApprovalTurn("req-auto", tc.UserID, "ws1", "th-auto", "turn-auto")
	gate.MarkToolReady(tc.UserID, "th-auto", "req-auto", "allow_once")
	unbound := gate.RegisterApproval("unbound", tc.UserID, "th-auto")
	defer gate.UnregisterApproval("unbound")

	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th-auto","autoApprove":true}`))
	require.NoError(t, err)
	select {
	case decision := <-waitCh:
		require.Equal(t, "allow_once", decision)
	case <-time.After(time.Second):
		t.Fatal("enabling auto-approval left the tool request waiting")
	}
	select {
	case <-unbound:
		t.Fatal("unbound request was approved")
	default:
	}
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th-auto")
	require.Equal(t, "approved", turns[0].Permissions[0].Status)
}

func TestPermissionDecide_ReservesBeforePersistAndRestoresOnFailure(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-real", "", "admin", projection.ThreadView{
		ID: "th-real", WorkspaceID: "ws1", Title: "Perm", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	// Warm projection state before emitting the live streaming turn so cold-boot orphan recovery
	// does not treat it as a crashed process turn.
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnStarted, "ws1", "th-real", "turn-real", "codex", map[string]string{"actorName": "Codex"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnPermissionAsked, "ws1", "th-real", "turn-real", "codex", map[string]any{
		"requestId": "req-1", "toolCallId": "tc-1", "title": "run_command",
	})
	require.NoError(t, err)

	waitCh := gate.RegisterApproval("req-1", tc.UserID, "th-real")

	// Reject turn.permission.resolved via SQLite trigger.
	db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER reject_perm_resolve BEFORE INSERT ON events
		WHEN NEW.kind = 'turn.permission.resolved' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	require.NoError(t, err)

	// Spoofed threadId/turnId + failing append: must return error, keep callback blocked, and remain retryable.
	_, err = svc.Dispatch(context.Background(), tc, "thread.permission.decide", json.RawMessage(`{
		"threadId":"spoofed-thread","turnId":"spoofed-turn","requestId":"req-1","optionId":"allow_once"
	}`))
	require.ErrorContains(t, err, "disk full")
	select {
	case v := <-waitCh:
		t.Fatalf("approval callback must stay blocked when persistence fails, got %q", v)
	default:
	}

	turns, _ := st.ThreadTimeline("th-real")
	require.Len(t, turns, 1)
	require.Equal(t, "pending", turns[0].Permissions[0].Status)

	// Remove fault and retry (still passing spoofed threadId/turnId): must resolve using authoritative metadata!
	_, err = db.Exec(`DROP TRIGGER reject_perm_resolve`)
	require.NoError(t, err)

	res, err := svc.Dispatch(context.Background(), tc, "thread.permission.decide", json.RawMessage(`{
		"threadId":"spoofed-thread","turnId":"spoofed-turn","requestId":"req-1","optionId":"allow_once"
	}`))
	require.NoError(t, err)
	require.Equal(t, true, res["resolved"])
	require.Equal(t, "allow_once", <-waitCh)

	// Live projection and replay must both show approved on the authoritative turn.
	turns, _ = st.ThreadTimeline("th-real")
	require.Equal(t, "approved", turns[0].Permissions[0].Status)
	require.Equal(t, "allow_once", turns[0].Permissions[0].Decision)

	pReplay := projection.NewEngine(j)
	defer pReplay.Close()
	stReplay, err := pReplay.StateFor(tc.UserID)
	require.NoError(t, err)
	replayTurns, _ := stReplay.ThreadTimeline("th-real")
	require.Len(t, replayTurns, 1)
	require.Equal(t, "approved", replayTurns[0].Permissions[0].Status)

	// Subsequent retry must fail with ErrNotFound (exactly one resolution).
	_, err = svc.Dispatch(context.Background(), tc, "thread.permission.decide", json.RawMessage(`{
		"threadId":"th-real","turnId":"turn-real","requestId":"req-1","optionId":"allow_once"
	}`))
	require.ErrorIs(t, err, policy.ErrNotFound)
}

// [K-19] & [K-20]: thread.fork must validate upToTurnId, preserve terminal statuses
// (and cancel incomplete streaming turns), keep historical turn timestamps, and set the
// forked thread's UpdatedAt to creation time so it is not immediately auto-archived.
func TestThreadFork_ValidatesBoundaryPreservesStatusAndRefreshesUpdatedAt(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	oldTS := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	_, err = j.AppendBatchForUser(tc.UserID, []journal.BatchEvent{
		{
			Kind: journal.EventWorkspaceRegistered, WorkspaceID: "ws1", ActorID: "sys",
			Payload: map[string]string{"id": "ws1", "name": "W", "path": dir}, Timestamp: oldTS,
		},
		{
			Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "src-old", ActorID: "admin",
			Payload: projection.ThreadView{
				ID: "src-old", WorkspaceID: "ws1", Title: "30天前会话", Kind: "direct", AgentID: "codex",
				CreatedAt: oldTS, UpdatedAt: oldTS,
			},
			Timestamp: oldTS,
		},
		{Kind: journal.EventTurnUserMessage, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "u1", ActorID: "admin", Payload: map[string]string{"content": "q1"}, Timestamp: oldTS},
		{Kind: journal.EventTurnStarted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-done", ActorID: "codex", Payload: map[string]string{"actorName": "Codex"}, Timestamp: oldTS.Add(time.Minute)},
		{Kind: journal.EventTurnTextDelta, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-done", ActorID: "codex", Payload: map[string]string{"text": "ok"}, Timestamp: oldTS.Add(time.Minute)},
		{Kind: journal.EventTurnCompleted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-done", ActorID: "codex", Payload: map[string]any{"status": "done"}, Timestamp: oldTS.Add(time.Minute)},
		{Kind: journal.EventTurnStarted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-err", ActorID: "codex", Payload: map[string]string{"actorName": "Codex"}, Timestamp: oldTS.Add(2 * time.Minute)},
		{Kind: journal.EventTurnCompleted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-err", ActorID: "codex", Payload: map[string]any{"status": "error", "error": "boom"}, Timestamp: oldTS.Add(2 * time.Minute)},
		{Kind: journal.EventTurnStarted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-cancel", ActorID: "codex", Payload: map[string]string{"actorName": "Codex"}, Timestamp: oldTS.Add(3 * time.Minute)},
		{Kind: journal.EventTurnCompleted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-cancel", ActorID: "codex", Payload: map[string]any{"status": "cancelled"}, Timestamp: oldTS.Add(3 * time.Minute)},
		{Kind: journal.EventTurnStarted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-del", ActorID: "codex", Payload: map[string]string{"actorName": "Codex"}, Timestamp: oldTS.Add(4 * time.Minute)},
		{Kind: journal.EventTurnCompleted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-del", ActorID: "codex", Payload: map[string]any{"status": "done"}, Timestamp: oldTS.Add(4 * time.Minute)},
		{Kind: journal.EventTurnDeleted, WorkspaceID: "ws1", ThreadID: "src-old", ActorID: "admin", Payload: map[string]any{"turnIds": []string{"a-del"}}, Timestamp: oldTS.Add(5 * time.Minute)},
	})
	require.NoError(t, err)

	// Load state first, then append a live streaming turn so cold-load orphan recovery does not close it.
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	_, err = j.AppendBatchForUser(tc.UserID, []journal.BatchEvent{
		{Kind: journal.EventTurnStarted, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-stream", ActorID: "codex", Payload: map[string]string{"actorName": "Codex"}, Timestamp: oldTS.Add(6 * time.Minute)},
		{Kind: journal.EventTurnTextDelta, WorkspaceID: "ws1", ThreadID: "src-old", TurnID: "a-stream", ActorID: "codex", Payload: map[string]string{"text": "partial..."}, Timestamp: oldTS.Add(6 * time.Minute)},
	})
	require.NoError(t, err)

	// Unknown or deleted upToTurnId must fail with ErrNotFound and create no thread.
	_, err = svc.Dispatch(context.Background(), tc, "thread.fork", json.RawMessage(`{"threadId":"src-old","upToTurnId":"does-not-exist"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)
	_, err = svc.Dispatch(context.Background(), tc, "thread.fork", json.RawMessage(`{"threadId":"src-old","upToTurnId":"a-del"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)
	require.Len(t, st.Bootstrap().Threads, 1)

	// Fork entire conversation (including done, error, cancelled, and streaming turns).
	sub, beforeSeq, err := j.Subscribe(tc.UserID, 1)
	require.NoError(t, err)
	defer j.Unsubscribe(sub)
	beforeFork := time.Now().UTC().Add(-time.Second)
	res, err := svc.Dispatch(context.Background(), tc, "thread.fork", json.RawMessage(`{"threadId":"src-old"}`))
	require.NoError(t, err)
	forked := res["thread"].(projection.ThreadView)
	require.Equal(t, 5, res["copiedTurns"])
	require.Equal(t, beforeSeq+1, res["seq"], "history must not replay as new activity")
	require.False(t, sub.Overflowed())
	require.Len(t, sub.Ch, 1)
	created := <-sub.Ch
	require.Equal(t, forked.ID, created.ThreadID)
	require.NotContains(t, string(created.Payload), "partial...")

	forkTh, ok := st.GetThread(forked.ID)
	require.True(t, ok)
	require.Zero(t, forkTh.LastCompletedSeq)
	require.Nil(t, forkTh.LastCompletedAt)
	require.False(t, forkTh.Running, "forked thread must never inherit running=true from a streaming source turn")
	require.True(t, forkTh.UpdatedAt.After(beforeFork), "forked thread UpdatedAt must reflect fork creation time")

	forkTurns, _ := st.ThreadTimeline(forked.ID)
	require.Len(t, forkTurns, 5)
	require.True(t, forkTurns[0].CreatedAt.Equal(oldTS), "historical user turn timestamp must be preserved")
	require.Equal(t, "done", forkTurns[1].Status)
	require.True(t, forkTurns[1].CreatedAt.Equal(oldTS.Add(time.Minute)))
	require.Equal(t, "error", forkTurns[2].Status)
	require.Equal(t, "cancelled", forkTurns[3].Status)
	require.Equal(t, "cancelled", forkTurns[4].Status, "streaming turn must be finalized as cancelled on fork")
	require.Equal(t, "partial...", forkTurns[4].Content)

	// Immediate auto-archive sweep must NOT archive the newly forked thread!
	archived, err := svc.AutoArchiveStaleThreadsForUser(tc.UserID, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, 0, archived)
	forkTh, _ = st.GetThread(forked.ID)
	require.False(t, forkTh.Archived)

	// Fresh replay must match live projection.
	pReplay := projection.NewEngine(j)
	defer pReplay.Close()
	stReplay, err := pReplay.StateFor(tc.UserID)
	require.NoError(t, err)
	replayForkTh, ok := stReplay.GetThread(forked.ID)
	require.True(t, ok)
	require.True(t, replayForkTh.UpdatedAt.After(beforeFork))
	require.Zero(t, replayForkTh.LastCompletedSeq)
	replayTurns, _ := stReplay.ThreadTimeline(forked.ID)
	require.Len(t, replayTurns, 5)
	require.Equal(t, forkTurns, replayTurns)
	require.Equal(t, "error", replayTurns[2].Status)
	require.Equal(t, "cancelled", replayTurns[3].Status)
	require.Equal(t, "cancelled", replayTurns[4].Status)
}

type busyQueueTransport struct{ spyTransport }

func (*busyQueueTransport) RunTurn(ctx context.Context, _ actor.RunRequest) (*actor.RunResult, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// [K-03] & [K-04]: Workbench queue commands delegate to Runtime's serialized queue methods.
func TestThreadQueueCommands_ViaWorkbenchDispatch(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &busyQueueTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-q", "", "admin", projection.ThreadView{
		ID: "th-q", WorkspaceID: "ws1", Title: "Queue", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	require.NoError(t, rt.SendMessage(tc, "th-q", "in progress", false))
	require.True(t, rt.IsThreadActive(tc.UserID, "th-q"))
	_, err = j.Append(tc, journal.EventTurnQueued, "ws1", "th-q", "", "admin", map[string]string{"id": "q1", "content": "one"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnQueued, "ws1", "th-q", "", "admin", map[string]string{"id": "q2", "content": "two"})
	require.NoError(t, err)

	change := json.RawMessage(`{"threadId":"th-q","itemId":"q1","expected":[{"id":"q1","content":"one"},{"id":"q2","content":"two"}],"content":"edited"}`)
	_, err = svc.Dispatch(context.Background(), tc, "thread.queue.revise", change)
	require.NoError(t, err)
	_, err = svc.Dispatch(context.Background(), tc, "thread.queue.revise", change)
	require.Error(t, err)
	_, err = svc.Dispatch(context.Background(), tc, "thread.queue.revise", json.RawMessage(`{"threadId":"th-q","itemId":"q2","expected":[{"id":"q1","content":"edited"},{"id":"q2","content":"two"}],"position":0}`))
	require.NoError(t, err)
	revised, _ := p.StateFor(tc.UserID)
	moved, _ := revised.GetThread("th-q")
	require.Equal(t, "edited", moved.Queue[1].Content)
	// Prioritize q2 -> moves to front.
	res, err := svc.Dispatch(context.Background(), tc, "thread.queue.prioritize", json.RawMessage(`{"threadId":"th-q","itemId":"q2","interrupt":false}`))
	require.NoError(t, err)
	require.NotContains(t, res, "noop")

	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, _ := st.GetThread("th-q")
	require.Len(t, th.Queue, 2)
	require.Equal(t, "q2", th.Queue[0].ID)

	// Remove q2, then removing q2 again reports noop.
	res, err = svc.Dispatch(context.Background(), tc, "thread.queue.remove", json.RawMessage(`{"threadId":"th-q","itemId":"q2"}`))
	require.NoError(t, err)
	require.NotContains(t, res, "noop")
	res, err = svc.Dispatch(context.Background(), tc, "thread.queue.remove", json.RawMessage(`{"threadId":"th-q","itemId":"q2"}`))
	require.NoError(t, err)
	require.Equal(t, true, res["noop"])

	// Clear remaining item, then clearing again reports noop.
	res, err = svc.Dispatch(context.Background(), tc, "thread.queue.clear", json.RawMessage(`{"threadId":"th-q"}`))
	require.NoError(t, err)
	require.NotContains(t, res, "noop")
	res, err = svc.Dispatch(context.Background(), tc, "thread.queue.clear", json.RawMessage(`{"threadId":"th-q"}`))
	require.NoError(t, err)
	require.Equal(t, true, res["noop"])
}

// [K-06]: Forking a thread that ends on an awaitingStart user turn must NOT mark
// the forked historical user turn as awaitingStart or trigger restart recovery on it.
func TestThreadFork_EndingOnUserTurnDoesNotTriggerRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "src-await", "", "admin", projection.ThreadView{
		ID: "src-await", WorkspaceID: "ws1", Title: "Source", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnUserMessage, "ws1", "src-await", "u-live", "admin", map[string]any{
		"content": "still waiting", "awaitingStart": true,
	})
	require.NoError(t, err)

	res, err := svc.Dispatch(context.Background(), tc, "thread.fork", json.RawMessage(`{"threadId":"src-await","upToTurnId":"u-live"}`))
	require.NoError(t, err)
	forked := res["thread"].(projection.ThreadView)

	// Simulate server restart: only the live source thread should recover; forked thread stays at 1 turn.
	pRestart := projection.NewEngine(j)
	defer pRestart.Close()
	stRestart, err := pRestart.StateFor(tc.UserID)
	require.NoError(t, err)

	srcTurns, _ := stRestart.ThreadTimeline("src-await")
	require.Len(t, srcTurns, 2)
	require.Equal(t, "interrupted", srcTurns[1].Status)

	forkTurns, _ := stRestart.ThreadTimeline(forked.ID)
	require.Len(t, forkTurns, 1, "forked historical user turn must not receive a false restart recovery turn")
	require.Equal(t, "user", forkTurns[0].Role)
}

type gatedSwitchTransport struct {
	spyTransport
	mu         sync.Mutex
	calls      []actor.RunRequest
	started    chan string
	release    chan struct{}
	blockFirst bool
}

func (g *gatedSwitchTransport) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	g.mu.Lock()
	g.calls = append(g.calls, req)
	shouldBlock := g.blockFirst && len(g.calls) == 1
	g.mu.Unlock()

	if g.started != nil {
		g.started <- req.Agent.ID
	}
	if shouldBlock {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-g.release:
		}
	}
	if req.OnEvent != nil {
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "reply-from-" + req.Agent.ID}})
	}
	return &actor.RunResult{ACPSessionID: "sid-" + req.Agent.ID, StopReason: "end_turn"}, nil
}

func TestThreadUpdate_SwitchAgentDuringActiveTurnDoesNotInterrupt(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "antigravity", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	tr := &gatedSwitchTransport{
		started:    make(chan string, 4),
		release:    make(chan struct{}),
		blockFirst: true,
	}
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W1", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws2", "", "", "sys", map[string]string{"id": "ws2", "name": "W2", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-live", "", "admin", projection.ThreadView{
		ID: "th-live", WorkspaceID: "ws1", Title: "Live", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)

	// Start turn 1 on codex and wait until RunTurn is actively in-flight.
	_, err = svc.Dispatch(context.Background(), tc, "thread.send", json.RawMessage(`{"threadId":"th-live","content":"first prompt"}`))
	require.NoError(t, err)
	select {
	case aid := <-tr.started:
		require.Equal(t, "codex", aid)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first turn to start")
	}

	// Switch agent codex -> antigravity while codex is still running.
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{
		"threadId":"th-live","agentId":"antigravity","model":"gemini-pro","thinkingEffort":"high"
	}`))
	require.NoError(t, err)
	require.Zero(t, tr.cancels.Load(), "switching agent must not cancel the active turn")
	require.Zero(t, tr.resets.Load(), "switching agent must not reset the active thread")

	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th-live")
	require.True(t, ok)
	require.Equal(t, "antigravity", th.AgentID)
	require.True(t, th.Running, "in-flight turn must remain running after switching agent")

	// Queue a follow-up prompt while turn 1 is still running; it should route to the newly selected agent.
	sendRes, err := svc.Dispatch(context.Background(), tc, "thread.send", json.RawMessage(`{"threadId":"th-live","content":"second prompt"}`))
	require.NoError(t, err)
	require.Equal(t, true, sendRes["queued"])

	// Let turn 1 finish normally on codex.
	close(tr.release)
	select {
	case aid := <-tr.started:
		require.Equal(t, "antigravity", aid)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued follow-up turn on antigravity")
	}
	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th-live")
	}, 3*time.Second, 10*time.Millisecond)

	require.Zero(t, tr.cancels.Load())
	require.Zero(t, tr.resets.Load())

	turns, _ := st.ThreadTimeline("th-live")
	require.Len(t, turns, 4)
	require.Equal(t, "codex", turns[1].ActorID)
	require.Equal(t, "done", turns[1].Status)
	require.Equal(t, "reply-from-codex", turns[1].Content)
	require.Equal(t, "antigravity", turns[3].ActorID)
	require.Equal(t, "done", turns[3].Status)
	require.Equal(t, "reply-from-antigravity", turns[3].Content)

	tr.mu.Lock()
	require.Len(t, tr.calls, 2)
	require.Equal(t, "codex", tr.calls[0].Agent.ID)
	require.Equal(t, "antigravity", tr.calls[1].Agent.ID)
	require.Equal(t, "gemini-pro", tr.calls[1].Model)
	require.Equal(t, "high", tr.calls[1].ThinkingEffort)
	require.Contains(t, tr.calls[1].Prompt, "reply-from-codex")
	tr.mu.Unlock()

	th, ok = st.GetThread("th-live")
	require.True(t, ok)
	require.Equal(t, "antigravity", th.AgentID)
	require.Equal(t, "sid-codex", th.SessionIDFor("codex"))
	require.Equal(t, "sid-antigravity", th.SessionIDFor("antigravity"))
	require.Equal(t, "sid-antigravity", th.ACPSessionID)

	// Switching workspace during an active turn must still cancel & reset the thread.
	tr.mu.Lock()
	tr.calls = nil
	tr.blockFirst = true
	tr.release = make(chan struct{})
	tr.mu.Unlock()

	_, err = svc.Dispatch(context.Background(), tc, "thread.send", json.RawMessage(`{"threadId":"th-live","content":"before ws switch"}`))
	require.NoError(t, err)
	select {
	case <-tr.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn before workspace switch")
	}
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th-live","workspaceId":"ws2"}`))
	require.NoError(t, err)
	require.Equal(t, int32(1), tr.cancels.Load())
	require.Equal(t, int32(1), tr.resets.Load())
	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th-live")
	}, 3*time.Second, 10*time.Millisecond)
}
