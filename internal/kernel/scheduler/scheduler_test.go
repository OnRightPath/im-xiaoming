package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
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

type fakeActorTransport struct {
	mu       sync.Mutex
	reply    string
	calls    int
	lastReq  actor.RunRequest
	blockFor time.Duration
}

func (f *fakeActorTransport) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	f.mu.Lock()
	f.calls++
	f.lastReq = req
	reply := f.reply
	delay := f.blockFor
	f.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if req.OnEvent != nil {
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": reply}})
	}
	return &actor.RunResult{
		ACPSessionID: "sess-1",
		StopReason:   "end_turn",
		InputTokens:  10,
		OutputTokens: 20,
	}, nil
}

func (f *fakeActorTransport) CancelThread(int64, string, string) {}
func (f *fakeActorTransport) ResetThread(int64, string)          {}
func (f *fakeActorTransport) CloseAll()                          {}

func setupTestScheduler(t *testing.T, tr actor.Transport) (*Service, *store.ControlStore, *projection.Engine, *tenant.Context, string) {
	t.Helper()
	dataDir := t.TempDir()
	wsDir := t.TempDir()

	cs, err := store.NewControlStore(dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	u := &store.UserRecord{
		Username:      "tester",
		PasswordHash:  "hash",
		DisplayName:   "Tester",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: wsDir,
		SkillsRoot:    filepath.Join(dataDir, "skills"),
		AllowedAgents: []string{"*"},
		AllowedModels: []string{"*"},
	}
	require.NoError(t, cs.CreateUser(u))
	require.NoError(t, cs.UpsertAgent(&store.AgentRecord{
		ID:            "test-agent",
		Name:          "Test Agent",
		Backend:       "custom",
		Command:       "echo",
		DefaultModel:  "test-model",
		DefaultEffort: "medium",
		Enabled:       true,
	}))

	j := journal.NewEngine(dataDir)
	t.Cleanup(func() { _ = j.Close() })
	proj := projection.NewEngine(j)
	t.Cleanup(proj.Close)
	gate := policy.NewGate(proj)
	sb := sandbox.NewEngine(sandbox.ModeAuto, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, proj, ws, gate, cs, tr)
	t.Cleanup(rt.Close)

	tc := &tenant.Context{
		UserID:        u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		WorkspaceRoot: wsDir,
		SkillsRoot:    u.SkillsRoot,
		RuntimeRoot:   filepath.Join(dataDir, "runtime", u.Username),
		AllowedAgents: []string{"*"},
		AllowedModels: []string{"*"},
	}
	wsID := "ws-main"
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, wsID, "", "", "system", map[string]string{
		"id": wsID, "name": "Main", "path": wsDir,
	})
	require.NoError(t, err)

	svc := NewService(dataDir, cs, j, proj, rt, ws, gate, sb)
	t.Cleanup(svc.Close)
	return svc, cs, proj, tc, wsID
}

func TestSchedulerAgentTurnManualRunCreatesThread(t *testing.T) {
	tr := &fakeActorTransport{reply: "## 学术日报\n- Paper 1: Clean scheduler architecture"}
	svc, _, proj, tc, wsID := setupTestScheduler(t, tr)

	payload, _ := json.Marshal(store.AgentTurnPayload{
		AgentID:     "test-agent",
		Prompt:      "汇总今日论文",
		SessionMode: store.SessionModeNewThread,
		AutoApprove: true,
	})
	job, err := svc.UpsertJob(tc, JobUpsertInput{
		Name:         "学术日报",
		Enabled:      true,
		ScheduleKind: store.ScheduleKindCron,
		CronExpr:     "0 8 * * *",
		Timezone:     "Asia/Shanghai",
		ExecutorKind: store.ExecutorKindAgentTurn,
		WorkspaceID:  wsID,
		Payload:      payload,
	})
	require.NoError(t, err)
	require.NotNil(t, job.NextRunAt)

	runRec, err := svc.TriggerManualRun(tc, job.ID)
	require.NoError(t, err)
	require.NotEmpty(t, runRec.ID)

	require.Eventually(t, func() bool {
		runs, err := svc.ListRuns(tc, job.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].Status == store.RunStatusSucceeded
	}, 5*time.Second, 30*time.Millisecond)

	runs, err := svc.ListRuns(tc, job.ID, 5)
	require.NoError(t, err)
	require.NotEmpty(t, runs[0].ThreadID)
	require.Contains(t, runs[0].OutputSummary, "学术日报")

	st, err := proj.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread(runs[0].ThreadID)
	require.True(t, ok)
	require.Contains(t, th.Title, "[定时] 学术日报")
}

func TestSchedulerShellCommandAndCancel(t *testing.T) {
	tr := &fakeActorTransport{reply: "diag"}
	svc, _, _, tc, wsID := setupTestScheduler(t, tr)

	// Write a test file inside the workspace and verify shell backup script sees it.
	require.NoError(t, os.WriteFile(filepath.Join(tc.WorkspaceRoot, "notes.txt"), []byte("hello-backup"), 0o644))

	payload, _ := json.Marshal(store.CommandPayload{
		Mode:    store.CommandModeShell,
		Command: "cat notes.txt && cp notes.txt notes.bak",
	})
	job, err := svc.UpsertJob(tc, JobUpsertInput{
		Name:         "文件备份",
		Enabled:      true,
		ScheduleKind: store.ScheduleKindInterval,
		IntervalSec:  300,
		Timezone:     "UTC",
		ExecutorKind: store.ExecutorKindCommand,
		WorkspaceID:  wsID,
		Payload:      payload,
	})
	require.NoError(t, err)

	_, err = svc.TriggerManualRun(tc, job.ID)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		runs, err := svc.ListRuns(tc, job.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].Status == store.RunStatusSucceeded
	}, 5*time.Second, 30*time.Millisecond)

	runs, err := svc.ListRuns(tc, job.ID, 5)
	require.NoError(t, err)
	require.NotNil(t, runs[0].ExitCode)
	require.Equal(t, 0, *runs[0].ExitCode)
	require.Contains(t, runs[0].OutputSummary, "hello-backup")
	bak, err := os.ReadFile(filepath.Join(tc.WorkspaceRoot, "notes.bak"))
	require.NoError(t, err)
	require.Equal(t, "hello-backup", string(bak))
}

func TestSchedulerTickDispatchesDueJob(t *testing.T) {
	tr := &fakeActorTransport{reply: "ok"}
	svc, cs, _, tc, wsID := setupTestScheduler(t, tr)

	payload, _ := json.Marshal(store.CommandPayload{
		Mode:    store.CommandModeShell,
		Command: "echo tick-fired",
	})
	job, err := svc.UpsertJob(tc, JobUpsertInput{
		Name:         "Tick Job",
		Enabled:      true,
		ScheduleKind: store.ScheduleKindInterval,
		IntervalSec:  120,
		Timezone:     "UTC",
		ExecutorKind: store.ExecutorKindCommand,
		WorkspaceID:  wsID,
		Payload:      payload,
	})
	require.NoError(t, err)

	// Force next_run_at into the past so Tick claims and dispatches it.
	past := time.Now().UTC().Add(-time.Minute)
	require.NoError(t, cs.UpdateScheduledJobState(job.ID, true, &past))

	dispatched := svc.Tick(time.Now().UTC())
	require.Equal(t, 1, dispatched)

	require.Eventually(t, func() bool {
		runs, err := svc.ListRuns(tc, job.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].Status == store.RunStatusSucceeded
	}, 5*time.Second, 30*time.Millisecond)
}

func TestSchedulerDeniesUnsandboxedNonAdmin(t *testing.T) {
	svc, _, _, tc, wsID := setupTestScheduler(t, &fakeActorTransport{})
	tc.Role = tenant.RoleUser
	svc.sandbox = sandbox.NewEngine(sandbox.ModeDisabled, true)
	job := &store.ScheduledJobRecord{WorkspaceID: wsID, PayloadJSON: json.RawMessage(`{"mode":"shell","command":"echo unexpected"}`)}
	out := svc.executeCommand(context.Background(), tc, job, &activeJobRun{}, time.Now())
	require.Equal(t, store.RunStatusFailed, out.status)
	require.Contains(t, out.errText, "sandbox unavailable")
}

func TestSchedulerCancelsAndForbidsOverlap(t *testing.T) {
	svc, _, _, tc, wsID := setupTestScheduler(t, &fakeActorTransport{})
	job, err := svc.UpsertJob(tc, JobUpsertInput{Name: "cancel", WorkspaceID: wsID, ExecutorKind: "command", ScheduleKind: "interval", IntervalSec: 60, Payload: json.RawMessage(`{"mode":"shell","command":"sleep 30"}`)})
	require.NoError(t, err)
	first, err := svc.TriggerManualRun(tc, job.ID)
	require.NoError(t, err)
	second, err := svc.TriggerManualRun(tc, job.ID)
	require.NoError(t, err)
	require.Equal(t, store.RunStatusSkipped, second.Status)
	other := *tc
	other.UserID++
	require.False(t, svc.CancelRun(&other, first.ID))
	require.True(t, svc.CancelRun(tc, first.ID))
	require.Eventually(t, func() bool {
		run, err := svc.control.GetScheduledRunForUser(tc.UserID, first.ID)
		return err == nil && run.Status == store.RunStatusCancelled
	}, 3*time.Second, 20*time.Millisecond)
	require.Equal(t, store.RunStatusRunning, first.Status)
}

func TestSchedulerRejectsExpiredOneShot(t *testing.T) {
	svc, _, _, tc, _ := setupTestScheduler(t, &fakeActorTransport{})
	_, err := svc.UpsertJob(tc, JobUpsertInput{Name: "missed", Enabled: true, ScheduleKind: "once", RunAt: time.Now().Add(-time.Hour).Format(time.RFC3339)})
	require.ErrorContains(t, err, "future")
}

func TestAgentOutcomeRequiresFinishedWork(t *testing.T) {
	svc, _, _, tc, ws := setupTestScheduler(t, &fakeActorTransport{})
	for _, status := range []string{"paused", "blocked", "limited"} {
		appendEvent := func(kind journal.EventKind, id string, payload any) {
			_, err := svc.journal.Append(tc, kind, ws, status, status+id, "agent", payload)
			require.NoError(t, err)
		}
		appendEvent(journal.EventThreadCreated, "", projection.ThreadView{ID: status, WorkspaceID: ws})
		appendEvent(journal.EventTurnUserMessage, "-user", map[string]string{"content": "start"})
		appendEvent(journal.EventTurnStarted, "-reply", struct{}{})
		appendEvent(journal.EventTurnCompleted, "-reply", map[string]string{"status": status})
		out := svc.collectAgentOutcome(tc.UserID, status, status+"-user")
		require.Equal(t, store.RunStatusFailed, out.status)
		require.Contains(t, out.errText, status)
	}
}

func TestScheduledContextOwnershipAndConfig(t *testing.T) {
	svc, _, _, tc, ws := setupTestScheduler(t, &fakeActorTransport{})
	payload := &store.AgentTurnPayload{SessionMode: store.SessionModeReuse}
	run := func(jobID, model string) string {
		t.Helper()
		id, err := svc.ensureScheduledThread(tc, &store.ScheduledJobRecord{ID: jobID}, payload, ws, "test-agent", model, "medium", store.SessionModeReuse, time.Now())
		require.NoError(t, err)
		return id
	}
	first := run("a", "one")
	require.Equal(t, first, run("a", "one"))
	next := run("a", "two")
	require.NotEqual(t, first, next)
	require.NotEqual(t, next, run("b", "two"))
}
