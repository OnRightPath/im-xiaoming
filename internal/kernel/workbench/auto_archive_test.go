package workbench_test

import (
	"context"
	"encoding/json"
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

func TestAutoArchiveStaleThreads_15DaysThresholdAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	u := &store.UserRecord{
		Username:      "alice",
		PasswordHash:  "x",
		DisplayName:   "Alice",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: dir,
	}
	require.NoError(t, ctrl.CreateUser(u))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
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

	cfg := config.Default()
	require.Equal(t, 15, cfg.ThreadAutoArchiveDays)
	svc := workbench.NewService(cfg, ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{UserID: u.ID, Username: u.Username, Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	ts16DaysAgo := now.Add(-16 * 24 * time.Hour)
	ts14DaysAgo := now.Add(-14 * 24 * time.Hour)
	ts20DaysAgo := now.Add(-20 * 24 * time.Hour)

	_, err = j.AppendBatchForUser(u.ID, []journal.BatchEvent{
		{
			Kind:        journal.EventWorkspaceRegistered,
			WorkspaceID: "ws1",
			ActorID:     "system",
			Payload:     map[string]string{"id": "ws1", "name": "WS1", "path": dir},
			Timestamp:   ts20DaysAgo,
		},
		{
			Kind:        journal.EventThreadCreated,
			WorkspaceID: "ws1",
			ThreadID:    "th-stale",
			ActorID:     "alice",
			Payload: projection.ThreadView{
				ID: "th-stale", WorkspaceID: "ws1", Title: "16天前会话", Kind: "direct", AgentID: "codex",
				CreatedAt: ts16DaysAgo, UpdatedAt: ts16DaysAgo,
			},
			Timestamp: ts16DaysAgo,
		},
		{
			Kind:        journal.EventThreadCreated,
			WorkspaceID: "ws1",
			ThreadID:    "th-recent",
			ActorID:     "alice",
			Payload: projection.ThreadView{
				ID: "th-recent", WorkspaceID: "ws1", Title: "14天前会话", Kind: "direct", AgentID: "codex",
				CreatedAt: ts14DaysAgo, UpdatedAt: ts14DaysAgo,
			},
			Timestamp: ts14DaysAgo,
		},
		{
			Kind:        journal.EventThreadCreated,
			WorkspaceID: "ws1",
			ThreadID:    "th-running",
			ActorID:     "alice",
			Payload: projection.ThreadView{
				ID: "th-running", WorkspaceID: "ws1", Title: "运行中旧会话", Kind: "direct", AgentID: "codex",
				CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo,
			},
			Timestamp: ts20DaysAgo,
		},
		{
			Kind:        journal.EventTurnStarted,
			WorkspaceID: "ws1",
			ThreadID:    "th-running",
			TurnID:      "turn-running-1",
			ActorID:     "codex",
			Payload:     map[string]string{"actorName": "Codex"},
			Timestamp:   ts20DaysAgo,
		},
		{
			Kind:        journal.EventThreadCreated,
			WorkspaceID: "ws1",
			ThreadID:    "th-already",
			ActorID:     "alice",
			Payload: projection.ThreadView{
				ID: "th-already", WorkspaceID: "ws1", Title: "已归档会话", Kind: "direct", AgentID: "codex",
				Archived: true, CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo,
			},
			Timestamp: ts20DaysAgo,
		},
	})
	require.NoError(t, err)

	// Load state before sweep to trigger crash-recovery check for streaming turn?
	// Note: th-running has a streaming turn on cold load which recovery closes; instead verify
	// a live running thread is never auto-archived by marking turn started after state load.
	st, err := p.StateFor(u.ID)
	require.NoError(t, err)
	_, err = j.AppendBatchForUser(u.ID, []journal.BatchEvent{
		{
			Kind:        journal.EventTurnStarted,
			WorkspaceID: "ws1",
			ThreadID:    "th-running",
			TurnID:      "turn-running-live",
			ActorID:     "codex",
			Payload:     map[string]string{"actorName": "Codex"},
			Timestamp:   ts20DaysAgo,
		},
	})
	require.NoError(t, err)

	count, err := svc.AutoArchiveStaleThreadsForUser(u.ID, now)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Stale thread is archived and preserves its original 16-days-ago UpdatedAt.
	thStale, ok := st.GetThread("th-stale")
	require.True(t, ok)
	require.True(t, thStale.Archived)
	require.True(t, thStale.UpdatedAt.Equal(ts16DaysAgo))

	// Recent (14d) thread remains active.
	thRecent, ok := st.GetThread("th-recent")
	require.True(t, ok)
	require.False(t, thRecent.Archived)

	// Running thread is never auto-archived.
	thRunning, ok := st.GetThread("th-running")
	require.True(t, ok)
	require.False(t, thRunning.Archived)

	// Second sweep is strictly idempotent (0 archived, no duplicate events).
	seqBefore, err := j.LatestSeq(u.ID)
	require.NoError(t, err)
	countAgain, err := svc.AutoArchiveStaleThreadsForUser(u.ID, now)
	require.NoError(t, err)
	require.Equal(t, 0, countAgain)
	seqAfter, err := j.LatestSeq(u.ID)
	require.NoError(t, err)
	require.Equal(t, seqBefore, seqAfter)

	// Restoring an archived thread via thread.update refreshes UpdatedAt so it is not immediately re-archived.
	_, err = svc.Dispatch(context.Background(), tc, "thread.update", json.RawMessage(`{"threadId":"th-stale","archived":false}`))
	require.NoError(t, err)
	thStale, _ = st.GetThread("th-stale")
	require.False(t, thStale.Archived)
	require.True(t, thStale.UpdatedAt.After(ts16DaysAgo))

	countAfterRestore, err := svc.AutoArchiveStaleThreadsForUser(u.ID, now)
	require.NoError(t, err)
	require.Equal(t, 0, countAfterRestore)

	// Sending a new message to an archived thread automatically unarchives it.
	require.NoError(t, rt.SendMessage(tc, "th-already", "继续聊聊", false))
	thAlready, _ := st.GetThread("th-already")
	require.False(t, thAlready.Archived)

	// Background sweeper starts and stops cleanly.
	svc.StartAutoArchive(50 * time.Millisecond)
	svc.CloseAutoArchive()
}

// [K-18]: Auto-archive must revalidate inactivity and running state under the per-thread
// lock so a thread that just received a new message stays active, and concurrent sweeps
// never emit duplicate archive events for the same thread.
func TestAutoArchive_SerializesWithSendAndConcurrentSweeps(t *testing.T) {
	t.Run("does_not_archive_thread_activated_after_candidate_selection", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()

		u := &store.UserRecord{
			Username: "alice", PasswordHash: "x", DisplayName: "Alice",
			Role: tenant.RoleAdmin, WorkspaceRoot: dir,
		}
		require.NoError(t, ctrl.CreateUser(u))
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
			ID: "codex", Name: "Codex", Backend: "codex", Command: "/bin/true", Enabled: true,
		}))

		j := journal.NewEngine(dir)
		defer j.Close()

		archived0 := make(chan struct{})
		var notifyOnce sync.Once
		// Non-blocking notification once th-0 commits: proves FindStaleThreads already
		// selected [th-0, th-a, th-b] and released the journal write lock before the
		// sweep blocks on th-a's per-thread lock.
		j.OnAppend(func(_ int64, ev journal.Event) {
			if ev.Kind == journal.EventThreadUpdated && ev.ThreadID == "th-0" && ev.ActorID == "system" {
				notifyOnce.Do(func() { close(archived0) })
			}
		})

		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
		defer rt.Close()

		svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
		tc := &tenant.Context{UserID: u.ID, Username: u.Username, Role: tenant.RoleAdmin, WorkspaceRoot: dir}

		now := time.Now().UTC()
		ts20DaysAgo := now.Add(-20 * 24 * time.Hour)
		_, err = j.AppendBatchForUser(u.ID, []journal.BatchEvent{
			{Kind: journal.EventWorkspaceRegistered, WorkspaceID: "ws1", ActorID: "sys", Payload: map[string]string{"id": "ws1", "name": "W", "path": dir}, Timestamp: ts20DaysAgo},
			{Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "th-0", ActorID: "alice", Payload: projection.ThreadView{ID: "th-0", WorkspaceID: "ws1", Title: "0", Kind: "direct", AgentID: "codex", CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo}, Timestamp: ts20DaysAgo},
			{Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "th-a", ActorID: "alice", Payload: projection.ThreadView{ID: "th-a", WorkspaceID: "ws1", Title: "A", Kind: "direct", AgentID: "codex", CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo}, Timestamp: ts20DaysAgo},
			{Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "th-b", ActorID: "alice", Payload: projection.ThreadView{ID: "th-b", WorkspaceID: "ws1", Title: "B", Kind: "direct", AgentID: "codex", CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo}, Timestamp: ts20DaysAgo},
		})
		require.NoError(t, err)

		// Hold th-a's per-thread lock so the sweep pauses after archiving th-0 and before touching th-b.
		lockHeld := make(chan struct{})
		releaseLockA := make(chan struct{})
		lockDone := make(chan struct{})
		go func() {
			defer close(lockDone)
			_ = rt.WithThreadLock(u.ID, "th-a", func() error {
				close(lockHeld)
				<-releaseLockA
				return nil
			})
		}()
		<-lockHeld

		sweepCount := make(chan int, 1)
		go func() {
			n, sweepErr := svc.AutoArchiveStaleThreadsForUser(u.ID, now)
			require.NoError(t, sweepErr)
			sweepCount <- n
		}()

		<-archived0
		// FindStaleThreads already collected th-b, while the sweep is paused on th-a's lock.
		// Submit a new message to th-b before releasing the sweep!
		require.NoError(t, rt.SendMessage(tc, "th-b", "wake up now", false))
		close(releaseLockA)
		<-lockDone

		require.Equal(t, 2, <-sweepCount, "only th-0 and th-a should be archived; newly active th-b must be skipped")
		require.Eventually(t, func() bool {
			return !rt.IsThreadActive(u.ID, "th-b")
		}, 3*time.Second, 15*time.Millisecond)

		st, err := p.StateFor(u.ID)
		require.NoError(t, err)
		thA, ok := st.GetThread("th-a")
		require.True(t, ok)
		require.True(t, thA.Archived)
		thB, ok := st.GetThread("th-b")
		require.True(t, ok)
		require.False(t, thB.Archived, "newly active thread must NOT be archived by in-flight sweep")
	})

	t.Run("concurrent_sweeps_emit_single_archive_event_per_thread", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()

		j := journal.NewEngine(dir)
		defer j.Close()
		var archiveEvents atomic.Int32
		j.OnAppend(func(_ int64, ev journal.Event) {
			if ev.Kind == journal.EventThreadUpdated && ev.ActorID == "system" {
				archiveEvents.Add(1)
			}
		})
		p := projection.NewEngine(j)
		defer p.Close()
		gate := policy.NewGate(p)
		ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
		rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
		defer rt.Close()

		svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
		now := time.Now().UTC()
		ts20DaysAgo := now.Add(-20 * 24 * time.Hour)
		_, err = j.AppendBatchForUser(1, []journal.BatchEvent{
			{Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "th-1", ActorID: "alice", Payload: projection.ThreadView{ID: "th-1", WorkspaceID: "ws1", Title: "1", Kind: "direct", AgentID: "codex", CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo}, Timestamp: ts20DaysAgo},
			{Kind: journal.EventThreadCreated, WorkspaceID: "ws1", ThreadID: "th-2", ActorID: "alice", Payload: projection.ThreadView{ID: "th-2", WorkspaceID: "ws1", Title: "2", Kind: "direct", AgentID: "codex", CreatedAt: ts20DaysAgo, UpdatedAt: ts20DaysAgo}, Timestamp: ts20DaysAgo},
		})
		require.NoError(t, err)

		const workers = 8
		start := make(chan struct{})
		var totalArchived atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				n, sweepErr := svc.AutoArchiveStaleThreadsForUser(1, now)
				require.NoError(t, sweepErr)
				totalArchived.Add(int32(n))
			}()
		}
		close(start)
		wg.Wait()

		require.EqualValues(t, 2, totalArchived.Load(), "concurrent sweeps must archive each stale thread exactly once")
		require.EqualValues(t, 2, archiveEvents.Load(), "journal must contain exactly one archive event per stale thread")
	})
}
