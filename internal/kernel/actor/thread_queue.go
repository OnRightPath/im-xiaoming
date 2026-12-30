package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	defaultDequeueMaxRetries = 5
	defaultDequeueRetryBase  = 25 * time.Millisecond
	defaultDequeueRetryMax   = 400 * time.Millisecond
)

// Senders and the draining worker share this lock across the journal write
// and the active/idle decision. Other threads can keep accepting messages.
type threadQueueLock struct {
	mu    sync.Mutex
	users int // holders and waiters, guarded by Runtime.mu
}

func (r *Runtime) lockThreadQueue(key string) func() {
	r.mu.Lock()
	lock := r.queueLocks[key]
	if lock == nil {
		lock = &threadQueueLock{}
		r.queueLocks[key] = lock
	}
	lock.users++
	r.mu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		r.mu.Lock()
		lock.users--
		if lock.users == 0 {
			delete(r.queueLocks, key)
		}
		r.mu.Unlock()
	}
}

// WithThreadLock executes fn while holding the per-thread serialization lock shared
// with sends, queue mutations, dequeue promotion, and thread resets.
func (r *Runtime) WithThreadLock(userID int64, threadID string, fn func() error) error {
	if fn == nil {
		return nil
	}
	unlock := r.lockThreadQueue(runKey(userID, threadID))
	defer unlock()
	return fn()
}

// IsThreadActive reports whether a worker goroutine is currently active for (userID, threadID).
func (r *Runtime) IsThreadActive(userID int64, threadID string) bool {
	key := runKey(userID, threadID)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[key] != nil
}

// PrioritizeQueuedMessage moves itemID to the front of threadID's queue under the
// per-thread queue lock.
func (r *Runtime) PrioritizeQueuedMessage(tc *tenant.Context, threadID, itemID string, interrupt bool) (uint64, bool, error) {
	return r.PrioritizeQueuedMessageForOwner(tc.UserID, tc, threadID, itemID, interrupt)
}

func (r *Runtime) PrioritizeQueuedMessageForOwner(ownerUserID int64, tc *tenant.Context, threadID, itemID string, interrupt bool) (uint64, bool, error) {
	threadID = strings.TrimSpace(threadID)
	itemID = strings.TrimSpace(itemID)
	if threadID == "" || itemID == "" {
		return 0, false, fmt.Errorf("%w: threadId and itemId required", policy.ErrInvalidInput)
	}
	key := runKey(ownerUserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return 0, false, err
	}
	th, ok := st.GetThread(threadID)
	if !ok {
		return 0, false, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	found := false
	for _, item := range th.Queue {
		if item.ID == itemID {
			if ownerUserID != tc.UserID && item.SenderUserID != tc.UserID {
				return 0, false, tenant.ErrForbidden
			}
			found = true
			break
		}
	}
	if !found {
		return 0, true, nil
	}

	r.mu.Lock()
	target := r.active[key]
	if interrupt && target != nil && tc.UserID != ownerUserID && target.triggeredByUserID != tc.UserID {
		r.mu.Unlock()
		return 0, false, tenant.ErrForbidden
	}
	r.mu.Unlock()

	ev, err := r.journal.AppendForUser(ownerUserID, journal.EventTurnQueuePrioritized, th.WorkspaceID, threadID, "", tc.Username, map[string]string{
		"id": itemID,
	})
	if err != nil {
		return 0, false, err
	}
	if interrupt && target != nil {
		r.cancelRunIfActive(ownerUserID, threadID, target)
	}
	if target == nil {
		r.kickStrandedQueueLocked(ownerUserID, tc, th)
	}
	return ev.Seq, false, nil
}

// RemoveQueuedMessage removes itemID from threadID's queue atomically under the
// per-thread queue lock so an already-removed item can never be promoted or executed.
func (r *Runtime) RemoveQueuedMessage(tc *tenant.Context, threadID, itemID string) (uint64, bool, error) {
	return r.RemoveQueuedMessageForOwner(tc.UserID, tc, threadID, itemID)
}

func (r *Runtime) RemoveQueuedMessageForOwner(ownerUserID int64, tc *tenant.Context, threadID, itemID string) (uint64, bool, error) {
	threadID = strings.TrimSpace(threadID)
	itemID = strings.TrimSpace(itemID)
	if threadID == "" || itemID == "" {
		return 0, false, fmt.Errorf("%w: threadId and itemId required", policy.ErrInvalidInput)
	}
	key := runKey(ownerUserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return 0, false, err
	}
	th, ok := st.GetThread(threadID)
	if !ok {
		return 0, false, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	found := false
	for _, item := range th.Queue {
		if item.ID == itemID {
			if ownerUserID != tc.UserID && item.SenderUserID != tc.UserID {
				return 0, false, tenant.ErrForbidden
			}
			found = true
			break
		}
	}
	if !found {
		return 0, false, nil
	}
	ev, err := r.journal.AppendForUser(ownerUserID, journal.EventTurnQueuePopped, th.WorkspaceID, threadID, "", tc.Username, map[string]string{
		"id": itemID,
	})
	if err != nil {
		return 0, false, err
	}
	if len(th.Queue) > 1 && th.Queue[0].ID == itemID {
		r.kickStrandedQueueLocked(ownerUserID, tc, th)
	}
	return ev.Seq, true, nil
}

func (r *Runtime) ConfirmQueuedDirectory(tc *tenant.Context, threadID, accessID, itemID, content string) (uint64, error) {
	var seq uint64
	err := r.WithThreadLock(tc.UserID, threadID, func() error {
		fresh, err := r.refreshTenantContext(tc)
		if err != nil || !fresh.IsAdmin() || accessID == "" {
			return tenant.ErrForbidden
		}
		state, err := r.proj.StateFor(tc.UserID)
		if err != nil {
			return err
		}
		thread, ok := state.GetThread(threadID)
		if !ok || len(thread.Queue) == 0 {
			return errIsolationChanged
		}
		next := &thread.Queue[0]
		if next.ID != itemID || next.Content != content || next.AccessID != "" || directoryID(thread, next.IsolatedTargets) != accessID || thread.AgentID != thread.Directory.Agent {
			return errIsolationChanged
		}
		next.AccessID = accessID
		event, err := r.journal.Append(fresh, journal.EventTurnQueueRevised, thread.WorkspaceID, threadID, "", fresh.Username, map[string]any{"items": thread.Queue})
		if err != nil {
			return err
		}
		seq = event.Seq
		r.kickStrandedQueueLocked(tc.UserID, fresh, thread)
		return nil
	})
	return seq, err
}

// ClearQueuedMessages clears all queued messages on threadID atomically under the
// per-thread queue lock so cleared items can never be promoted or executed.
func (r *Runtime) ClearQueuedMessages(tc *tenant.Context, threadID string) (uint64, int, error) {
	return r.ClearQueuedMessagesForOwner(tc.UserID, tc, threadID)
}

func (r *Runtime) ClearQueuedMessagesForOwner(ownerUserID int64, tc *tenant.Context, threadID string) (uint64, int, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return 0, 0, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	key := runKey(ownerUserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return 0, 0, err
	}
	th, ok := st.GetThread(threadID)
	if !ok {
		return 0, 0, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	if len(th.Queue) == 0 {
		return 0, 0, nil
	}
	if ownerUserID != tc.UserID {
		// Collaborators may only clear their own queued items.
		var kept []projection.QueueItem
		var removedItems []projection.QueueItem
		for _, item := range th.Queue {
			if item.SenderUserID == tc.UserID {
				removedItems = append(removedItems, item)
			} else {
				kept = append(kept, item)
			}
		}
		if len(removedItems) == 0 {
			return 0, 0, nil
		}
		var ev journal.Event
		if len(kept) == 0 {
			ev, err = r.journal.AppendForUser(ownerUserID, journal.EventTurnQueueCleared, th.WorkspaceID, threadID, "", tc.Username, map[string]any{})
		} else {
			ev, err = r.journal.AppendForUser(ownerUserID, journal.EventTurnQueueRevised, th.WorkspaceID, threadID, "", tc.Username, map[string]any{"items": kept})
		}
		if err != nil {
			return 0, 0, err
		}
		undoKey := fmt.Sprintf("%s:u%d", key, tc.UserID)
		undo := &clearedQueue{seq: ev.Seq, items: removedItems, workspace: th.WorkspaceID}
		r.queueUndo.Store(undoKey, undo)
		time.AfterFunc(30*time.Second, func() { r.queueUndo.CompareAndDelete(undoKey, undo) })
		return ev.Seq, len(removedItems), nil
	}
	cleared := len(th.Queue)
	ev, err := r.journal.AppendForUser(ownerUserID, journal.EventTurnQueueCleared, th.WorkspaceID, threadID, "", tc.Username, map[string]any{})
	if err != nil {
		return 0, 0, err
	}
	undo := &clearedQueue{seq: ev.Seq, items: th.Queue, workspace: th.WorkspaceID}
	r.queueUndo.Store(key, undo)
	time.AfterFunc(30*time.Second, func() { r.queueUndo.CompareAndDelete(key, undo) })
	return ev.Seq, cleared, nil
}

type clearedQueue struct {
	seq       uint64
	items     []projection.QueueItem
	workspace string
}

// Restore while the queue worker is still running. Once idle, hand the text
// back for review instead of starting an unexpected new run.
func (r *Runtime) UndoClear(tc *tenant.Context, threadID string, seq uint64) ([]projection.QueueItem, error) {
	return r.UndoClearForOwner(tc.UserID, tc, threadID, seq)
}

func (r *Runtime) UndoClearForOwner(ownerUserID int64, tc *tenant.Context, threadID string, seq uint64) ([]projection.QueueItem, error) {
	key := runKey(ownerUserID, threadID)
	undoKey := key
	if ownerUserID != tc.UserID {
		undoKey = fmt.Sprintf("%s:u%d", key, tc.UserID)
	}
	unlock := r.lockThreadQueue(key)
	defer unlock()
	value, ok := r.queueUndo.Load(undoKey)
	if !ok || value.(*clearedQueue).seq != seq {
		return nil, fmt.Errorf("%w: expired undo", policy.ErrInvalidInput)
	}
	old := value.(*clearedQueue)
	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return nil, err
	}
	th, ok := st.GetThread(threadID)
	if !ok || th.WorkspaceID != old.workspace {
		return nil, policy.ErrNotFound
	}
	if !r.queueUndo.CompareAndDelete(undoKey, old) {
		return nil, policy.ErrInvalidInput
	}
	// Collaborators may restore their own items even if another user has an item queued;
	// own-tenant clears preserve the original empty-queue check.
	if !r.IsThreadActive(ownerUserID, threadID) || (ownerUserID == tc.UserID && len(th.Queue) != 0) || th.Archived {
		return old.items, nil
	}
	var batch []journal.BatchEvent
	for _, it := range old.items {
		// An unbound legacy edit cannot safely be replayed as a new enqueue.
		if it.IsolatedTargets == nil {
			return old.items, nil
		}
		batch = append(batch, journal.BatchEvent{Kind: journal.EventTurnQueued, WorkspaceID: th.WorkspaceID, ThreadID: threadID, ActorID: tc.Username, Payload: it})
	}
	if _, err = r.journal.AppendBatchForUser(ownerUserID, batch); err != nil {
		return old.items, nil
	}
	return nil, nil
}

var errClientIDConflict = fmt.Errorf("%w: clientId already used for a different message", policy.ErrInvalidInput)

func (r *Runtime) commitSend(userID int64, item projection.QueueItem, events []journal.BatchEvent) (SendResult, error) {
	id, content := item.ID, item.Content
	previous, err := r.journal.AppendMessage(userID, id, events)
	if err != nil {
		return SendResult{}, err
	}
	kind := events[0].Kind
	if previous != nil {
		var original projection.QueueItem
		if previous.ThreadID != events[0].ThreadID || json.Unmarshal(previous.Payload, &original) != nil || original.Content != content {
			return SendResult{}, errClientIDConflict
		}
		kind = previous.Kind
	}
	if kind == journal.EventTurnQueued {
		return SendResult{Queued: true, QueueItemID: id, Duplicate: previous != nil}, nil
	}
	return SendResult{TurnID: id, Duplicate: previous != nil}, nil
}

func (r *Runtime) enqueue(tc *tenant.Context, th *projection.ThreadView, item projection.QueueItem, interrupt bool) (SendResult, error) {
	return r.enqueueForOwner(tc.UserID, tc, th, item, interrupt)
}

func (r *Runtime) enqueueForOwner(ownerUserID int64, tc *tenant.Context, th *projection.ThreadView, item projection.QueueItem, interrupt bool) (SendResult, error) {
	events := []journal.BatchEvent{{
		Kind: journal.EventTurnQueued, WorkspaceID: th.WorkspaceID, ThreadID: th.ID,
		ActorID: tc.Username, Payload: item,
	}}
	if interrupt {
		events = append(events, journal.BatchEvent{
			Kind: journal.EventTurnQueuePrioritized, WorkspaceID: th.WorkspaceID, ThreadID: th.ID,
			ActorID: tc.Username, Payload: map[string]string{"id": item.ID},
		})
	}
	if th.Archived {
		events = append(events, journal.BatchEvent{
			Kind: journal.EventThreadUpdated, WorkspaceID: th.WorkspaceID, ThreadID: th.ID,
			ActorID: tc.Username, Payload: map[string]bool{"archived": false},
		})
	}
	return r.commitSend(ownerUserID, item, events)
}

type queuedTurn struct {
	projection.QueueItem
	agentID string
	actorTC *tenant.Context
}

func (r *Runtime) retireActiveLocked(key string) {
	r.mu.Lock()
	if prev := r.active[key]; prev != nil {
		prev.cancel()
		delete(r.active, key)
	}
	delete(r.sessionGen, key)
	r.mu.Unlock()
}

func (r *Runtime) advanceActiveRunLocked(key, agentID string, triggeredByUserID int64) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev := r.active[key]; prev != nil {
		prev.cancel()
	}
	ctx, cancel := context.WithCancel(r.closeCtx)
	// Allocate a distinct activeRun per promoted prompt so identity-checked cancellations
	// targeting the outgoing run can never cancel the newly promoted message.
	r.active[key] = &activeRun{cancel: cancel, agentID: agentID, triggeredByUserID: triggeredByUserID}
	return ctx
}

func (r *Runtime) nextQueuedPrompt(tc *tenant.Context, threadID string) (context.Context, queuedTurn) {
	ctx, next, _ := r.nextQueuedPromptForOwner(tc.UserID, tc, threadID)
	return ctx, next
}

// The current worker either claims the next prompt or retires while sends to
// this thread are excluded. Transient dequeue failures are retried with bounded
// ctx-aware backoff (releasing the per-thread lock between attempts) before retiring.
// A nil context tells the worker to exit.
func (r *Runtime) nextQueuedPromptForOwner(ownerUserID int64, fallbackTC *tenant.Context, threadID string) (context.Context, queuedTurn, *tenant.Context) {
	key := runKey(ownerUserID, threadID)
	maxRetries := r.dequeueMaxRetries
	if maxRetries <= 0 {
		maxRetries = defaultDequeueMaxRetries
	}
	backoff := r.dequeueRetryBase
	if backoff <= 0 {
		backoff = defaultDequeueRetryBase
	}

	for attempt := 0; ; attempt++ {
		unlock := r.lockThreadQueue(key)

		if r.closeCtx.Err() != nil {
			r.retireActiveLocked(key)
			unlock()
			return nil, queuedTurn{}, nil
		}

		next, ok, err := r.dequeueForOwner(ownerUserID, fallbackTC, threadID)
		if err == nil {
			if !ok {
				r.retireActiveLocked(key)
				unlock()
				return nil, queuedTurn{}, nil
			}
			actorTC := next.actorTC
			if actorTC == nil {
				actorTC = fallbackTC
			}
			ctx := r.advanceActiveRunLocked(key, next.agentID, actorTC.UserID)
			unlock()
			return ctx, next, actorTC
		}

		slog.Error("failed to drain thread queue", "ownerUserID", ownerUserID, "threadID", threadID, "attempt", attempt+1, "err", err)
		if attempt >= maxRetries {
			r.retireActiveLocked(key)
			unlock()
			return nil, queuedTurn{}, nil
		}
		// Release the queue lock before sleeping so sends/remove/clear are not blocked
		// during transient backoff, while keeping r.active[key] live so new sends do not
		// overtake the persisted queue.
		unlock()

		timer := time.NewTimer(backoff)
		select {
		case <-r.closeCtx.Done():
			timer.Stop()
			unlock = r.lockThreadQueue(key)
			r.retireActiveLocked(key)
			unlock()
			return nil, queuedTurn{}, nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > defaultDequeueRetryMax {
			backoff = defaultDequeueRetryMax
		}
	}
}

func (r *Runtime) dequeue(tc *tenant.Context, threadID string) (queuedTurn, bool, error) {
	return r.dequeueForOwner(tc.UserID, tc, threadID)
}

// Move the oldest queued message into history before giving it to an agent.
// For cross-tenant queued items, reloads the sender's tenant context and re-verifies
// collaborate permission; items from revoked/disabled collaborators are popped & skipped.
func (r *Runtime) dequeueForOwner(ownerUserID int64, fallbackTC *tenant.Context, threadID string) (queuedTurn, bool, error) {
	for {
		st, err := r.proj.StateFor(ownerUserID)
		if err != nil {
			return queuedTurn{}, false, err
		}
		th, ok := st.GetThread(threadID)
		if !ok || len(th.Queue) == 0 {
			return queuedTurn{}, false, nil
		}
		next := th.Queue[0]
		if next.AccessID == "" && directoryID(th, next.IsolatedTargets) != "" {
			return queuedTurn{}, false, nil
		}
		if hook := r.beforeDequeueCommit; hook != nil {
			hook(threadID, next.ID)
		}

		senderID := next.SenderUserID
		if senderID == 0 {
			senderID = ownerUserID
		}
		var actorTC *tenant.Context
		var revoked bool
		if senderID != ownerUserID {
			if fallbackTC != nil && fallbackTC.UserID == senderID {
				actorTC, err = r.refreshTenantContext(fallbackTC)
			} else {
				actorTC, err = r.loadTenantContext(senderID)
			}
			revoked = err != nil
			if !revoked {
				if perm := r.effectiveSharedThreadPermission(ownerUserID, st, th, senderID); perm != store.SharePermissionCollaborate {
					revoked = true
				}
			}
			if revoked {
				// Drop revoked/disabled collaborator's queued item without running an agent, then continue draining.
				_, popErr := r.journal.AppendForUser(ownerUserID, journal.EventTurnQueuePopped, th.WorkspaceID, threadID, "", "system", map[string]string{"id": next.ID})
				if popErr != nil {
					return queuedTurn{}, false, popErr
				}
				continue
			}
		} else {
			if fallbackTC != nil && fallbackTC.UserID == ownerUserID {
				actorTC = fallbackTC
			} else {
				loaded, loadErr := r.loadTenantContext(ownerUserID)
				if loadErr != nil {
					// Owner is disabled/deleted: never impersonate using a collaborator's fallbackTC.
					return queuedTurn{}, false, nil
				}
				actorTC = loaded
			}
		}

		actorName := actorTC.Username
		if actorName == "" {
			actorName = next.SenderUsername
		}
		events := []journal.BatchEvent{
			{Kind: journal.EventTurnQueuePopped, WorkspaceID: th.WorkspaceID, ThreadID: threadID,
				ActorID: actorName, Payload: map[string]string{"id": next.ID}},
			{Kind: journal.EventTurnUserMessage, WorkspaceID: th.WorkspaceID, ThreadID: threadID,
				TurnID: next.ID, ActorID: actorName, Payload: next.UserMessage()},
		}
		if th.Archived {
			events = append(events, journal.BatchEvent{
				Kind: journal.EventThreadUpdated, WorkspaceID: th.WorkspaceID, ThreadID: threadID,
				ActorID: actorName, Payload: map[string]bool{"archived": false},
			})
		}
		_, err = r.journal.AppendBatchForUser(ownerUserID, events)
		if err != nil {
			return queuedTurn{}, false, err
		}
		r.applyQuickFallbackTitle(ownerUserID, actorTC, th, next.Content)
		return queuedTurn{QueueItem: next, agentID: th.AgentID, actorTC: actorTC}, true, nil
	}
}

// kickStrandedQueueLocked starts a draining worker if th has persisted unpromoted
// queue items and no worker is active. Caller must hold lockThreadQueue(key).
func (r *Runtime) kickStrandedQueueLocked(ownerUserID int64, tc *tenant.Context, th *projection.ThreadView) bool {
	if th == nil || len(th.Queue) == 0 || r.transport == nil {
		return false
	}
	key := runKey(ownerUserID, th.ID)
	r.mu.Lock()
	if r.closed || r.active[key] != nil {
		r.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(r.closeCtx)
	r.active[key] = &activeRun{cancel: cancel, agentID: th.AgentID, triggeredByUserID: tc.UserID}
	r.wg.Add(1)
	r.mu.Unlock()

	go r.runThreadLoop(ctx, ownerUserID, tc, th.ID, projection.QueueItem{}, nil)
	return true
}

// ResumeQueuedThread starts a worker for threadID if it has persisted unpromoted
// queue items and no active worker. Already-started turns are never re-executed.
func (r *Runtime) ResumeQueuedThread(tc *tenant.Context, threadID string) (bool, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return false, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	refreshedTC, err := r.refreshTenantContext(tc)
	if err != nil {
		return false, err
	}
	return r.resumeQueuedThread(refreshedTC, threadID)
}

func (r *Runtime) resumeQueuedThread(tc *tenant.Context, threadID string) (bool, error) {
	key := runKey(tc.UserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return false, errors.New("runtime closed")
	}

	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return false, err
	}
	th, ok := st.GetThread(threadID)
	if !ok || len(th.Queue) == 0 {
		return false, nil
	}
	return r.kickStrandedQueueLocked(tc.UserID, tc, th), nil
}

// ResumeQueuedThreads starts draining workers for every thread belonging to tc that
// still has persisted unpromoted queue items (e.g., after a server restart or transient
// storage outage). Already-started or interrupted turns are never automatically rerun.
func (r *Runtime) ResumeQueuedThreads(tc *tenant.Context) (int, error) {
	refreshedTC, err := r.refreshTenantContext(tc)
	if err != nil {
		return 0, err
	}
	if queued, err := r.journal.HasQueueHistory(refreshedTC.UserID); err != nil || !queued {
		return 0, err
	}
	st, err := r.proj.StateFor(refreshedTC.UserID)
	if err != nil {
		return 0, err
	}
	started := 0
	for _, threadID := range st.QueuedThreadIDs() {
		resumed, err := r.resumeQueuedThread(refreshedTC, threadID)
		if err != nil {
			return started, err
		}
		if resumed {
			started++
		}
	}
	return started, nil
}
