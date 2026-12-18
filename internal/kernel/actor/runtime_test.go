package actor_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type recordedReq struct {
	agentID            string
	acpSessionID       string
	model              string
	thinkingEffort     string
	prompt             string
	freshSessionPrompt string
}

type fakeTransport struct {
	mu             sync.Mutex
	activeOnThread map[string]int
	maxConcurrent  atomic.Int32
	calls          atomic.Int32
	sessionsSeen   map[string][]string
	requests       []recordedReq
	resetCount     atomic.Int32
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		activeOnThread: map[string]int{},
		sessionsSeen:   map[string][]string{},
	}
}

func (f *fakeTransport) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	preview := req
	if _, err := preview.SelectSessionPrompt(ctx, true); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	f.mu.Lock()
	f.activeOnThread[req.ThreadID]++
	cur := int32(f.activeOnThread[req.ThreadID])
	if cur > f.maxConcurrent.Load() {
		f.maxConcurrent.Store(cur)
	}
	f.sessionsSeen[req.Agent.ID] = append(f.sessionsSeen[req.Agent.ID], req.ACPSessionID)
	f.requests = append(f.requests, recordedReq{
		agentID:            req.Agent.ID,
		acpSessionID:       req.ACPSessionID,
		model:              req.Model,
		thinkingEffort:     req.ThinkingEffort,
		prompt:             req.Prompt,
		freshSessionPrompt: preview.Prompt,
	})
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.activeOnThread[req.ThreadID]--
		f.mu.Unlock()
	}()

	select {
	case <-time.After(40 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if req.OnEvent != nil {
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "ok from " + req.Agent.ID}})
	}
	return &actor.RunResult{
		ACPSessionID: "sid-" + req.Agent.ID,
		StopReason:   "end_turn",
		InputTokens:  1000,
		OutputTokens: 500,
		CostUSD:      0, // triggers control-plane pricing fallback
		DurationMs:   40,
	}, nil
}

func (f *fakeTransport) CancelThread(int64, string, string) {}
func (f *fakeTransport) ResetThread(int64, string)          { f.resetCount.Add(1) }
func (f *fakeTransport) CloseAll()                          {}

func (f *fakeTransport) snapshotRequests() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedReq, len(f.requests))
	copy(out, f.requests)
	return out
}

func newDirectRuntime(t *testing.T, dir string) (*actor.Runtime, *tenant.Context, *projection.Engine, *fakeTransport) {
	t.Helper()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	t.Cleanup(func() { ctrl.Close() })

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertPricing(&store.PricingRecord{
		ModelPattern: "m-*", InputPerM: 10.0, OutputPerM: 20.0, PerTurn: 0.01,
	}))

	j := journal.NewEngine(dir)
	t.Cleanup(func() { j.Close() })
	p := projection.NewEngine(j)
	t.Cleanup(p.Close)
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	t.Cleanup(rt.Close)

	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: dir,
	}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th1", "", "sys", projection.ThreadView{
		ID: "th1", WorkspaceID: "ws1", Title: "T", Kind: "direct", AgentID: "a1", Model: "m-pro",
	})
	require.NoError(t, err)

	return rt, tc, p, ft
}

func TestRuntime_JournalFailureDoesNotLeaveStreamingOrCountUsage(t *testing.T) {
	for _, kind := range []journal.EventKind{journal.EventTurnStarted, journal.EventTurnTextDelta, journal.EventTurnCompleted, journal.EventUsageRecorded} {
		t.Run(string(kind), func(t *testing.T) {
			dir := t.TempDir()
			rt, tc, p, ft := newDirectRuntime(t, dir)
			st, err := p.StateFor(tc.UserID)
			require.NoError(t, err)
			db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(`CREATE TRIGGER reject_event BEFORE INSERT ON events
    WHEN NEW.kind='` + string(kind) + `' BEGIN SELECT RAISE(ABORT,'journal write failed'); END`)
			require.NoError(t, err)
			require.NoError(t, rt.SendMessage(tc, "th1", "hello", false))
			require.Eventually(t, func() bool {
				turns, _ := st.ThreadTimeline("th1")
				return len(turns) == 2 && turns[1].Status != "streaming"
			}, 2*time.Second, 10*time.Millisecond)
			th, ok := st.GetThread("th1")
			require.True(t, ok)
			require.False(t, th.Running)
			require.Equal(t, "error", th.LastCompletedStatus)
			require.Zero(t, st.UsageSummary().TurnsTotal)
			if kind == journal.EventTurnStarted {
				require.Zero(t, ft.calls.Load())
			}

			_, err = db.Exec("DROP TRIGGER reject_event")
			require.NoError(t, err)
			require.NoError(t, rt.SendMessage(tc, "th1", "retry", false))
			require.Eventually(t, func() bool { return st.UsageSummary().TurnsTotal == 1 }, 2*time.Second, 10*time.Millisecond)
			turns, _ := st.ThreadTimeline("th1")
			require.Len(t, turns, 4)
			require.Equal(t, "error", turns[1].Status)
			require.Equal(t, "done", turns[3].Status)
		})
	}
}

func TestRuntimeSlashCommandsPreserveSessionAndArguments(t *testing.T) {
	rt, tc, _, transport := newDirectRuntime(t, t.TempDir())
	prompts := []string{"/compact", "/project:review-code  @a1 src/app.go\n包含测试", "/tmp/file.go 介绍一下"}
	for _, prompt := range prompts {
		require.NoError(t, rt.SendMessage(tc, "th1", prompt, false))
	}
	require.Eventually(t, func() bool {
		return len(transport.snapshotRequests()) == len(prompts)
	}, 3*time.Second, 10*time.Millisecond)
	requests := transport.snapshotRequests()
	require.Empty(t, requests[0].acpSessionID)
	require.Equal(t, "sid-a1", requests[1].acpSessionID)
	for index, prompt := range prompts[:2] {
		require.Equal(t, prompt, requests[index].prompt)
		require.Equal(t, prompt, requests[index].freshSessionPrompt)
	}
	require.Contains(t, requests[2].freshSessionPrompt, "[User]\n"+prompts[2])
	require.Contains(t, requests[2].freshSessionPrompt, "[Previous Conversation Context]")
}

func TestRuntime_StrictPerThreadSerializationAndPricingFallback(t *testing.T) {
	rt, tc, p, ft := newDirectRuntime(t, t.TempDir())

	// Blast 3 concurrent messages to the same thread: 1 executes immediately, 2 queue and drain serially.
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, rt.SendMessage(tc, "th1", "hello", false))
		}()
	}
	wg.Wait()

	require.Eventually(t, func() bool {
		return ft.calls.Load() == 3
	}, 3*time.Second, 20*time.Millisecond)

	require.Equal(t, int32(1), ft.maxConcurrent.Load(), "never run >1 turn concurrently on the same thread")

	st, err := p.StateFor(1)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return st.UsageSummary().TurnsTotal == 3
	}, 2*time.Second, 20*time.Millisecond)

	// Expected cost per turn: 0.01 + (1000/1e6)*10 + (500/1e6)*20 = 0.03 -> 3 turns = 0.09
	require.InDelta(t, 0.09, st.UsageSummary().CostTotalUSD, 1e-6)
}

func TestRuntime_ConcurrentCloseDuringSendNeverPanics(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th1", "", "sys", projection.ThreadView{
		ID: "th1", WorkspaceID: "ws1", Title: "T", Kind: "direct", AgentID: "a1", Model: "m-pro",
	})

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = rt.SendMessage(tc, "th1", "hello", false)
		}()
	}
	time.Sleep(5 * time.Millisecond)
	rt.Close()
	wg.Wait()
}

func TestRuntime_SwitchAgentInheritsPriorContext(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Codex", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a2", Name: "Antigravity", Backend: "acp", Command: "/bin/true", DefaultModel: "m2", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	wsDir := filepath.Join(dir, "workspace")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": wsDir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-switch", "", "sys", projection.ThreadView{
		ID: "th-switch", WorkspaceID: "ws1", Title: "Switch Test", Kind: "direct", AgentID: "a1", Model: "m1",
	})
	require.NoError(t, err)

	waitCalls := func(want int32) {
		t.Helper()
		require.Eventually(t, func() bool {
			return ft.calls.Load() == want
		}, 3*time.Second, 20*time.Millisecond)
		st, err := p.StateFor(1)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("th-switch")
			return ok && !th.Running
		}, 2*time.Second, 20*time.Millisecond)
	}

	// Turn 1: User introduces themselves to Agent a1.
	require.NoError(t, rt.SendMessage(tc, "th-switch", "im 小明", false))
	waitCalls(1)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-switch")
	require.True(t, ok)
	require.Equal(t, "sid-a1", th.ACPSessionID)

	// Switch thread agent from a1 -> a2.
	_, err = j.Append(tc, journal.EventThreadUpdated, "ws1", "th-switch", "", tc.Username, map[string]any{"agentId": "a2"})
	require.NoError(t, err)
	th, _ = st.GetThread("th-switch")
	require.Equal(t, "", th.ACPSessionID, "switching agent must clear previous agent's ACP session ID")

	// Turn 2: Talk to new Agent a2 -> must start a fresh session and inherit Turn 1 context.
	require.NoError(t, rt.SendMessage(tc, "th-switch", "我喜欢蓝色", false))
	waitCalls(2)

	// Turn 3: Continue talking to Agent a2 -> must reuse sid-a2 without duplicating context in Prompt,
	// while still populating FreshSessionPrompt for LoadSession-fallback resilience.
	require.NoError(t, rt.SendMessage(tc, "th-switch", "继续说", false))
	waitCalls(3)

	// Switch BACK to Agent a1 -> Turn 4 resumes sid-a1 with incremental updates from a2,
	// while FreshSessionPrompt carries full prior context for seamless LoadSession fallback.
	_, err = j.Append(tc, journal.EventThreadUpdated, "ws1", "th-switch", "", tc.Username, map[string]any{"agentId": "a1"})
	require.NoError(t, err)
	th, _ = st.GetThread("th-switch")
	require.Equal(t, "sid-a1", th.ACPSessionID, "switching back must restore a1's preserved session")
	require.NoError(t, rt.SendMessage(tc, "th-switch", "我叫什么？我喜欢什么颜色？", false))
	waitCalls(4)

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 4)

	// Turn 2 (a2 after switch): empty ACPSessionID + workspace anchor + prior context containing "im 小明" and a1 reply.
	require.Equal(t, "a2", reqs[1].agentID)
	require.Equal(t, "", reqs[1].acpSessionID)
	require.Contains(t, reqs[1].prompt, "[Workspace & Task State]")
	require.Contains(t, reqs[1].prompt, dir)
	require.Contains(t, reqs[1].prompt, "[Previous Conversation Context]")
	require.Contains(t, reqs[1].prompt, "im 小明")
	require.Contains(t, reqs[1].prompt, "ok from a1")

	// Turn 3 (a2 continuing uninterrupted): reuses sid-a2, clean prompt without duplicate history, fresh fallback has history.
	require.Equal(t, "a2", reqs[2].agentID)
	require.Equal(t, "sid-a2", reqs[2].acpSessionID)
	require.NotContains(t, reqs[2].prompt, "[Previous Conversation Context]")
	require.NotContains(t, reqs[2].prompt, "[Conversation Updates Since Your Last Reply]")
	require.Contains(t, reqs[2].freshSessionPrompt, "[Workspace & Task State]")
	require.Contains(t, reqs[2].freshSessionPrompt, "[Previous Conversation Context]")
	require.Contains(t, reqs[2].freshSessionPrompt, "我喜欢蓝色")

	// Turn 4 (switched back to a1): reuses sid-a1 with delta updates since a1's last reply,
	// AND populates full prior context in FreshSessionPrompt for LoadSession fallback.
	require.Equal(t, "a1", reqs[3].agentID)
	require.Equal(t, "sid-a1", reqs[3].acpSessionID)
	require.Contains(t, reqs[3].prompt, "[Conversation Updates Since Your Last Reply]")
	require.Contains(t, reqs[3].prompt, "我喜欢蓝色")
	require.Contains(t, reqs[3].prompt, "ok from a2")
	require.Contains(t, reqs[3].freshSessionPrompt, "[Workspace & Task State]")
	require.Contains(t, reqs[3].freshSessionPrompt, "[Previous Conversation Context]")
	require.Contains(t, reqs[3].freshSessionPrompt, "im 小明")
	require.Contains(t, reqs[3].freshSessionPrompt, "我喜欢蓝色")
	require.Contains(t, reqs[3].freshSessionPrompt, "ok from a2")
}

func TestRuntime_HotSwapBackWarnsOnFilesModifiedWhileAway(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "agy", Name: "Antigravity", Backend: "acp", Command: "/bin/true", DefaultModel: "m2", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "Temp", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-files", "", "sys", projection.ThreadView{
		ID: "th-files", WorkspaceID: "ws1", Title: "Files", Kind: "direct", AgentID: "codex",
		ACPSessionID: "sid-codex", ACPSessions: map[string]string{"codex": "sid-codex", "agy": "sid-agy"},
	})
	// Turn 1: Codex previously worked on the thread.
	_, _ = j.Append(tc, journal.EventTurnUserMessage, "ws1", "th-files", "u1", "admin", map[string]string{"content": "看看 main.go"})
	_, _ = j.Append(tc, journal.EventTurnStarted, "ws1", "th-files", "t1", "codex", map[string]string{"actorName": "Codex"})
	_, _ = j.Append(tc, journal.EventTurnTextDelta, "ws1", "th-files", "t1", "codex", map[string]string{"text": "看过了。"})
	_, _ = j.Append(tc, journal.EventTurnCompleted, "ws1", "th-files", "t1", "codex", map[string]any{"status": "done"})
	// Turn 2: Antigravity modified a local file and an external repo file while Codex was swapped out.
	extFile := filepath.Join(t.TempDir(), "other-repo", "handler.go")
	_, _ = j.Append(tc, journal.EventTurnUserMessage, "ws1", "th-files", "u2", "admin", map[string]string{"content": "帮我改一下 handler"})
	_, _ = j.Append(tc, journal.EventTurnStarted, "ws1", "th-files", "t2", "agy", map[string]string{"actorName": "Antigravity"})
	_, _ = j.Append(tc, journal.EventTurnToolEvent, "ws1", "th-files", "t2", "agy", map[string]any{
		"toolCallId": "tc-edit", "title": "edit_file", "kind": "edit", "status": "completed",
		"rawInput": map[string]any{"file_path": extFile},
	})
	_, _ = j.Append(tc, journal.EventSnapshotCreated, "ws1", "th-files", "t2", "agy", projection.SnapshotView{
		ID: "snap-1", WorkspaceID: "ws1", ThreadID: "th-files", TurnID: "t2",
		BeforeOID: "aaa", AfterOID: "bbb", ChangedFiles: []string{"main.go"},
	})
	_, _ = j.Append(tc, journal.EventTurnTextDelta, "ws1", "th-files", "t2", "agy", map[string]string{"text": "改完了。"})
	_, _ = j.Append(tc, journal.EventTurnCompleted, "ws1", "th-files", "t2", "agy", map[string]any{"status": "done"})

	// Now user talks to Codex again.
	require.NoError(t, rt.SendMessage(tc, "th-files", "继续优化", false))
	require.Eventually(t, func() bool { return ft.calls.Load() == 1 }, 3*time.Second, 20*time.Millisecond)

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 1)
	require.Equal(t, "sid-codex", reqs[0].acpSessionID)
	require.Contains(t, reqs[0].prompt, "[Files Modified Since Your Last Reply — Re-read before editing]")
	require.Contains(t, reqs[0].prompt, "main.go")
	require.Contains(t, reqs[0].prompt, extFile)
	require.Contains(t, reqs[0].prompt, "[Conversation Updates Since Your Last Reply]")
	require.Contains(t, reqs[0].freshSessionPrompt, "[Workspace & Task State]")
	require.Contains(t, reqs[0].freshSessionPrompt, extFile)
}

func TestRuntime_StaleCrossAgentSessionForcesFreshContext(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a2", Name: "Agent 2", Backend: "acp", Command: "/bin/true", DefaultModel: "m2", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	// Simulate a legacy checkpointed thread where agentId was already updated to a2 while acpSessionId still holds a1's session.
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-stale", "", "sys", projection.ThreadView{
		ID: "th-stale", WorkspaceID: "ws1", Title: "Legacy", Kind: "direct", AgentID: "a2", ACPSessionID: "sid-from-a1",
	})
	_, _ = j.Append(tc, journal.EventTurnUserMessage, "ws1", "th-stale", "u1", "admin", map[string]string{"content": "im 小明"})
	_, _ = j.Append(tc, journal.EventTurnStarted, "ws1", "th-stale", "t1", "a1", map[string]string{"actorName": "Agent 1"})
	_, _ = j.Append(tc, journal.EventTurnTextDelta, "ws1", "th-stale", "t1", "a1", map[string]string{"text": "你好小明"})
	_, _ = j.Append(tc, journal.EventTurnCompleted, "ws1", "th-stale", "t1", "a1", map[string]any{"status": "done"})

	require.NoError(t, rt.SendMessage(tc, "th-stale", "我叫什么？", false))
	require.Eventually(t, func() bool {
		return ft.calls.Load() == 1
	}, 3*time.Second, 20*time.Millisecond)

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 1)
	require.Equal(t, "a2", reqs[0].agentID)
	require.Equal(t, "", reqs[0].acpSessionID, "stale session belonging to a1 must not be passed to a2")
	require.Contains(t, reqs[0].prompt, "[Previous Conversation Context]")
	require.Contains(t, reqs[0].prompt, "im 小明")
}

func TestRuntime_GroupThreadPersistsSessionsAndInjectsDeltaContext(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a2", Name: "Agent 2", Backend: "acp", Command: "/bin/true", DefaultModel: "m2", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "grp-1", "", "sys", projection.ThreadView{
		ID: "grp-1", WorkspaceID: "ws1", Title: "Group", Kind: "group", GroupMode: "host",
		GroupHostID: "a1", GroupMembers: []string{"a1", "a2"},
	})

	waitCalls := func(want int32) {
		t.Helper()
		require.Eventually(t, func() bool {
			return ft.calls.Load() == want
		}, 3*time.Second, 20*time.Millisecond)
		st, _ := p.StateFor(1)
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("grp-1")
			return ok && !th.Running
		}, 2*time.Second, 20*time.Millisecond)
	}

	require.NoError(t, rt.SendMessage(tc, "grp-1", "@a1 im 小明", false))
	waitCalls(1)
	require.NoError(t, rt.SendMessage(tc, "grp-1", "@a2 我喜欢蓝莓", false))
	waitCalls(2)
	require.NoError(t, rt.SendMessage(tc, "grp-1", "@a1 我喜欢吃什么？", false))
	waitCalls(3)

	st, _ := p.StateFor(1)
	th, ok := st.GetThread("grp-1")
	require.True(t, ok)
	require.Equal(t, "sid-a1", th.SessionIDFor("a1"))
	require.Equal(t, "sid-a2", th.SessionIDFor("a2"))

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 3)
	// a2 starts fresh and sees a1's prior turn.
	require.Equal(t, "", reqs[1].acpSessionID)
	require.Contains(t, reqs[1].prompt, "im 小明")
	// a1 resumes sid-a1 and receives the delta turns involving a2.
	require.Equal(t, "sid-a1", reqs[2].acpSessionID)
	require.Contains(t, reqs[2].prompt, "[Conversation Updates Since Your Last Reply]")
	require.Contains(t, reqs[2].prompt, "我喜欢蓝莓")
}

func TestRuntime_RetryCompletedMessageRunsAgentOnce(t *testing.T) {
	rt, tc, proj, ft := newDirectRuntime(t, t.TempDir())
	st, err := proj.StateFor(tc.UserID)
	require.NoError(t, err)
	send := func(id, content string) {
		t.Helper()
		_, err := rt.SendMessageWithID(tc, "th1", content, false, id)
		require.NoError(t, err)
	}

	send("message-1", "first")
	require.Eventually(t, func() bool {
		return st.UsageSummary().TurnsTotal == 1
	}, 3*time.Second, 5*time.Millisecond)

	// Simulate a lost receipt. The next distinct message lets us observe
	// all earlier invocations without assuming how long a retry takes.
	send("message-1", "first")
	send("message-2", "follow-up")
	require.Eventually(t, func() bool {
		reqs := ft.snapshotRequests()
		return len(reqs) > 0 && reqs[len(reqs)-1].prompt == "follow-up"
	}, 3*time.Second, 5*time.Millisecond)
	require.EqualValues(t, 2, ft.calls.Load(), "two distinct messages should cause two agent runs")
}

func TestRuntime_OneConcurrentSubmissionPerClientID(t *testing.T) {
	rt, tc, proj, ft := newDirectRuntime(t, t.TempDir())
	const senders = 12
	receipts := make([]actor.SendResult, senders)
	errs := make([]error, senders)
	var wg sync.WaitGroup
	for i := range receipts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			receipts[i], errs[i] = rt.SendMessageWithID(tc, "th1", "same", false, "client-a")
		}()
	}
	wg.Wait()
	var accepted int
	for i, result := range receipts {
		require.NoError(t, errs[i])
		require.Equal(t, "client-a", result.TurnID)
		if !result.Duplicate {
			accepted++
		}
	}
	require.Equal(t, 1, accepted)
	_, err := rt.SendMessageWithID(tc, "th1", "different", true, "client-a")
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	_, err = rt.SendMessageWithID(tc, "th1", "same", false, "client-b")
	require.NoError(t, err)
	st, err := proj.StateFor(tc.UserID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return st.UsageSummary().TurnsTotal == 2 }, 3*time.Second, 5*time.Millisecond)
	turns, _ := st.ThreadTimeline("th1")
	require.Len(t, turns, 4)
	require.Equal(t, "client-b", turns[2].ID)
	require.EqualValues(t, 2, ft.calls.Load())
}

func TestRuntime_UnifiedThreadAtMentionsMultiAgentCollaboration(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "acp", Command: "/bin/true",
		DefaultModel: "gemini-4-neon", DefaultEffort: "high", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "acp", Command: "/bin/true",
		DefaultModel: "gpt-5.4", DefaultEffort: "medium", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	wsDir := filepath.Join(dir, "workspace")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": wsDir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-uni", "", "sys", projection.ThreadView{
		ID: "th-uni", WorkspaceID: "ws1", Title: "Unified", Kind: "direct",
		AgentID: "antigravity", Model: "gemini-4-neon", ThinkingEffort: "high",
	})
	require.NoError(t, err)

	waitCalls := func(want int32) {
		t.Helper()
		require.Eventually(t, func() bool { return ft.calls.Load() == want }, 3*time.Second, 20*time.Millisecond)
		st, _ := p.StateFor(1)
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("th-uni")
			return ok && !th.Running
		}, 2*time.Second, 20*time.Millisecond)
	}

	// Turn 1: normal direct message -> primary agent antigravity responds.
	require.NoError(t, rt.SendMessage(tc, "th-uni", "先看看架构", false))
	waitCalls(1)

	// Turn 2: @codex @antigravity in a normal thread -> codex runs first (with its own default model,
	// NOT antigravity's gemini-4-neon), then antigravity resumes sid-antigravity and sees codex's reply!
	require.NoError(t, rt.SendMessage(tc, "th-uni", "@codex @antigravity 一起评审方案", false))
	waitCalls(3)

	// Turn 3: @codex inside fenced/inline code or email must NOT summon codex.
	require.NoError(t, rt.SendMessage(tc, "th-uni", "看代码：\n```\n@codex in fence\n```\n以及 `@codex` 和 mail@codex.dev", false))
	waitCalls(4)

	// Turn 4: full-width Chinese mobile keyboard '＠codex' still routes cleanly to codex.
	require.NoError(t, rt.SendMessage(tc, "th-uni", "＠codex 帮我看一眼", false))
	waitCalls(5)

	// Turn 5: Chinese punctuation / direct CJK adjacency without spaces must match identically to frontend.
	require.NoError(t, rt.SendMessage(tc, "th-uni", "你好，@codex，@antigravity帮我再核对一下", false))
	waitCalls(7)

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 7)

	require.Equal(t, "antigravity", reqs[0].agentID)
	require.Equal(t, "gemini-4-neon", reqs[0].model)

	// Mentioned order: codex first with its own defaults and full prior handoff, receiving current prompt once.
	require.Equal(t, "codex", reqs[1].agentID)
	require.Equal(t, "", reqs[1].acpSessionID)
	require.Equal(t, "gpt-5.4", reqs[1].model)
	require.Equal(t, "medium", reqs[1].thinkingEffort)
	require.Contains(t, reqs[1].prompt, "先看看架构")
	require.Equal(t, 1, strings.Count(reqs[1].prompt, "@codex @antigravity 一起评审方案"))

	// Antigravity second: reuses sid-antigravity, receives current prompt ONLY ONCE,
	// and sees codex's peer reply causally placed after [User].
	require.Equal(t, "antigravity", reqs[2].agentID)
	require.Equal(t, "sid-antigravity", reqs[2].acpSessionID)
	require.Equal(t, "gemini-4-neon", reqs[2].model)
	require.Equal(t, 1, strings.Count(reqs[2].prompt, "@codex @antigravity 一起评审方案"))
	require.Contains(t, reqs[2].prompt, "[Peer Replies to This Request So Far]")
	require.Contains(t, reqs[2].prompt, "ok from codex")
	require.Less(t, strings.Index(reqs[2].prompt, "[User]\n@codex @antigravity 一起评审方案"), strings.Index(reqs[2].prompt, "[Peer Replies to This Request So Far]"))
	require.Equal(t, 1, strings.Count(reqs[2].freshSessionPrompt, "@codex @antigravity 一起评审方案"))
	require.Contains(t, reqs[2].freshSessionPrompt, "[Peer Replies to This Request So Far]")

	// Turn 3: code/email @codex ignored -> only primary antigravity runs.
	require.Equal(t, "antigravity", reqs[3].agentID)
	require.Equal(t, "sid-antigravity", reqs[3].acpSessionID)

	// Turn 4: full-width ＠codex routes cleanly to codex reusing sid-codex.
	require.Equal(t, "codex", reqs[4].agentID)
	require.Equal(t, "sid-codex", reqs[4].acpSessionID)

	// Turn 5: "你好，@codex，@antigravity帮我再核对一下" routes to codex then antigravity, each seeing the prompt once.
	require.Equal(t, "codex", reqs[5].agentID)
	require.Equal(t, 1, strings.Count(reqs[5].prompt, "你好，@codex，@antigravity帮我再核对一下"))
	require.Equal(t, "antigravity", reqs[6].agentID)
	require.Equal(t, 1, strings.Count(reqs[6].prompt, "你好，@codex，@antigravity帮我再核对一下"))
	require.Contains(t, reqs[6].prompt, "[Peer Replies to This Request So Far]")
}

func TestRuntime_WorkspaceSwitchAndMentionDisambiguationEndToEnd(t *testing.T) {
	base := t.TempDir()
	wsOldDir := filepath.Join(base, "ws-old")
	wsNewDir := filepath.Join(base, "ws-new")
	require.NoError(t, os.MkdirAll(wsOldDir, 0o755))
	require.NoError(t, os.MkdirAll(wsNewDir, 0o755))

	ctrl, err := store.NewControlStore(base)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex-2c5ac53a", Name: "Codex qq", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(base)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: base}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws-old", "", "", "sys", map[string]string{"id": "ws-old", "name": "OldWS", "path": wsOldDir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws-new", "", "", "sys", map[string]string{"id": "ws-new", "name": "NewWS", "path": wsNewDir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws-old", "th-ws", "", "sys", projection.ThreadView{
		ID: "th-ws", WorkspaceID: "ws-old", Title: "WS Switch", Kind: "direct", AgentID: "antigravity",
	})
	require.NoError(t, err)

	// Record a completed turn + snapshot in ws-old with a relative ChangedFiles entry.
	_, err = j.Append(tc, journal.EventTurnUserMessage, "ws-old", "th-ws", "u-old", "admin", map[string]string{"content": "修改旧仓库"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnStarted, "ws-old", "th-ws", "a-old", "antigravity", map[string]string{"actorName": "Antigravity"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnToolEvent, "ws-old", "th-ws", "a-old", "antigravity", projection.ToolEvent{
		ToolCallID: "tc-old", Title: "edit_file", Kind: "edit", Status: "completed",
		RawInput: map[string]any{"path": "pkg/old_only.go"},
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventSnapshotCreated, "ws-old", "th-ws", "a-old", "antigravity", projection.SnapshotView{
		ID: "snap-old", WorkspaceID: "ws-old", ThreadID: "th-ws", TurnID: "a-old",
		ChangedFiles: []string{"old_snap.go"},
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventTurnCompleted, "ws-old", "th-ws", "a-old", "antigravity", map[string]any{"status": "done"})
	require.NoError(t, err)

	// Switch the thread to ws-new.
	_, err = j.Append(tc, journal.EventThreadUpdated, "ws-new", "th-ws", "", "admin", map[string]any{"workspaceId": "ws-new"})
	require.NoError(t, err)

	waitCalls := func(want int32) {
		t.Helper()
		require.Eventually(t, func() bool { return ft.calls.Load() == want }, 3*time.Second, 20*time.Millisecond)
		st, _ := p.StateFor(1)
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("th-ws")
			return ok && !th.Running
		}, 2*time.Second, 20*time.Millisecond)
	}

	// 1. After workspace switch, prompt anchor must show old files under wsOldDir (NEVER relative under wsNewDir).
	// And picking "@codex" followed by "qq 登录是什么问题" must route to "codex", NOT "codex-2c5ac53a" (Codex qq).
	require.NoError(t, rt.SendMessage(tc, "th-ws", "@codex qq 登录是什么问题", false))
	waitCalls(1)

	// 2. Unclosed fenced code block must NOT summon codex -> falls back to primary antigravity.
	require.NoError(t, rt.SendMessage(tc, "th-ws", "看日志：\n```txt\n@codex crash", false))
	waitCalls(2)

	reqs := ft.snapshotRequests()
	require.Len(t, reqs, 2)

	require.Equal(t, "codex", reqs[0].agentID)
	require.Contains(t, reqs[0].prompt, filepath.Join(wsOldDir, "old_snap.go"))
	require.Contains(t, reqs[0].prompt, filepath.Join(wsOldDir, "pkg", "old_only.go"))
	require.NotContains(t, reqs[0].prompt, filepath.Join(wsNewDir, "old_snap.go"))
	require.NotContains(t, reqs[0].prompt, "\n  - old_snap.go\n")

	require.Equal(t, "antigravity", reqs[1].agentID)
}

type scriptedRelayTransport struct {
	mu       sync.Mutex
	calls    atomic.Int32
	requests []recordedReq
	handler  func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error)
}

func (s *scriptedRelayTransport) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	preview := req
	if _, err := preview.SelectSessionPrompt(ctx, true); err != nil {
		return nil, err
	}
	idx := int(s.calls.Add(1))
	s.mu.Lock()
	s.requests = append(s.requests, recordedReq{
		agentID:            req.Agent.ID,
		acpSessionID:       req.ACPSessionID,
		model:              req.Model,
		thinkingEffort:     req.ThinkingEffort,
		prompt:             req.Prompt,
		freshSessionPrompt: preview.Prompt,
	})
	s.mu.Unlock()

	reply, err := s.handler(ctx, idx, req)
	if err != nil {
		return nil, err
	}
	if req.OnEvent != nil && reply != "" {
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": reply}})
	}
	return &actor.RunResult{
		ACPSessionID: "sid-" + req.Agent.ID,
		StopReason:   "end_turn",
		InputTokens:  500,
		OutputTokens: 200,
		DurationMs:   15,
	}, nil
}

func (s *scriptedRelayTransport) CancelThread(int64, string, string) {}
func (s *scriptedRelayTransport) ResetThread(int64, string)          {}
func (s *scriptedRelayTransport) CloseAll()                          {}

func (s *scriptedRelayTransport) snapshotRequests() []recordedReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedReq, len(s.requests))
	copy(out, s.requests)
	return out
}

func TestRuntime_AgentToAgentAutonomousRelayUntilComplete(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "antigravity", Name: "Antigravity", Backend: "acp", Command: "/bin/true",
		DefaultModel: "gemini-4-neon", Specialty: "开发实现", Enabled: true,
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "acp", Command: "/bin/true",
		DefaultModel: "gpt-5.4", Specialty: "代码审查", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)

	tr := &scriptedRelayTransport{
		handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
			switch callIdx {
			case 1:
				// Hop 0 (antigravity): edits core.go and hands off to @codex on a dedicated line.
				req.OnEvent(actor.StreamEvent{Type: "tool_call", Data: map[string]any{
					"toolCallId": "tc-1", "title": "edit_file", "kind": "edit", "status": "completed",
					"rawInput": map[string]any{"path": "core.go"},
				}})
				return "已修复 core.go 并跑通单测。\n\n@codex 请审查 core.go 是否有边界漏洞。", nil
			case 2:
				// Hop 1 (codex): writes review notes and hands back to @antigravity.
				req.OnEvent(actor.StreamEvent{Type: "tool_call", Data: map[string]any{
					"toolCallId": "tc-2", "title": "edit_file", "kind": "edit", "status": "completed",
					"rawInput": map[string]any{"path": "review_notes.md"},
				}})
				return "发现空指针边界漏洞，已记录在 review_notes.md。\n\n@antigravity 请修复后再交给我复核。", nil
			case 3:
				// Hop 2 (antigravity resuming sid-antigravity): fixes and hands back to @codex.
				req.OnEvent(actor.StreamEvent{Type: "tool_call", Data: map[string]any{
					"toolCallId": "tc-3", "title": "edit_file", "kind": "edit", "status": "completed",
					"rawInput": map[string]any{"path": "core.go"},
				}})
				return "边界漏洞已修复。\n\n@codex 请再复核一次。", nil
			case 4:
				// Hop 3 (codex resuming sid-codex): concludes with mid-sentence mention -> relay ends!
				return "复核通过，刚才 @antigravity 的修复已验证无误，工作完成。", nil
			default:
				return "unexpected extra call", nil
			}
		},
	}

	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	wsDir := filepath.Join(dir, "workspace")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": wsDir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-relay", "", "sys", projection.ThreadView{
		ID: "th-relay", WorkspaceID: "ws1", Title: "Relay", Kind: "direct", AgentID: "antigravity",
	})
	require.NoError(t, err)

	userGoal := "修完 core.go 的 bug，然后交给 codex 审查，有缺陷继续修直到通过"
	require.NoError(t, rt.SendMessage(tc, "th-relay", userGoal, false))

	require.Eventually(t, func() bool {
		if tr.calls.Load() < 4 {
			return false
		}
		st, _ := p.StateFor(1)
		th, ok := st.GetThread("th-relay")
		return ok && !th.Running
	}, 3*time.Second, 20*time.Millisecond)
	time.Sleep(80 * time.Millisecond)

	reqs := tr.snapshotRequests()
	require.Len(t, reqs, 4, "relay must stop cleanly once codex concludes without line-starting @agentId")

	// Hop 0: antigravity gets peer roster containing @codex.
	require.Equal(t, "antigravity", reqs[0].agentID)
	require.Contains(t, reqs[0].prompt, "[Agent Collaboration")
	require.Contains(t, reqs[0].prompt, "`@codex`")

	// Hop 1: codex starts fresh, receives user goal ONCE, antigravity's reply, core.go anchor, and Hop 1/8 handoff.
	require.Equal(t, "codex", reqs[1].agentID)
	require.Equal(t, "", reqs[1].acpSessionID)
	require.Equal(t, 1, strings.Count(reqs[1].prompt, userGoal))
	require.Contains(t, reqs[1].prompt, "core.go")
	require.Contains(t, reqs[1].prompt, "[Peer Replies to This Request So Far]")
	require.Contains(t, reqs[1].prompt, "[Handoff From @antigravity — Hop 1/8]")

	// Hop 2: antigravity resumes sid-antigravity in the SAME round -> gets ONLY delta peer reply,
	// review_notes.md modified warning, and Hop 2/8 handoff (NO duplicate user prompt, NO own Hop 0 echo!).
	require.Equal(t, "antigravity", reqs[2].agentID)
	require.Equal(t, "sid-antigravity", reqs[2].acpSessionID)
	require.NotContains(t, reqs[2].prompt, "[User]\n"+userGoal)
	require.NotContains(t, reqs[2].prompt, "已修复 core.go 并跑通单测")
	require.Contains(t, reqs[2].prompt, "[Files Modified Since Your Last Reply — Re-read before editing]")
	require.Contains(t, reqs[2].prompt, "- review_notes.md")
	require.NotContains(t, reqs[2].prompt, "- core.go")
	require.Contains(t, reqs[2].prompt, "[Peer Replies Since Your Last Reply]")
	require.Contains(t, reqs[2].prompt, "发现空指针边界漏洞")
	require.Contains(t, reqs[2].prompt, "[Handoff From @codex — Hop 2/8]")
	// Cold-start fallback prompt still contains full canonical history + user goal + all peer replies.
	require.Equal(t, 1, strings.Count(reqs[2].freshSessionPrompt, userGoal))
	require.Contains(t, reqs[2].freshSessionPrompt, "[Peer Replies to This Request So Far]")

	// Hop 3: codex resumes sid-codex -> gets fresh core.go modified alert + antigravity's Hop 2 fix only.
	require.Equal(t, "codex", reqs[3].agentID)
	require.Equal(t, "sid-codex", reqs[3].acpSessionID)
	require.NotContains(t, reqs[3].prompt, "[User]\n"+userGoal)
	require.Contains(t, reqs[3].prompt, "- core.go")
	require.Contains(t, reqs[3].prompt, "边界漏洞已修复")
	require.Contains(t, reqs[3].prompt, "[Handoff From @antigravity — Hop 3/8]")
}

func TestRuntime_AgentRelaySafetyGuardrails(t *testing.T) {
	t.Run("hard_hop_cap_stops_infinite_ping_pong", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "a", Name: "A", Backend: "acp", Command: "/bin/true", Enabled: true}))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "b", Name: "B", Backend: "acp", Command: "/bin/true", Enabled: true}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				if req.Agent.ID == "a" {
					return "@b 继续 ping", nil
				}
				return "@a 继续 pong", nil
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
		_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-cap", "", "sys", projection.ThreadView{
			ID: "th-cap", WorkspaceID: "ws1", Title: "Cap", Kind: "direct", AgentID: "a",
		})

		require.NoError(t, rt.SendMessage(tc, "th-cap", "开始乒乓测试", false))
		require.Eventually(t, func() bool {
			if tr.calls.Load() < 9 {
				return false
			}
			st, _ := p.StateFor(1)
			th, ok := st.GetThread("th-cap")
			return ok && !th.Running
		}, 3*time.Second, 20*time.Millisecond)
		time.Sleep(80 * time.Millisecond)

		reqs := tr.snapshotRequests()
		// 1 initial turn (Hop 0) + 8 autonomous relay hops = 9 total turns.
		require.Len(t, reqs, 9)
		require.Contains(t, reqs[8].prompt, "Final Autonomous Hop 8/8")
	})

	t.Run("ask_question_pauses_relay_and_rbac_blocks_admin_agent", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "worker", Name: "Worker", Backend: "acp", Command: "/bin/true", Enabled: true}))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "reviewer", Name: "Reviewer", Backend: "acp", Command: "/bin/true", Enabled: true}))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "root-only", Name: "RootOnly", Backend: "acp", Command: "/bin/true", AdminOnly: true, Enabled: true}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				if callIdx == 1 {
					// Emit an ask_question tool call AND try to hand off to reviewer -> must pause for user!
					req.OnEvent(actor.StreamEvent{Type: "tool_call", Data: map[string]any{
						"toolCallId": "ask-1", "title": "ask_question", "kind": "ask", "status": "completed",
						"rawInput": map[string]any{
							"questions": []any{map[string]any{
								"question": "是否允许覆盖配置？",
								"options":  []any{"允许", "拒绝"},
							}},
						},
					}})
					return "请先确认。\n\n@reviewer 请审查", nil
				}
				// Call 2: try to delegate to AdminOnly @root-only as a non-admin user -> must be blocked!
				return "尝试找管理员代理。\n\n@root-only 请帮我改系统文件", nil
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{UserID: 2, Username: "alice", Role: tenant.RoleUser, WorkspaceRoot: dir}
		_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-guard", "", "sys", projection.ThreadView{
			ID: "th-guard", WorkspaceID: "ws1", Title: "Guard", Kind: "direct", AgentID: "worker",
		})

		require.NoError(t, rt.SendMessage(tc, "th-guard", "帮我改配置", false))
		require.Eventually(t, func() bool {
			st, _ := p.StateFor(2)
			th, ok := st.GetThread("th-guard")
			return tr.calls.Load() == 1 && ok && !th.Running
		}, 3*time.Second, 20*time.Millisecond)
		time.Sleep(60 * time.Millisecond)
		require.EqualValues(t, 1, tr.calls.Load(), "ask_question must pause autonomous relay")

		// Non-admin user must never see @root-only in peer roster or trigger it via handoff.
		require.NoError(t, rt.SendMessage(tc, "th-guard", "继续", false))
		require.Eventually(t, func() bool {
			st, _ := p.StateFor(2)
			th, ok := st.GetThread("th-guard")
			return tr.calls.Load() == 2 && ok && !th.Running
		}, 3*time.Second, 20*time.Millisecond)
		time.Sleep(60 * time.Millisecond)

		reqs := tr.snapshotRequests()
		require.Len(t, reqs, 2)
		require.NotContains(t, reqs[0].prompt, "root-only")
		require.Contains(t, reqs[0].prompt, "`@reviewer`")
	})

	t.Run("queued_user_message_preempts_autonomous_relay_and_avoids_duplicate_pending_target", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "a", Name: "A", Backend: "acp", Command: "/bin/true", Enabled: true}))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "b", Name: "B", Backend: "acp", Command: "/bin/true", Enabled: true}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		hop0Started := make(chan struct{})
		releaseHop0 := make(chan struct{})
		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				switch callIdx {
				case 1:
					close(hop0Started)
					<-releaseHop0
					return "我先交接。\n\n@b 请继续", nil
				case 2:
					// This should be the queued user message running on primary agent "a", NOT autonomous hop to "b"!
					return "已优先响应用户新指令。", nil
				case 3:
					// User explicitly asked "@a @b": "a" writes "@b" at end, "b" must still run only ONCE (call 4).
					return "A 已看完。\n\n@b 请发表意见", nil
				case 4:
					return "B 已看完，结束。", nil
				default:
					return "unexpected", nil
				}
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
		_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-preempt", "", "sys", projection.ThreadView{
			ID: "th-preempt", WorkspaceID: "ws1", Title: "Preempt", Kind: "direct", AgentID: "a",
		})

		require.NoError(t, rt.SendMessage(tc, "th-preempt", "开始任务", false))
		<-hop0Started
		// User queues a new message while Hop 0 is still running.
		require.NoError(t, rt.SendMessage(tc, "th-preempt", "等等，改新需求", false))
		close(releaseHop0)

		require.Eventually(t, func() bool {
			st, _ := p.StateFor(1)
			th, ok := st.GetThread("th-preempt")
			return tr.calls.Load() == 2 && ok && !th.Running
		}, 3*time.Second, 20*time.Millisecond)
		time.Sleep(60 * time.Millisecond)

		reqs := tr.snapshotRequests()
		require.Len(t, reqs, 2)
		require.Equal(t, "a", reqs[0].agentID)
		require.Equal(t, "a", reqs[1].agentID, "queued user message must preempt autonomous relay to @b")
		require.Contains(t, reqs[1].prompt, "等等，改新需求")

		// Now test user explicitly mentioning "@a @b" where "a" also ends with "@b": "b" must run only once.
		require.NoError(t, rt.SendMessage(tc, "th-preempt", "@a @b 一起评审", false))
		require.Eventually(t, func() bool {
			st, _ := p.StateFor(1)
			th, ok := st.GetThread("th-preempt")
			return tr.calls.Load() == 4 && ok && !th.Running
		}, 3*time.Second, 20*time.Millisecond)
		time.Sleep(60 * time.Millisecond)

		reqs = tr.snapshotRequests()
		require.Len(t, reqs, 4, "already-pending target @b from user prompt must not be dispatched twice")
		require.Equal(t, "a", reqs[2].agentID)
		require.Equal(t, "b", reqs[3].agentID)
	})
}

// [K-07]: Malformed non-empty clientId values must fail with ErrInvalidInput without
// mutating the journal, invoking transport, or cancelling an active turn.
func TestRuntime_RejectsMalformedClientIDWithoutSideEffects(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

	started := make(chan struct{})
	release := make(chan struct{})
	var cancelled atomic.Bool
	tr := &scriptedRelayTransport{
		handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
			if callIdx == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					cancelled.Store(true)
					return "", ctx.Err()
				}
			}
			return "ok", nil
		},
	}
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th1", "", "sys", projection.ThreadView{
		ID: "th1", WorkspaceID: "ws1", Title: "T", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)

	require.NoError(t, rt.SendMessage(tc, "th1", "active turn", false))
	<-started

	seqBefore, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)

	badIDs := []string{
		"request.123",
		"消息-1",
		"   ",
		" leading",
		"trailing ",
		"has space",
		strings.Repeat("a", 65),
	}
	for _, badID := range badIDs {
		for attempt := 0; attempt < 2; attempt++ {
			_, sendErr := rt.SendMessageWithID(tc, "th1", "retry payload", true, badID)
			require.ErrorIs(t, sendErr, policy.ErrInvalidInput, "clientId=%q must be rejected", badID)
		}
	}

	seqAfter, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	require.Equal(t, seqBefore, seqAfter, "invalid clientIds must never mutate the journal")
	require.False(t, cancelled.Load(), "invalid clientId with interrupt=true must never cancel active turn")

	// Valid 64-byte identifier still works and preserves idempotency.
	valid64 := strings.Repeat("k", 64)
	r1, err := rt.SendMessageWithID(tc, "th1", "valid queued", false, valid64)
	require.NoError(t, err)
	require.True(t, r1.Queued)
	require.Equal(t, valid64, r1.QueueItemID)
	r2, err := rt.SendMessageWithID(tc, "th1", "valid queued", false, valid64)
	require.NoError(t, err)
	require.True(t, r2.Duplicate)

	close(release)
	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th1") && tr.calls.Load() == 2
	}, 3*time.Second, 15*time.Millisecond)
}

// [K-08]: Queued prompts and autonomous relay hops must refresh tenant permissions,
// quotas, and disabled status from the control store before dispatch.
func TestRuntime_RefreshesTenantCapabilitiesForQueuedPromptsAndRelays(t *testing.T) {
	t.Run("lowered_quota_blocks_queued_prompt", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		u := &store.UserRecord{
			Username: "bob", PasswordHash: "x", DisplayName: "Bob", Role: tenant.RoleUser,
			WorkspaceRoot: dir, AllowedAgents: []string{"a", "b"}, AllowedModels: []string{"*"},
			QuotaLimit2h: 10.0, QuotaLimitDay: 20.0,
		}
		require.NoError(t, ctrl.CreateUser(u))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "a", Name: "A", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true}))
		require.NoError(t, ctrl.UpsertPricing(&store.PricingRecord{ModelPattern: "m*", InputPerM: 1000.0, OutputPerM: 1000.0, PerTurn: 1.0}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		started := make(chan struct{})
		release := make(chan struct{})
		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				if callIdx == 1 {
					close(started)
					<-release
				}
				return "done", nil
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{
			UserID: u.ID, Username: u.Username, Role: u.Role, WorkspaceRoot: dir,
			AllowedAgents: []string{"a", "b"}, AllowedModels: []string{"*"}, QuotaLimit2h: 10.0, QuotaLimitDay: 20.0,
		}
		_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-q", "", "sys", projection.ThreadView{
			ID: "th-q", WorkspaceID: "ws1", Title: "Quota", Kind: "direct", AgentID: "a", Model: "m1",
		})
		require.NoError(t, err)

		require.NoError(t, rt.SendMessage(tc, "th-q", "turn 1", false))
		<-started
		// Queue turn 2 while turn 1 is active, then lower user's 2h quota below turn 1's cost (~$1.70).
		res, err := rt.SendMessageWithID(tc, "th-q", "turn 2", false, "q-quota")
		require.NoError(t, err)
		require.True(t, res.Queued)

		u.QuotaLimit2h = 0.50
		require.NoError(t, ctrl.UpdateUser(u))
		close(release)

		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(u.ID, "th-q")
		}, 3*time.Second, 15*time.Millisecond)
		require.EqualValues(t, 1, tr.calls.Load(), "queued turn 2 must be blocked by updated quota")

		st, err := p.StateFor(u.ID)
		require.NoError(t, err)
		turns, _ := st.ThreadTimeline("th-q")
		require.Len(t, turns, 4)
		require.Equal(t, "error", turns[3].Status)
		require.Contains(t, turns[3].Content, policy.ErrQuotaExceeded.Error())
	})

	t.Run("revoked_agent_blocks_queued_and_relay_hops", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		u := &store.UserRecord{
			Username: "carol", PasswordHash: "x", DisplayName: "Carol", Role: tenant.RoleUser,
			WorkspaceRoot: dir, AllowedAgents: []string{"a", "b"}, AllowedModels: []string{"*"},
		}
		require.NoError(t, ctrl.CreateUser(u))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "a", Name: "A", Backend: "acp", Command: "/bin/true", Enabled: true}))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "b", Name: "B", Backend: "acp", Command: "/bin/true", Enabled: true}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		started := make(chan struct{})
		release := make(chan struct{})
		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				if callIdx == 1 {
					close(started)
					<-release
					// Try to relay to @b after admin revokes b!
					return "交接。\n\n@b 请继续审查", nil
				}
				return "done", nil
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{
			UserID: u.ID, Username: u.Username, Role: u.Role, WorkspaceRoot: dir,
			AllowedAgents: []string{"a", "b"}, AllowedModels: []string{"*"},
		}
		_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-rev", "", "sys", projection.ThreadView{
			ID: "th-rev", WorkspaceID: "ws1", Title: "Revoke", Kind: "direct", AgentID: "a",
		})
		require.NoError(t, err)

		require.NoError(t, rt.SendMessage(tc, "th-rev", "start", false))
		<-started

		// Revoke access to b while hop 0 is running.
		u.AllowedAgents = []string{"a"}
		require.NoError(t, ctrl.UpdateUser(u))
		close(release)

		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(u.ID, "th-rev")
		}, 3*time.Second, 15*time.Millisecond)
		require.EqualValues(t, 1, tr.calls.Load(), "revoked agent b must not run via autonomous relay")

		// Now bind thread to b and queue while user is active, then revoke b -> queued turn must fail with ErrAgentDenied.
		_, err = j.Append(tc, journal.EventThreadUpdated, "ws1", "th-rev", "", u.Username, map[string]any{"agentId": "b"})
		require.NoError(t, err)
		require.NoError(t, rt.SendMessage(tc, "th-rev", "run on b", false))
		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(u.ID, "th-rev")
		}, 3*time.Second, 15*time.Millisecond)
		require.EqualValues(t, 1, tr.calls.Load(), "revoked bound agent b must not run or silently fall back to a")
		st, err := p.StateFor(u.ID)
		require.NoError(t, err)
		turns, _ := st.ThreadTimeline("th-rev")
		require.Equal(t, "error", turns[len(turns)-1].Status)
		require.Contains(t, turns[len(turns)-1].Content, policy.ErrAgentDenied.Error())
	})

	t.Run("disabled_user_stops_queued_prompt_and_new_sends", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		u := &store.UserRecord{
			Username: "dave", PasswordHash: "x", DisplayName: "Dave", Role: tenant.RoleUser,
			WorkspaceRoot: dir, AllowedAgents: []string{"*"}, AllowedModels: []string{"*"},
		}
		require.NoError(t, ctrl.CreateUser(u))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "a", Name: "A", Backend: "acp", Command: "/bin/true", Enabled: true}))

		j := journal.NewEngine(dir)
		defer j.Close()
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

		started := make(chan struct{})
		release := make(chan struct{})
		tr := &scriptedRelayTransport{
			handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
				if callIdx == 1 {
					close(started)
					<-release
				}
				return "done", nil
			},
		}
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
		defer rt.Close()

		tc := &tenant.Context{
			UserID: u.ID, Username: u.Username, Role: u.Role, WorkspaceRoot: dir,
			AllowedAgents: []string{"*"}, AllowedModels: []string{"*"},
		}
		_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-dis", "", "sys", projection.ThreadView{
			ID: "th-dis", WorkspaceID: "ws1", Title: "Disabled", Kind: "direct", AgentID: "a",
		})
		require.NoError(t, err)

		require.NoError(t, rt.SendMessage(tc, "th-dis", "first", false))
		<-started
		_, err = rt.SendMessageWithID(tc, "th-dis", "queued-after-disable", false, "q-dis")
		require.NoError(t, err)

		// Disable user while turn 1 is running.
		u.Disabled = true
		require.NoError(t, ctrl.UpdateUser(u))
		close(release)

		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(u.ID, "th-dis")
		}, 3*time.Second, 15*time.Millisecond)
		require.EqualValues(t, 1, tr.calls.Load(), "disabled user's queued message must never invoke transport")

		st, err := p.StateFor(u.ID)
		require.NoError(t, err)
		turns, _ := st.ThreadTimeline("th-dis")
		require.Len(t, turns, 4)
		require.Equal(t, "error", turns[3].Status)
		require.Contains(t, turns[3].Content, "disabled")

		// Subsequent sends with the stale tc are also rejected synchronously.
		_, err = rt.SendMessageWithID(tc, "th-dis", "new send", false, "new-dis")
		require.ErrorIs(t, err, tenant.ErrForbidden)
	})
}

// [K-10]: Deleted or unknown workspaces must fail cleanly at dispatch instead of
// silently executing agents or initializing snapshots in the tenant root.
func TestRuntime_RejectsDeletedWorkspaceWithoutFallbackToTenantRoot(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "tenant-root")
	subDir := filepath.Join(rootDir, "project-a")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	ctrl, err := store.NewControlStore(base)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(base)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	ft := newFakeTransport()
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, ft)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: rootDir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws-sub", "", "", "sys", map[string]string{
		"id": "ws-sub", "name": "Project A", "path": subDir,
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws-sub", "th-del", "", "sys", projection.ThreadView{
		ID: "th-del", WorkspaceID: "ws-sub", Title: "Bound Thread", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)

	// Delete the workspace while the thread still references ws-sub.
	_, err = j.Append(tc, journal.EventWorkspaceDeleted, "ws-sub", "", "", "admin", map[string]string{"id": "ws-sub"})
	require.NoError(t, err)

	err = rt.SendMessage(tc, "th-del", "run command", false)
	require.ErrorIs(t, err, policy.ErrNotFound)
	require.Zero(t, ft.calls.Load(), "transport must never be invoked for a deleted workspace")
	_, gitStatErr := os.Stat(filepath.Join(rootDir, ".git"))
	require.True(t, os.IsNotExist(gitStatErr), "tenant root must never have Git initialized as fallback")
	_, snapStatErr := os.Stat(filepath.Join(rootDir, ".im-xiaoming-snapshots"))
	require.True(t, os.IsNotExist(snapStatErr), "tenant root must never have snapshot repo initialized as fallback")

	// Empty workspaceID is still explicitly permitted and resolves to tc.WorkspaceRoot.
	_, err = j.Append(tc, journal.EventThreadCreated, "", "th-empty-ws", "", "sys", projection.ThreadView{
		ID: "th-empty-ws", WorkspaceID: "", Title: "Root Thread", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)
	require.NoError(t, rt.SendMessage(tc, "th-empty-ws", "hello root", false))
	require.Eventually(t, func() bool { return ft.calls.Load() == 1 }, 3*time.Second, 15*time.Millisecond)
}

// [K-12]: SendMessageWithID with interrupt=true must also cancel pending thread approvals.
func TestRuntime_InterruptSendCancelsPendingApprovals(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

	started := make(chan struct{})
	tr := &scriptedRelayTransport{
		handler: func(ctx context.Context, callIdx int, req actor.RunRequest) (string, error) {
			if callIdx == 1 {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "handled interrupt", nil
		},
	}
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-int", "", "sys", projection.ThreadView{
		ID: "th-int", WorkspaceID: "ws1", Title: "Interrupt", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)

	require.NoError(t, rt.SendMessage(tc, "th-int", "first", false))
	<-started

	ch := gate.RegisterApproval("req-wait", tc.UserID, "th-int")
	_, err = rt.SendMessageWithID(tc, "th-int", "override now", true, "int-1")
	require.NoError(t, err)

	select {
	case decision := <-ch:
		require.Equal(t, "", decision, "interrupt send must cancel pending thread approvals")
	case <-time.After(2 * time.Second):
		t.Fatal("pending approval was not cancelled on interrupt send")
	}

	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th-int") && tr.calls.Load() == 2
	}, 3*time.Second, 15*time.Millisecond)
}

type metaResultTransport struct {
	mu      sync.Mutex
	calls   atomic.Int32
	results []*actor.RunResult
}

func (m *metaResultTransport) RunTurn(_ context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	idx := int(m.calls.Add(1)) - 1
	if req.OnEvent != nil {
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "ok"}})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < len(m.results) {
		return m.results[idx], nil
	}
	return &actor.RunResult{StopReason: "end_turn"}, nil
}
func (m *metaResultTransport) CancelThread(int64, string, string) {}
func (m *metaResultTransport) ResetThread(int64, string)          {}
func (m *metaResultTransport) CloseAll()                          {}

// [T-14]: runSingleActor must reconcile usage.Model and EstimateCostUSD against
// the effective "model" ConfigOption reported in res.Meta when present, while
// preserving existing behavior when res.Meta is nil or lacks a model option.
func TestRuntime_ReconcilesUsageModelFromRunResultMeta(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true, DefaultModel: "requested-cheap",
	}))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a-empty", Name: "Agent Empty", Backend: "acp", Command: "/bin/true", Enabled: true, DefaultModel: "",
	}))
	require.NoError(t, ctrl.UpsertPricing(&store.PricingRecord{
		ModelPattern: "requested-cheap",
		InputPerM:    1.0,
		OutputPerM:   1.0,
	}))
	require.NoError(t, ctrl.UpsertPricing(&store.PricingRecord{
		ModelPattern: "actual-pro",
		InputPerM:    10.0,
		OutputPerM:   20.0,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))

	tr := &metaResultTransport{
		results: []*actor.RunResult{
			// 1. Transport confirms effective model "actual-pro" overriding requested "requested-cheap".
			{
				ACPSessionID: "sid-1",
				StopReason:   "end_turn",
				InputTokens:  1_000_000,
				OutputTokens: 500_000,
				CostUSD:      0,
				Meta: &actor.AgentMeta{
					AgentID: "a1",
					ConfigOptions: []actor.ConfigOption{
						{ID: "thought_level", CurrentValue: "high"},
						{ID: "model", CurrentValue: "actual-pro"},
					},
				},
			},
			// 2. Empty requested model reconciled from Meta ConfigOption matched by category.
			{
				ACPSessionID: "sid-2",
				StopReason:   "end_turn",
				InputTokens:  1_000_000,
				OutputTokens: 500_000,
				CostUSD:      0,
				Meta: &actor.AgentMeta{
					AgentID: "a-empty",
					ConfigOptions: []actor.ConfigOption{
						{ID: "llm_model", Category: "model", CurrentValue: "actual-pro"},
					},
				},
			},
			// 3. Meta without a "model" option preserves existing modelName + pricing.
			{
				ACPSessionID: "sid-3",
				StopReason:   "end_turn",
				InputTokens:  1_000_000,
				OutputTokens: 500_000,
				CostUSD:      0,
				Meta: &actor.AgentMeta{
					AgentID: "a1",
					ConfigOptions: []actor.ConfigOption{
						{ID: "thought_level", CurrentValue: "medium"},
					},
				},
			},
			// 4. Nil Meta preserves existing modelName + pricing.
			{
				ACPSessionID: "sid-4",
				StopReason:   "end_turn",
				InputTokens:  1_000_000,
				OutputTokens: 500_000,
				CostUSD:      0,
				Meta:         nil,
			},
		},
	}

	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-1", "", "sys", projection.ThreadView{
		ID: "th-1", WorkspaceID: "ws1", Title: "T1", Kind: "direct", AgentID: "a1", Model: "requested-cheap",
	})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws1", "th-2", "", "sys", projection.ThreadView{
		ID: "th-2", WorkspaceID: "ws1", Title: "T2", Kind: "direct", AgentID: "a-empty", Model: "",
	})
	require.NoError(t, err)

	sendAndWait := func(threadID, msg string, wantCalls int32) {
		require.NoError(t, rt.SendMessage(tc, threadID, msg, false))
		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(tc.UserID, threadID) && tr.calls.Load() == wantCalls
		}, 3*time.Second, 15*time.Millisecond)
	}

	sendAndWait("th-1", "turn 1", 1)
	sendAndWait("th-2", "turn 2", 2)
	sendAndWait("th-1", "turn 3", 3)
	sendAndWait("th-1", "turn 4", 4)

	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	boot := st.Bootstrap()
	require.Len(t, boot.RecentUsage, 4)

	// Case 1: confirmed "actual-pro" ($10*1 + $20*0.5 = $20.0)
	require.Equal(t, "actual-pro", boot.RecentUsage[0].Model)
	require.InDelta(t, 20.0, boot.RecentUsage[0].CostUSD, 1e-6)

	// Case 2: empty requested model reconciled via Category=="model" -> "actual-pro" ($20.0)
	require.Equal(t, "actual-pro", boot.RecentUsage[1].Model)
	require.InDelta(t, 20.0, boot.RecentUsage[1].CostUSD, 1e-6)

	// Case 3: Meta with no model option keeps "requested-cheap" ($1*1 + $1*0.5 = $1.5)
	require.Equal(t, "requested-cheap", boot.RecentUsage[2].Model)
	require.InDelta(t, 1.5, boot.RecentUsage[2].CostUSD, 1e-6)

	// Case 4: nil Meta keeps "requested-cheap" ($1.5)
	require.Equal(t, "requested-cheap", boot.RecentUsage[3].Model)
	require.InDelta(t, 1.5, boot.RecentUsage[3].CostUSD, 1e-6)
}
