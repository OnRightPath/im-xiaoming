package projection

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
)

const (
	// Version 10 records ThreadView.CreatedSeq & CreatedByUserID for workspace share visibility;
	// older checkpoints replay from the journal so CreatedSeq is rebuilt losslessly.
	checkpointSchemaVersion = 10
	checkpointEventInterval = 2000
	checkpointTurnThreshold = 50
	checkpointMinInterval   = 60 * time.Second
	maxCachedTenants        = 64
)

type tenantEntry struct {
	st    *TenantState
	ready chan struct{}
	err   error

	loadMu  sync.Mutex
	loading bool
	pending []journal.Event
}

// Engine maintains deterministic materialized projections derived strictly from journal.Engine
// with atomic cold-load/live-buffer reconciliation, off-lock async checkpointing, crash recovery,
// and bounded LRU cache.
type Engine struct {
	journal *journal.Engine

	mu         sync.RWMutex
	entries    map[int64]*tenantEntry
	recovered  map[int64]bool
	maxTenants int

	// beforeReplayHook is an optional test-only barrier invoked during cold load before replay.
	beforeReplayHook func(userID int64)

	// cpNotify carries tenant userIDs that need an off-lock checkpoint; never closed to avoid send panics.
	cpNotify  chan int64
	stopCh    chan struct{}
	cpDone    chan struct{}
	closeOnce sync.Once
}

func NewEngine(j *journal.Engine) *Engine {
	eng := &Engine{
		journal:   j,
		entries:   make(map[int64]*tenantEntry),
		recovered: make(map[int64]bool),
		cpNotify:  make(chan int64, 128),
		stopCh:    make(chan struct{}),
		cpDone:    make(chan struct{}),
	}
	go eng.checkpointLoop()
	j.OnAppend(eng.applyLive)
	return eng
}

func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		close(e.stopCh)
		<-e.cpDone
	})
}

func (e *Engine) signalCheckpoint(userID int64) {
	select {
	case <-e.stopCh:
		return
	default:
	}
	select {
	case e.cpNotify <- userID:
	default:
	}
}

func (e *Engine) checkpointLoop() {
	defer close(e.cpDone)
	for {
		select {
		case <-e.stopCh:
			// Drain queued notifications and flush any dirty cached tenants before exiting.
			flushed := map[int64]bool{}
			for {
				select {
				case uid := <-e.cpNotify:
					e.persistCheckpoint(uid)
					flushed[uid] = true
				default:
					e.mu.RLock()
					var rest []int64
					for uid := range e.entries {
						if !flushed[uid] {
							rest = append(rest, uid)
						}
					}
					e.mu.RUnlock()
					for _, uid := range rest {
						e.persistCheckpoint(uid)
					}
					return
				}
			}
		case uid := <-e.cpNotify:
			e.persistCheckpoint(uid)
		}
	}
}

func (e *Engine) persistCheckpoint(userID int64) {
	e.mu.RLock()
	ent, ok := e.entries[userID]
	e.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case <-ent.ready:
	default:
		return
	}
	if ent.err != nil || ent.st == nil {
		return
	}
	ent.st.mu.RLock()
	upToDate := ent.st.LastSeq == 0 || ent.st.LastSeq == ent.st.lastCheckpointSeq
	ent.st.mu.RUnlock()
	if upToDate {
		return
	}
	// Marshal strictly outside journal.tl.wmu so AppendForUser never stalls on serialization.
	seq, data, err := ent.st.marshalCheckpoint()
	if err != nil || seq == 0 {
		return
	}
	if err := e.journal.SaveCheckpoint(userID, checkpointSchemaVersion, seq, data); err == nil {
		ent.st.mu.Lock()
		if seq > ent.st.lastCheckpointSeq {
			ent.st.lastCheckpointSeq = seq
		}
		ent.st.lastCheckpointAt = time.Now()
		ent.st.mu.Unlock()
	}
}

func (e *Engine) applyLive(userID int64, ev journal.Event) {
	e.mu.RLock()
	ent, ok := e.entries[userID]
	e.mu.RUnlock()
	if !ok {
		return
	}

	ent.loadMu.Lock()
	if ent.loading {
		ent.pending = append(ent.pending, ev)
		ent.loadMu.Unlock()
		return
	}
	ent.loadMu.Unlock()

	st := ent.st
	st.mu.Lock()
	shouldCheckpoint := false
	becameIdle := false
	if ev.Seq > st.LastSeq {
		wasRunning := false
		if ev.Kind == journal.EventTurnCompleted || ev.Kind == journal.EventTurnInterrupted || ev.Kind == journal.EventThreadDeleted || ev.Kind == journal.EventTurnDeleted {
			wasRunning = st.hasRunningThreadsLocked()
		}
		st.applyEventLocked(ev)
		st.touch()
		if wasRunning && !st.hasRunningThreadsLocked() {
			becameIdle = true
		}
		delta := st.LastSeq - st.lastCheckpointSeq
		cooldownOK := st.lastCheckpointAt.IsZero() || time.Since(st.lastCheckpointAt) >= checkpointMinInterval
		if cooldownOK && (delta >= checkpointEventInterval || (ev.Kind == journal.EventTurnCompleted && delta >= checkpointTurnThreshold)) {
			st.lastCheckpointAt = time.Now()
			shouldCheckpoint = true
		}
	}
	st.mu.Unlock()

	if becameIdle {
		e.mu.RLock()
		overLimit := len(e.entries) > e.maxCached()
		e.mu.RUnlock()
		if overLimit {
			e.mu.Lock()
			e.evictIfNeededLocked(0)
			e.mu.Unlock()
		}
	}

	if shouldCheckpoint {
		e.signalCheckpoint(userID)
	}
}

// StateFor loads (from checkpoint + incremental Journal replay) and returns TenantState.
// Cold loading never blocks other tenants, never drops concurrent live events, and captures
// pre-restart orphaned turns strictly BEFORE releasing waiting callers.
func (e *Engine) StateFor(userID int64) (*TenantState, error) {
	e.mu.RLock()
	ent, ok := e.entries[userID]
	e.mu.RUnlock()
	if ok {
		<-ent.ready
		if ent.err != nil {
			return nil, ent.err
		}
		ent.st.touch()
		return ent.st, nil
	}

	e.mu.Lock()
	if ent, ok = e.entries[userID]; ok {
		e.mu.Unlock()
		<-ent.ready
		if ent.err != nil {
			return nil, ent.err
		}
		ent.st.touch()
		return ent.st, nil
	}
	needRecovery := !e.recovered[userID]
	e.recovered[userID] = true
	ent = &tenantEntry{
		st:      newTenantState(),
		ready:   make(chan struct{}),
		loading: true,
	}
	ent.st.history = textHistory{journal: e.journal, userID: userID}
	e.entries[userID] = ent
	e.evictIfNeededLocked(userID)
	e.mu.Unlock()

	// Do not cache an incomplete replay or a failed restart recovery.
	abortLoad := func(err error) {
		ent.err = err
		e.mu.Lock()
		if e.entries[userID] == ent {
			delete(e.entries, userID)
		}
		if needRecovery {
			e.recovered[userID] = false
		}
		e.mu.Unlock()
		close(ent.ready)
	}

	if e.beforeReplayHook != nil {
		e.beforeReplayHook(userID)
	}

	var cursor uint64
	if cpSeq, raw, found, err := e.journal.LoadCheckpoint(userID, checkpointSchemaVersion); err == nil && found {
		maxSeq, seqErr := e.journal.LatestSeq(userID)
		if seqErr != nil {
			abortLoad(seqErr)
			return nil, seqErr
		}
		if tmp, cpErr := decodeValidatedCheckpoint(raw, cpSeq, maxSeq); cpErr == nil {
			ent.st.installFromLocked(tmp)
			cursor = cpSeq
		} else {
			_ = e.journal.QuarantineCheckpoint(userID)
		}
	}

	maxSeq, err := e.journal.LatestSeq(userID)
	if err != nil {
		abortLoad(err)
		return nil, err
	}
	err = e.journal.ReplayRangeEach(userID, cursor, maxSeq, func(ev journal.Event) error {
		ent.st.applyEventLocked(ev)
		cursor = ev.Seq
		return nil
	})
	if err != nil {
		abortLoad(err)
		return nil, err
	}

	// Capture pre-restart orphans and accepted-but-unstarted user turns strictly BEFORE closing
	// ent.ready so no live turn can be misclassified.
	var orphans []orphanTurn
	var unstarted []unstartedUserTurn
	shouldCheckpoint := false
	ent.loadMu.Lock()
	ent.st.mu.Lock()
	for _, ev := range ent.pending {
		if ev.Seq > ent.st.LastSeq {
			ent.st.applyEventLocked(ev)
		}
	}
	ent.pending = nil
	ent.loading = false
	if needRecovery {
		orphans = ent.st.findOrphanedTurnsLocked()
		unstarted = ent.st.findUnstartedUserTurnsLocked()
	}
	if ent.st.LastSeq-ent.st.lastCheckpointSeq >= checkpointEventInterval {
		shouldCheckpoint = true
	}
	ent.st.touch()
	ent.st.mu.Unlock()
	ent.loadMu.Unlock()

	// Emit durable cancellation for pre-restart orphaned turns BEFORE unblocking callers.
	for _, o := range orphans {
		_, err := e.journal.AppendForUser(userID, journal.EventTurnCompleted, o.workspaceID, o.threadID, o.turnID, o.actorID, map[string]any{
			"status": "cancelled",
			"error":  "interrupted by server restart",
		})
		if err != nil {
			abortLoad(err)
			return nil, err
		}
	}

	// Emit durable interrupted assistant turns for pre-restart accepted-but-unstarted user
	// messages BEFORE unblocking callers, without auto-rerunning agent work.
	for _, u := range unstarted {
		recoveryTurnID := uuid.NewString()
		_, err := e.journal.AppendBatchForUser(userID, []journal.BatchEvent{
			{
				Kind:        journal.EventTurnStarted,
				WorkspaceID: u.workspaceID,
				ThreadID:    u.threadID,
				TurnID:      recoveryTurnID,
				ActorID:     u.actorID,
				Payload:     map[string]any{},
			},
			{
				Kind:        journal.EventTurnInterrupted,
				WorkspaceID: u.workspaceID,
				ThreadID:    u.threadID,
				TurnID:      recoveryTurnID,
				ActorID:     u.actorID,
				Payload: map[string]any{
					"status":            "interrupted",
					"error":             "服务重启前该消息尚未启动代理执行，请重试或继续发送",
					"recoveryForTurnId": u.userTurnID,
				},
			},
		})
		if err != nil {
			abortLoad(err)
			return nil, err
		}
	}

	close(ent.ready)

	e.mu.Lock()
	e.evictIfNeededLocked(userID)
	e.mu.Unlock()

	if shouldCheckpoint {
		e.signalCheckpoint(userID)
	}
	return ent.st, nil
}

func (e *Engine) maxCached() int {
	if e.maxTenants > 0 {
		return e.maxTenants
	}
	return maxCachedTenants
}

func (e *Engine) evictIfNeededLocked(keepUserID int64) {
	limit := e.maxCached()
	for len(e.entries) > limit {
		var victimID int64
		var oldest int64
		for uid, ent := range e.entries {
			if uid == keepUserID {
				continue
			}
			select {
			case <-ent.ready:
			default:
				continue
			}
			if ent.st == nil || ent.st.hasRunningThreads() {
				continue
			}
			ts := ent.st.lastAccessUnixNano.Load()
			if victimID == 0 || ts < oldest {
				victimID = uid
				oldest = ts
			}
		}
		if victimID == 0 {
			return
		}
		delete(e.entries, victimID)
	}
}

// UsageWindowUSD implements policy.UsageProvider.
func (e *Engine) UsageWindowUSD(userID int64) (float64, float64) {
	st, err := e.StateFor(userID)
	if err != nil {
		return 0, 0
	}
	sum := st.UsageSummary()
	return sum.Cost2hUSD, sum.CostDayUSD
}
