package actor

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestDequeueRollsBackWhenHistoryWriteFails(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	r := NewRuntime(j, p, nil, nil, nil, nil)
	defer r.Close()

	tc := &tenant.Context{UserID: 1, Username: "user"}
	th := &projection.ThreadView{ID: "thread", WorkspaceID: "ws"}
	_, err := j.Append(tc, journal.EventThreadCreated, th.WorkspaceID, th.ID, "", tc.Username, th)
	require.NoError(t, err)
	_, err = r.enqueue(tc, th, projection.QueueItem{ID: "first", Content: "one"}, false)
	require.NoError(t, err)
	_, err = r.enqueue(tc, th, projection.QueueItem{ID: "urgent", Content: "two"}, true)
	require.NoError(t, err)

	db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER reject_history BEFORE INSERT ON events
        WHEN NEW.kind = 'turn.user_message' BEGIN SELECT RAISE(ABORT, 'history write failed'); END`)
	require.NoError(t, err)
	seq, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)

	_, ok, err := r.dequeue(tc, th.ID)
	require.ErrorContains(t, err, "history write failed")
	require.False(t, ok)
	after, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	require.Equal(t, seq, after, "failed promotion must not record a pop")

	_, err = db.Exec("DROP TRIGGER reject_history")
	require.NoError(t, err)
	for _, want := range []string{"two", "one"} {
		next, ok, err := r.dequeue(tc, th.ID)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, next.Content)
	}
	_, ok, err = r.dequeue(tc, th.ID)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestWorkerWaitsForInFlightEnqueueBeforeRetiring(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	writing, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	// Pause after the enqueue commits but before the projection sees it.
	j.OnAppend(func(_ int64, event journal.Event) {
		if event.Kind == journal.EventTurnQueued {
			close(writing)
			<-resume
		}
	})
	p := projection.NewEngine(j)
	defer p.Close()
	r := NewRuntime(j, p, nil, nil, nil, nil)
	defer r.Close()
	defer release()
	tc := &tenant.Context{UserID: 1, Username: "user"}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": t.TempDir()})
	require.NoError(t, err)
	th := projection.ThreadView{ID: "thread", WorkspaceID: "ws"}
	_, err = j.Append(tc, journal.EventThreadCreated, th.WorkspaceID, th.ID, "", tc.Username, th)
	require.NoError(t, err)
	key := runKey(tc.UserID, th.ID)
	_, cancel := context.WithCancel(r.closeCtx)
	r.active[key] = &activeRun{cancel: cancel}

	sent := make(chan error, 1)
	go func() { sent <- r.SendMessage(tc, th.ID, "follow-up", false) }()
	select {
	case <-writing:
	case <-time.After(time.Second * 3):
		t.Fatal("enqueue did not reach journal")
	}

	claimed := make(chan string, 1)
	go func() {
		_, next := r.nextQueuedPrompt(tc, th.ID)
		claimed <- next.Content
	}()
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		lock := r.queueLocks[key]
		return lock != nil && lock.users == 2
	}, time.Second*3, time.Millisecond)

	release()
	require.NoError(t, <-sent)
	require.Equal(t, "follow-up", <-claimed)
	ctx, _ := r.nextQueuedPrompt(tc, th.ID)
	require.Nil(t, ctx)
	require.Empty(t, r.active)
	require.Empty(t, r.queueLocks)
}

func TestQueuedRetryNeverInterruptsOrResurrects(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	r := NewRuntime(j, p, nil, nil, nil, nil)
	defer r.Close()
	tc := &tenant.Context{UserID: 1, Username: "user"}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
	require.NoError(t, err)
	th := projection.ThreadView{ID: "th", WorkspaceID: "ws"}
	_, err = j.Append(tc, journal.EventThreadCreated, "ws", "th", "", "user", th)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(r.closeCtx)
	defer cancel()
	r.active[runKey(1, "th")] = &activeRun{cancel: cancel}

	first, err := r.SendMessageWithID(tc, "th", "message", false, "id-a")
	require.NoError(t, err)
	require.True(t, first.Queued)
	retry := func(wantQueued bool) {
		t.Helper()
		before, err := j.LatestSeq(1)
		require.NoError(t, err)
		got, err := r.SendMessageWithID(tc, "th", "message", true, "id-a")
		require.NoError(t, err)
		require.True(t, got.Duplicate)
		require.Equal(t, wantQueued, got.Queued)
		after, err := j.LatestSeq(1)
		require.NoError(t, err)
		require.Equal(t, before, after)
		require.NoError(t, ctx.Err())
	}
	retry(true)
	next, ok, err := r.dequeue(tc, th.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "message", next.Content)
	require.Equal(t, "id-a", next.ID)
	retry(false)
	_, err = j.Append(tc, journal.EventTurnDeleted, "ws", "th", "id-a", "user", nil)
	require.NoError(t, err)
	retry(true)
	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th")
	require.Empty(t, turns)
}

type queueTestTransport struct {
	mu        sync.Mutex
	run       func(ctx context.Context, req RunRequest) (*RunResult, error)
	cancels   []string
	executed  []string
	cancelled atomic.Int32
}

func (q *queueTestTransport) RunTurn(ctx context.Context, req RunRequest) (*RunResult, error) {
	q.mu.Lock()
	q.executed = append(q.executed, req.Prompt)
	fn := q.run
	q.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
}
func (q *queueTestTransport) CancelThread(_ int64, threadID, _ string) {
	q.mu.Lock()
	q.cancels = append(q.cancels, threadID)
	q.mu.Unlock()
}
func (q *queueTestTransport) ResetThread(int64, string) {}
func (q *queueTestTransport) CloseAll()                 {}

func (q *queueTestTransport) snapshotExecuted() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, len(q.executed))
	copy(out, q.executed)
	return out
}

func newQueueTestEnv(t testing.TB, tr Transport) (*Runtime, *journal.Engine, *projection.Engine, *tenant.Context, string) {
	t.Helper()
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	t.Cleanup(func() { ctrl.Close() })
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
	}))
	j := journal.NewEngine(dir)
	t.Cleanup(func() { j.Close() })
	p := projection.NewEngine(j)
	t.Cleanup(p.Close)
	gate := policy.NewGate(p)
	r := NewRuntime(j, p, nil, gate, ctrl, tr)
	t.Cleanup(r.Close)

	tc := &tenant.Context{UserID: 1, Username: "user", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws", "th", "", "sys", projection.ThreadView{
		ID: "th", WorkspaceID: "ws", Title: "Queue Test", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)
	return r, j, p, tc, dir
}

// [K-03]: Remove and clear must serialize with dequeue so a successfully removed
// or cleared item can never subsequently enter history or execute.
func TestQueueRemoveAndClearSerializeWithDequeue(t *testing.T) {
	t.Run("remove_races_with_dequeue_barrier", func(t *testing.T) {
		tr := &queueTestTransport{}
		r, _, p, tc, _ := newQueueTestEnv(t, tr)
		key := runKey(tc.UserID, "th")
		_, cancel := context.WithCancel(r.closeCtx)
		r.active[key] = &activeRun{cancel: cancel, agentID: "a1"}

		res, err := r.SendMessageWithID(tc, "th", "item-A", false, "item-a")
		require.NoError(t, err)
		require.True(t, res.Queued)

		selected := make(chan struct{})
		release := make(chan struct{})
		r.beforeDequeueCommit = func(threadID, itemID string) {
			if threadID == "th" && itemID == "item-a" {
				close(selected)
				<-release
			}
		}

		// Start dequeue; pause right after queue selection while holding lockThreadQueue.
		nextCh := make(chan queuedTurn, 1)
		go func() {
			_, next := r.nextQueuedPrompt(tc, "th")
			nextCh <- next
		}()
		<-selected

		// Concurrent remove must block until dequeue finishes, then report removed=false (noop).
		remDone := make(chan bool, 1)
		go func() {
			_, removed, err := r.RemoveQueuedMessage(tc, "th", "item-a")
			require.NoError(t, err)
			remDone <- removed
		}()
		require.Eventually(t, func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			lock := r.queueLocks[key]
			return lock != nil && lock.users == 2
		}, 2*time.Second, time.Millisecond)

		close(release)
		got := <-nextCh
		require.Equal(t, "item-a", got.ID)
		require.False(t, <-remDone, "item already selected for promotion must not report removed=true")

		// Conversely, when remove wins the lock first, dequeue must NOT promote or execute it.
		r.beforeDequeueCommit = nil
		resB, err := r.SendMessageWithID(tc, "th", "item-B", false, "item-b")
		require.NoError(t, err)
		require.True(t, resB.Queued)
		_, removed, err := r.RemoveQueuedMessage(tc, "th", "item-b")
		require.NoError(t, err)
		require.True(t, removed)

		ctx, next := r.nextQueuedPrompt(tc, "th")
		require.Nil(t, ctx)
		require.Empty(t, next.ID)

		st, err := p.StateFor(tc.UserID)
		require.NoError(t, err)
		turns, _ := st.ThreadTimeline("th")
		require.Len(t, turns, 1)
		require.Equal(t, "item-a", turns[0].ID)
	})

	t.Run("clear_prevents_queued_execution_under_concurrency", func(t *testing.T) {
		aStarted := make(chan struct{})
		releaseA := make(chan struct{})
		tr := &queueTestTransport{
			run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
				if strings.Contains(req.Prompt, "turn-A") {
					close(aStarted)
					<-releaseA
				}
				return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
			},
		}
		r, _, p, tc, _ := newQueueTestEnv(t, tr)
		require.NoError(t, r.SendMessage(tc, "th", "turn-A", false))
		<-aStarted

		resB, err := r.SendMessageWithID(tc, "th", "turn-B", false, "turn-b")
		require.NoError(t, err)
		require.True(t, resB.Queued)

		_, cleared, err := r.ClearQueuedMessages(tc, "th")
		require.NoError(t, err)
		require.Equal(t, 1, cleared)
		close(releaseA)

		st, err := p.StateFor(tc.UserID)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th")
		}, 3*time.Second, 10*time.Millisecond)
		turns, _ := st.ThreadTimeline("th")
		for _, turn := range turns {
			require.NotEqual(t, "turn-b", turn.ID, "cleared item must never enter history")
		}
		executed := tr.snapshotExecuted()
		require.Len(t, executed, 1)
		require.Contains(t, executed[0], "turn-A")
	})
}

// [K-04]: Queue prioritization must capture the outgoing activeRun identity under
// the queue lock and never cancel a newly promoted message.
func TestQueuePrioritizeNeverCancelsNewlyPromotedMessage(t *testing.T) {
	t.Run("prioritize_with_interrupt_cancels_A_and_runs_B_uncancelled", func(t *testing.T) {
		aStarted := make(chan struct{})
		var aCancelled atomic.Bool
		var bCancelled atomic.Bool
		var bRuns atomic.Int32
		tr := &queueTestTransport{
			run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
				if strings.Contains(req.Prompt, "msg-A") && !strings.Contains(req.Prompt, "msg-B") {
					close(aStarted)
					<-ctx.Done()
					aCancelled.Store(true)
					return nil, ctx.Err()
				}
				if strings.Contains(req.Prompt, "msg-B") {
					bRuns.Add(1)
					select {
					case <-ctx.Done():
						bCancelled.Store(true)
						return nil, ctx.Err()
					case <-time.After(30 * time.Millisecond):
					}
				}
				return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
			},
		}
		r, _, _, tc, _ := newQueueTestEnv(t, tr)
		require.NoError(t, r.SendMessage(tc, "th", "msg-A", false))
		<-aStarted
		_, err := r.SendMessageWithID(tc, "th", "msg-B", false, "id-b")
		require.NoError(t, err)

		_, noop, err := r.PrioritizeQueuedMessage(tc, "th", "id-b", true)
		require.NoError(t, err)
		require.False(t, noop)

		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th")
		}, 3*time.Second, 10*time.Millisecond)
		require.True(t, aCancelled.Load(), "outgoing turn A should be cancelled")
		require.EqualValues(t, 1, bRuns.Load(), "prioritized turn B must run exactly once")
		require.False(t, bCancelled.Load(), "prioritized turn B must remain uncancelled")
	})

	t.Run("race_A_completing_at_prioritize_boundary_never_cancels_B", func(t *testing.T) {
		for iter := 0; iter < 15; iter++ {
			aStarted := make(chan struct{})
			releaseA := make(chan struct{})
			var bCancelled atomic.Bool
			var bRuns atomic.Int32
			tr := &queueTestTransport{
				run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
					if strings.Contains(req.Prompt, "msg-A") && !strings.Contains(req.Prompt, "msg-B") {
						close(aStarted)
						select {
						case <-releaseA:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
						return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
					}
					if strings.Contains(req.Prompt, "msg-B") {
						bRuns.Add(1)
						select {
						case <-ctx.Done():
							bCancelled.Store(true)
							return nil, ctx.Err()
						case <-time.After(15 * time.Millisecond):
						}
					}
					return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
				},
			}
			r, _, _, tc, _ := newQueueTestEnv(t, tr)
			require.NoError(t, r.SendMessage(tc, "th", "msg-A", false))
			<-aStarted
			_, err := r.SendMessageWithID(tc, "th", "msg-B", false, "id-b")
			require.NoError(t, err)

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				close(releaseA)
			}()
			go func() {
				defer wg.Done()
				_, _, err := r.PrioritizeQueuedMessage(tc, "th", "id-b", true)
				require.NoError(t, err)
			}()
			wg.Wait()

			require.Eventually(t, func() bool {
				return !r.IsThreadActive(tc.UserID, "th")
			}, 3*time.Second, 5*time.Millisecond)
			require.EqualValues(t, 1, bRuns.Load(), "iter %d: B must execute exactly once", iter)
			require.False(t, bCancelled.Load(), "iter %d: newly promoted B must NEVER be cancelled", iter)
		}
	})

	t.Run("stale_activeRun_target_does_not_cancel_promoted_run", func(t *testing.T) {
		tr := &queueTestTransport{}
		r, _, _, tc, _ := newQueueTestEnv(t, tr)
		key := runKey(tc.UserID, "th")
		_, cancelA := context.WithCancel(r.closeCtx)
		runA := &activeRun{cancel: cancelA, agentID: "a1"}
		r.active[key] = runA

		_, err := r.SendMessageWithID(tc, "th", "msg-B", false, "id-b")
		require.NoError(t, err)

		ctxB, next := r.nextQueuedPrompt(tc, "th")
		require.NotNil(t, ctxB)
		require.Equal(t, "id-b", next.ID)

		// Attempting to cancel using A's captured *activeRun pointer must NOT cancel B.
		r.cancelRunIfActive(tc.UserID, "th", runA)
		require.NoError(t, ctxB.Err(), "newly promoted B must not be cancelled by stale runA pointer")

		ctxDone, _ := r.nextQueuedPrompt(tc, "th")
		require.Nil(t, ctxDone)
	})
}

func TestPrioritizeResumesIdleQueueInOrder(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			transport := &queueTestTransport{}
			engine, log, projectionEngine, user, _ := newQueueTestEnv(t, transport)
			for _, id := range []string{"first", "second"} {
				_, err := log.Append(user, journal.EventTurnQueued, "ws", "th", "", user.Username, projection.QueueItem{
					ID: id, Content: id, IsolatedTargets: []string{},
				})
				require.NoError(t, err)
			}
			_, noop, err := engine.PrioritizeQueuedMessage(user, "th", "second", interrupt)
			require.NoError(t, err)
			require.False(t, noop)
			require.Eventually(t, func() bool {
				return !engine.IsThreadActive(user.UserID, "th")
			}, 3*time.Second, 10*time.Millisecond)
			require.Len(t, transport.snapshotExecuted(), 2)
			state, err := projectionEngine.StateFor(user.UserID)
			require.NoError(t, err)
			turns, _ := state.ThreadTimeline("th")
			require.Len(t, turns, 4)
			require.Equal(t, "second", turns[0].ID)
			require.Equal(t, "first", turns[2].ID)
		})
	}
}

// [K-05]: Transient dequeue failure retries through runThreadLoop and recovers
// without a new submission; persisted stranded queues also recover cleanly across restart.
func TestDequeueTransientFailureRetriesAndRecoversAcrossRestart(t *testing.T) {
	t.Run("transient_trigger_recovers_in_runThreadLoop", func(t *testing.T) {
		aStarted := make(chan struct{})
		releaseA := make(chan struct{})
		tr := &queueTestTransport{
			run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
				if strings.Contains(req.Prompt, "first") && !strings.Contains(req.Prompt, "second") {
					close(aStarted)
					<-releaseA
				}
				return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
			},
		}
		r, _, p, tc, dir := newQueueTestEnv(t, tr)
		r.dequeueRetryBase = 15 * time.Millisecond
		r.dequeueMaxRetries = 6

		require.NoError(t, r.SendMessage(tc, "th", "first", false))
		<-aStarted
		res, err := r.SendMessageWithID(tc, "th", "second", false, "q-2")
		require.NoError(t, err)
		require.True(t, res.Queued)

		db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
		require.NoError(t, err)
		defer db.Close()
		_, err = db.Exec(`CREATE TRIGGER reject_history BEFORE INSERT ON events
			WHEN NEW.kind = 'turn.user_message' BEGIN SELECT RAISE(ABORT, 'transient lock'); END`)
		require.NoError(t, err)

		close(releaseA)
		// Wait long enough for at least one failed dequeue attempt before clearing the fault.
		time.Sleep(45 * time.Millisecond)
		require.True(t, r.IsThreadActive(tc.UserID, "th"), "worker must remain active during transient retry backoff")

		_, err = db.Exec(`DROP TRIGGER reject_history`)
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th") && len(tr.snapshotExecuted()) == 2
		}, 3*time.Second, 15*time.Millisecond)
		executed := tr.snapshotExecuted()
		require.Len(t, executed, 2)
		require.Contains(t, executed[0], "first")
		require.Contains(t, executed[1], "second")

		st, err := p.StateFor(tc.UserID)
		require.NoError(t, err)
		th, ok := st.GetThread("th")
		require.True(t, ok)
		require.Empty(t, th.Queue)
	})

	t.Run("restart_recovery_resumes_unpromoted_queue_without_rerunning_started_turns", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		defer ctrl.Close()
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
			ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
		}))

		tc := &tenant.Context{UserID: 1, Username: "user", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

		// Persist: workspace, thread, an already-started streaming turn (crash victim), AND an unpromoted queued item.
		j1 := journal.NewEngine(dir)
		_, err = j1.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventThreadCreated, "ws", "th", "", "sys", projection.ThreadView{
			ID: "th", WorkspaceID: "ws", Title: "Restart", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventTurnUserMessage, "ws", "th", "u-started", "user", map[string]string{"content": "already-started"})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventTurnStarted, "ws", "th", "a-started", "a1", map[string]string{"actorName": "Agent 1"})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventTurnQueued, "ws", "th", "", "user", map[string]string{"id": "q-pending", "content": "queued-before-crash"})
		require.NoError(t, err)
		require.NoError(t, j1.Close())

		// Reconstruct engines from disk (simulating process restart).
		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)
		defer p2.Close()
		tr := &queueTestTransport{}
		r2 := NewRuntime(j2, p2, nil, policy.NewGate(p2), ctrl, tr)
		defer r2.Close()

		resumed, err := r2.ResumeQueuedThreads(tc)
		require.NoError(t, err)
		require.Equal(t, 1, resumed)

		require.Eventually(t, func() bool {
			return !r2.IsThreadActive(tc.UserID, "th") && len(tr.snapshotExecuted()) == 1
		}, 3*time.Second, 15*time.Millisecond)
		// Only the unpromoted queued item runs; already-started turn is NEVER re-executed!
		executed := tr.snapshotExecuted()
		require.Len(t, executed, 1)
		require.Contains(t, executed[0], "queued-before-crash")

		st, err := p2.StateFor(tc.UserID)
		require.NoError(t, err)
		turns, _ := st.ThreadTimeline("th")
		require.Len(t, turns, 4) // u-started, a-started (recovered cancelled), q-pending, new assistant reply
		require.Equal(t, "cancelled", turns[1].Status)
		require.Equal(t, "q-pending", turns[2].ID)
		require.Equal(t, "done", turns[3].Status)
	})

	t.Run("stranded_queue_kicks_on_duplicate_retry_and_preserves_fifo_on_new_send", func(t *testing.T) {
		tr := &queueTestTransport{}
		r, j, _, tc, _ := newQueueTestEnv(t, tr)

		// Simulate a persisted stranded item with no active worker.
		_, err := j.Append(tc, journal.EventTurnQueued, "ws", "th", "", "user", map[string]string{"id": "stranded-1", "content": "older-stranded"})
		require.NoError(t, err)

		// A new distinct submission must NOT overtake older-stranded.
		res, err := r.SendMessageWithID(tc, "th", "newer-msg", false, "new-2")
		require.NoError(t, err)
		require.True(t, res.Queued)

		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th") && len(tr.snapshotExecuted()) == 2
		}, 3*time.Second, 15*time.Millisecond)
		exec2 := tr.snapshotExecuted()
		require.Len(t, exec2, 2)
		require.Contains(t, exec2[0], "older-stranded")
		require.Contains(t, exec2[1], "newer-msg")

		// Also verify retrying a stranded duplicate kicks the worker.
		_, err = j.Append(tc, journal.EventTurnQueued, "ws", "th", "", "user", map[string]string{"id": "stranded-dup", "content": "retry-kicks"})
		require.NoError(t, err)
		dupRes, err := r.SendMessageWithID(tc, "th", "retry-kicks", false, "stranded-dup")
		require.NoError(t, err)
		require.True(t, dupRes.Duplicate)
		require.True(t, dupRes.Queued)
		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th") && len(tr.snapshotExecuted()) == 3
		}, 3*time.Second, 15*time.Millisecond)
		exec3 := tr.snapshotExecuted()
		require.Len(t, exec3, 3)
		require.Contains(t, exec3[2], "retry-kicks")
	})
}

// [K-09]: Outgoing turn paused right before session persistence must NEVER restore
// an ACP session cleared by ResetThread / workspace switch / turn deletion.
func TestResetThreadSessionGenPreventsStaleSessionRestore(t *testing.T) {
	tr := &queueTestTransport{
		run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
			return &RunResult{ACPSessionID: "sid-stale-wsA", StopReason: "end_turn"}, nil
		},
	}
	r, j, p, tc, dir := newQueueTestEnv(t, tr)

	beforePersist := make(chan struct{})
	releasePersist := make(chan struct{})
	r.beforePersistSession = func(threadID, agentID string) {
		if threadID == "th" && agentID == "a1" {
			close(beforePersist)
			<-releasePersist
		}
	}

	require.NoError(t, r.SendMessage(tc, "th", "hello wsA", false))
	<-beforePersist

	// Register workspace B and perform ResetThreadAndRun (same atomic contract as workspace switch / turn delete).
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws-b", "", "", "sys", map[string]string{"id": "ws-b", "name": "B", "path": dir})
	require.NoError(t, err)
	err = r.ResetThreadAndRun(tc, "th", func() error {
		_, appendErr := j.Append(tc, journal.EventThreadUpdated, "", "th", "", tc.Username, map[string]any{
			"workspaceId":  "ws-b",
			"acpSessionId": "",
			"acpSessions":  map[string]string{},
		})
		return appendErr
	})
	require.NoError(t, err)

	// Release the outgoing turn to run its session-persistence step.
	close(releasePersist)

	require.Eventually(t, func() bool {
		return !r.IsThreadActive(tc.UserID, "th")
	}, 3*time.Second, 10*time.Millisecond)

	// Live projection must NOT have the stale session.
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th")
	require.True(t, ok)
	require.Equal(t, "ws-b", th.WorkspaceID)
	require.Empty(t, th.ACPSessionID)
	require.Empty(t, th.SessionIDFor("a1"))

	// Fresh replay from journal must ALSO keep the session cleared.
	pReplay := projection.NewEngine(j)
	defer pReplay.Close()
	stReplay, err := pReplay.StateFor(tc.UserID)
	require.NoError(t, err)
	thReplay, ok := stReplay.GetThread("th")
	require.True(t, ok)
	require.Equal(t, "ws-b", thReplay.WorkspaceID)
	require.Empty(t, thReplay.ACPSessionID)
	require.Empty(t, thReplay.SessionIDFor("a1"))
}

// [K-06]: Process reconstruction immediately after immediate acceptance (SendMessageWithID)
// and after queue promotion (dequeue) must surface a durable interrupted assistant turn,
// preserve duplicate clientId idempotency, never auto-rerun already-accepted/started turns,
// and never misfire on normal completed turns.
func TestCrashBetweenMessageAcceptanceAndAssistantStartRecovery(t *testing.T) {
	setupDiskEnv := func(t *testing.T, dir string) (*store.ControlStore, *tenant.Context) {
		t.Helper()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ctrl.Close() })
		require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
			ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", Enabled: true,
		}))
		tc := &tenant.Context{UserID: 1, Username: "user", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
		return ctrl, tc
	}

	t.Run("immediate_send_crash_before_turn_started", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, tc := setupDiskEnv(t, dir)

		j1 := journal.NewEngine(dir)
		p1 := projection.NewEngine(j1)
		tr1 := &queueTestTransport{}
		r1 := NewRuntime(j1, p1, nil, policy.NewGate(p1), ctrl, tr1)

		_, err := j1.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventThreadCreated, "ws", "th", "", "sys", projection.ThreadView{
			ID: "th", WorkspaceID: "ws", Title: "Immediate Crash", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)

		enteredPrompt := make(chan struct{})
		r1.beforeRunPrompt = func(threadID, userTurnID string) {
			if threadID == "th" && userTurnID == "cid-imm-1" {
				close(enteredPrompt)
				<-r1.closeCtx.Done()
			}
		}

		res, err := r1.SendMessageWithID(tc, "th", "run after crash", false, "cid-imm-1")
		require.NoError(t, err)
		require.False(t, res.Queued)
		require.Equal(t, "cid-imm-1", res.TurnID)
		<-enteredPrompt

		// Simulate sudden process crash before turn.started is ever written.
		r1.Close()
		p1.Close()
		require.NoError(t, j1.Close())
		require.Empty(t, tr1.snapshotExecuted(), "transport must not have started before simulated crash")

		// Reconstruct runtime after restart.
		j2 := journal.NewEngine(dir)
		p2 := projection.NewEngine(j2)
		tr2 := &queueTestTransport{}
		r2 := NewRuntime(j2, p2, nil, policy.NewGate(p2), ctrl, tr2)

		// Retrying the same clientId must return duplicate=true (no auto-rerun) AND trigger recovery.
		retryRes, err := r2.SendMessageWithID(tc, "th", "run after crash", false, "cid-imm-1")
		require.NoError(t, err)
		require.True(t, retryRes.Duplicate)
		require.False(t, retryRes.Queued)
		require.Equal(t, "cid-imm-1", retryRes.TurnID)
		require.Empty(t, tr2.snapshotExecuted(), "retrying recovered message must never auto-rerun transport")

		st2, err := p2.StateFor(tc.UserID)
		require.NoError(t, err)
		turns, _ := st2.ThreadTimeline("th")
		require.Len(t, turns, 2)
		require.Equal(t, "cid-imm-1", turns[0].ID)
		require.Equal(t, "user", turns[0].Role)
		require.Equal(t, "assistant", turns[1].Role)
		require.Equal(t, "a1", turns[1].ActorID)
		require.Equal(t, "interrupted", turns[1].Status)
		require.Contains(t, turns[1].Content, "服务重启前该消息尚未启动代理执行")

		r2.Close()
		p2.Close()
		require.NoError(t, j2.Close())

		// Second restart must remain idempotent with no duplicate interruption record.
		j3 := journal.NewEngine(dir)
		defer j3.Close()
		p3 := projection.NewEngine(j3)
		defer p3.Close()
		st3, err := p3.StateFor(tc.UserID)
		require.NoError(t, err)
		turns3, _ := st3.ThreadTimeline("th")
		require.Len(t, turns3, 2)
		require.Equal(t, turns[1].ID, turns3[1].ID)
	})

	t.Run("queue_promotion_crash_before_turn_started", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, tc := setupDiskEnv(t, dir)

		j1 := journal.NewEngine(dir)
		p1 := projection.NewEngine(j1)
		turn1Started := make(chan struct{})
		releaseTurn1 := make(chan struct{})
		tr1 := &queueTestTransport{
			run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
				if strings.Contains(req.Prompt, "first-msg") {
					close(turn1Started)
					<-releaseTurn1
				}
				return &RunResult{ACPSessionID: "sid-1", StopReason: "end_turn"}, nil
			},
		}
		r1 := NewRuntime(j1, p1, nil, policy.NewGate(p1), ctrl, tr1)

		_, err := j1.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventThreadCreated, "ws", "th", "", "sys", projection.ThreadView{
			ID: "th", WorkspaceID: "ws", Title: "Queue Promotion Crash", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)

		promotedQ2 := make(chan struct{})
		r1.beforeRunPrompt = func(threadID, userTurnID string) {
			if threadID == "th" && userTurnID == "cid-q2" {
				close(promotedQ2)
				<-r1.closeCtx.Done()
			}
		}

		_, err = r1.SendMessageWithID(tc, "th", "first-msg", false, "cid-q1")
		require.NoError(t, err)
		<-turn1Started

		res2, err := r1.SendMessageWithID(tc, "th", "promoted-crash-msg", false, "cid-q2")
		require.NoError(t, err)
		require.True(t, res2.Queued)
		res3, err := r1.SendMessageWithID(tc, "th", "still-queued-msg", false, "cid-q3")
		require.NoError(t, err)
		require.True(t, res3.Queued)

		// Release turn 1 so worker pops q2 into history (awaitingStart: true) and pauses before turn.started.
		close(releaseTurn1)
		<-promotedQ2

		r1.Close()
		p1.Close()
		require.NoError(t, j1.Close())
		require.Len(t, tr1.snapshotExecuted(), 1, "only first-msg should have executed before crash")

		// Reconstruct engines from disk.
		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)
		defer p2.Close()
		tr2 := &queueTestTransport{}
		r2 := NewRuntime(j2, p2, nil, policy.NewGate(p2), ctrl, tr2)
		defer r2.Close()

		st2, err := p2.StateFor(tc.UserID)
		require.NoError(t, err)
		turnsBeforeResume, _ := st2.ThreadTimeline("th")
		// Expected: u1, a1 (done), q2 (promoted user), recovery interrupted assistant for q2.
		require.Len(t, turnsBeforeResume, 4)
		require.Equal(t, "done", turnsBeforeResume[1].Status)
		require.Equal(t, "cid-q2", turnsBeforeResume[2].ID)
		require.Equal(t, "interrupted", turnsBeforeResume[3].Status)
		require.Contains(t, turnsBeforeResume[3].Content, "服务重启前该消息尚未启动代理执行")

		// Retrying q2 returns duplicate=true and never re-executes it.
		dupQ2, err := r2.SendMessageWithID(tc, "th", "promoted-crash-msg", false, "cid-q2")
		require.NoError(t, err)
		require.True(t, dupQ2.Duplicate)
		require.Empty(t, tr2.snapshotExecuted())

		// Unpromoted q3 still drains cleanly via ResumeQueuedThreads without rerunning q2.
		resumed, err := r2.ResumeQueuedThreads(tc)
		require.NoError(t, err)
		require.Equal(t, 1, resumed)
		require.Eventually(t, func() bool {
			return !r2.IsThreadActive(tc.UserID, "th") && len(tr2.snapshotExecuted()) == 1
		}, 3*time.Second, 15*time.Millisecond)
		exec2 := tr2.snapshotExecuted()
		require.Len(t, exec2, 1)
		require.Contains(t, exec2[0], "still-queued-msg")

		turnsAfterResume, _ := st2.ThreadTimeline("th")
		require.Len(t, turnsAfterResume, 6)
		require.Equal(t, "cid-q3", turnsAfterResume[4].ID)
		require.Equal(t, "done", turnsAfterResume[5].Status)
	})

	t.Run("normal_completed_turn_has_no_false_recovery_after_restart", func(t *testing.T) {
		dir := t.TempDir()
		ctrl, tc := setupDiskEnv(t, dir)

		j1 := journal.NewEngine(dir)
		p1 := projection.NewEngine(j1)
		tr1 := &queueTestTransport{}
		r1 := NewRuntime(j1, p1, nil, policy.NewGate(p1), ctrl, tr1)

		_, err := j1.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
		require.NoError(t, err)
		_, err = j1.Append(tc, journal.EventThreadCreated, "ws", "th", "", "sys", projection.ThreadView{
			ID: "th", WorkspaceID: "ws", Title: "Normal", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)

		_, err = r1.SendMessageWithID(tc, "th", "normal message", false, "cid-ok")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return !r1.IsThreadActive(tc.UserID, "th") && len(tr1.snapshotExecuted()) == 1
		}, 3*time.Second, 15*time.Millisecond)

		r1.Close()
		p1.Close()
		require.NoError(t, j1.Close())

		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)
		defer p2.Close()
		st2, err := p2.StateFor(tc.UserID)
		require.NoError(t, err)
		turns, _ := st2.ThreadTimeline("th")
		require.Len(t, turns, 2, "normal completed exchange must never receive a recovery interruption turn")
		require.Equal(t, "done", turns[1].Status)
	})
}

type blockedCancelTransport struct {
	queueTestTransport
	entered, release chan struct{}
}

func (tr *blockedCancelTransport) CancelThread(_ int64, _, _ string) {
	close(tr.entered)
	<-tr.release
}

func TestCancelSerializesTransportWithQueuePromotion(t *testing.T) {
	tr := &blockedCancelTransport{entered: make(chan struct{}), release: make(chan struct{})}
	r, _, _, tc, _ := newQueueTestEnv(t, tr)
	release := sync.OnceFunc(func() { close(tr.release) })
	defer release()
	key := runKey(tc.UserID, "th")
	ctx, cancel := context.WithCancel(r.closeCtx)
	defer cancel()
	r.active[key] = &activeRun{cancel: cancel, agentID: "a1"}
	done := make(chan struct{})
	go func() { r.Cancel(tc, "th"); close(done) }()
	select {
	case <-tr.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("transport did not receive cancellation")
	}
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	// Use the same lock as dequeue so we can detect an early promotion
	// without depending on the scheduler or a sleep.
	promoted := make(chan struct{})
	go func() { unlock := r.lockThreadQueue(key); close(promoted); unlock() }()
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		select {
		case <-promoted:
			return true
		default:
		}
		lock := r.queueLocks[key]
		return lock != nil && lock.users == 2
	}, 3*time.Second, time.Millisecond)
	select {
	case <-promoted:
		t.Fatal("queue was unlocked during transport cancellation")
	default:
	}
	release()
	<-done
	<-promoted
}

func TestFailedSessionWriteLeavesGuidesUnsent(t *testing.T) {
	var calls []string
	tr := &queueTestTransport{run: func(_ context.Context, req RunRequest) (*RunResult, error) {
		calls = append(calls, req.Agent.ID)
		if req.Agent.ID == "a1" {
			req.OnEvent(StreamEvent{Type: "text_delta", Data: map[string]string{"text": "@peer review"}})
		}
		return &RunResult{ACPSessionID: "new", StopReason: "end_turn", InputTokens: 10}, nil
	}}
	r, j, p, tc, dir := newQueueTestEnv(t, tr)
	require.NoError(t, r.control.UpsertAgent(&store.AgentRecord{ID: "peer", Name: "Peer", Backend: "acp", Command: "/bin/true", Enabled: true}))
	send := func(id string) {
		_, err := j.Append(tc, journal.EventTurnUserMessage, "ws", "th", id, tc.Username, map[string]string{"content": "start"})
		require.NoError(t, err)
		r.runThreadPrompt(context.Background(), tc, "th", projection.QueueItem{IsolatedTargets: []string{}, ID: id, Content: "start"})
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER reject_session BEFORE INSERT ON events
		WHEN NEW.kind='thread.updated' BEGIN SELECT RAISE(ABORT,'session unavailable'); END`)
	require.NoError(t, err)
	save := func() bool { return r.persistSessionIfCurrent(tc, "ws", "th", "a1", "new", 0, true, "sig") }
	require.False(t, save())
	send("first")
	require.Equal(t, []string{"a1"}, calls)
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	require.EqualValues(t, 1, st.UsageSummary().TurnsTotal)
	require.Empty(t, r.sentCollabGuideSignature(tc.UserID, "th", "a1"))
	_, err = db.Exec("DROP TRIGGER reject_session")
	require.NoError(t, err)
	require.True(t, save())
	require.Equal(t, "sig", r.sentCollabGuideSignature(tc.UserID, "th", "a1"))
	send("second")
	require.Equal(t, []string{"a1", "a1", "peer"}, calls)
	th, ok := st.GetThread("th")
	require.True(t, ok)
	require.Equal(t, "new", th.ACPSessions["a1"])
}

func TestRuntime_PrunesSessionGenAndAutoTitleState(t *testing.T) {
	t.Run("idle_reset_leaves_no_map_entries", func(t *testing.T) {
		r, _, _, tc, _ := newQueueTestEnv(t, &queueTestTransport{})
		key := runKey(tc.UserID, "th-idle")
		r.mu.Lock()
		r.autoTitleFailures[key] = autoTitleFailure{agentID: "a1", count: 2}
		r.mu.Unlock()

		r.ResetThread(tc, "th-idle")

		r.mu.Lock()
		defer r.mu.Unlock()
		require.NotContains(t, r.sessionGen, key)
		require.NotContains(t, r.autoTitleFailures, key)
	})

	t.Run("active_reset_prunes_sessionGen_after_turn_retires", func(t *testing.T) {
		inTurn := make(chan struct{})
		releaseTurn := make(chan struct{})
		tr := &queueTestTransport{
			run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
				close(inTurn)
				<-releaseTurn
				return &RunResult{ACPSessionID: "stale", StopReason: "end_turn"}, nil
			},
		}
		r, j, _, tc, _ := newQueueTestEnv(t, tr)
		_, err := j.Append(tc, journal.EventThreadCreated, "ws", "th-active", "", "sys", projection.ThreadView{
			ID: "th-active", WorkspaceID: "ws", Title: "新对话", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)
		key := runKey(tc.UserID, "th-active")

		require.NoError(t, r.SendMessage(tc, "th-active", "inspect server logs", false))
		<-inTurn

		r.mu.Lock()
		r.autoTitleFailures[key] = autoTitleFailure{agentID: "a1", count: 1}
		r.mu.Unlock()

		r.ResetThread(tc, "th-active")
		r.mu.Lock()
		gen := r.sessionGen[key]
		_, hasFailure := r.autoTitleFailures[key]
		r.mu.Unlock()
		require.EqualValues(t, 1, gen, "active reset must bump sessionGen while turn is in-flight")
		require.False(t, hasFailure, "reset must clear autoTitleFailures immediately")

		close(releaseTurn)
		require.Eventually(t, func() bool {
			return !r.IsThreadActive(tc.UserID, "th-active")
		}, 3*time.Second, 10*time.Millisecond)

		r.mu.Lock()
		defer r.mu.Unlock()
		require.NotContains(t, r.sessionGen, key, "retiring active worker must prune sessionGen")
		require.NotContains(t, r.autoTitleInFlight, key)
	})

	t.Run("failed_and_cancelled_turns_keep_durable_fallback_without_leaking_runtime_maps", func(t *testing.T) {
		for _, tcCase := range []struct {
			name string
			run  func(context.Context, RunRequest) (*RunResult, error)
		}{
			{
				name: "error",
				run: func(context.Context, RunRequest) (*RunResult, error) {
					return nil, fmt.Errorf("transport failure")
				},
			},
			{
				name: "cancelled",
				run: func(context.Context, RunRequest) (*RunResult, error) {
					return &RunResult{StopReason: "cancelled"}, nil
				},
			},
		} {
			t.Run(tcCase.name, func(t *testing.T) {
				r, j, p, tc, _ := newQueueTestEnv(t, &queueTestTransport{run: tcCase.run})
				tid := "th-" + tcCase.name
				_, err := j.Append(tc, journal.EventThreadCreated, "ws", tid, "", "sys", projection.ThreadView{
					ID: tid, WorkspaceID: "ws", Title: "新对话", Kind: "direct", AgentID: "a1",
				})
				require.NoError(t, err)

				require.NoError(t, r.SendMessage(tc, tid, "some initial prompt", false))
				require.Eventually(t, func() bool {
					return !r.IsThreadActive(tc.UserID, tid)
				}, 3*time.Second, 10*time.Millisecond)

				key := runKey(tc.UserID, tid)
				r.mu.Lock()
				_, hasInFlight := r.autoTitleInFlight[key]
				_, hasGen := r.sessionGen[key]
				r.mu.Unlock()
				require.False(t, hasInFlight, "no auto-title goroutine should linger when turn ends with %s", tcCase.name)
				require.False(t, hasGen)

				st, err := p.StateFor(tc.UserID)
				require.NoError(t, err)
				th, ok := st.GetThread(tid)
				require.True(t, ok)
				require.Equal(t, projection.TitleSourceFallback, th.TitleSource, "failed/cancelled first turn must preserve fallback provenance so the next completed turn auto-titles")
				require.True(t, th.NeedsAutoTitle())
			})
		}
	})
}

func TestRuntime_CallableAgentsForThreadPropagatesStoreError(t *testing.T) {
	r, _, p, tc, _ := newQueueTestEnv(t, &queueTestTransport{})
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th")
	require.True(t, ok)

	require.NoError(t, r.control.Close())

	agents, err := r.callableAgentsForThread(tc, th)
	require.Error(t, err)
	require.Nil(t, agents)
}
