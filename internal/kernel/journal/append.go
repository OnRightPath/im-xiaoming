package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/tenant"
)

const insertEventSQL = `INSERT INTO events (id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

// BatchEvent describes a single event for atomic batched persistence via AppendBatchForUser.
type BatchEvent struct {
	Kind        EventKind
	WorkspaceID string
	ThreadID    string
	TurnID      string
	ActorID     string
	Payload     any
	Timestamp   time.Time
}

// Append durably records an immutable Event in tc's Journal, updates projections in strict
// monotonic seq order, and fans out to live subscribers.
func (e *Engine) Append(tc *tenant.Context, kind EventKind, workspaceID, threadID, turnID, actorID string, payload any) (Event, error) {
	if tc == nil {
		return Event{}, tenant.ErrUnauthenticated
	}
	return e.AppendForUser(tc.UserID, kind, workspaceID, threadID, turnID, actorID, payload)
}

// AppendForUser appends directly by userID (used during V1 migration, startup recovery, or internal hooks).
func (e *Engine) AppendForUser(userID int64, kind EventKind, workspaceID, threadID, turnID, actorID string, payload any) (Event, error) {
	return e.appendEvent(userID, BatchEvent{
		Kind: kind, WorkspaceID: workspaceID, ThreadID: threadID, TurnID: turnID, ActorID: actorID, Payload: payload,
	}, nil)
}

// AppendAtSeq commits a fact derived from a projection only if it still
// describes the state immediately before the new event, including on replay.
func (e *Engine) AppendAtSeq(userID int64, after uint64, item BatchEvent) (Event, error) {
	return e.appendEvent(userID, item, &after)
}

func (e *Engine) appendEvent(userID int64, item BatchEvent, after *uint64) (Event, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return Event{}, err
	}
	defer e.releaseLog(tl)

	raw, err := encodeEventPayload(item.Payload)
	if err != nil {
		return Event{}, err
	}
	if item.Timestamp.IsZero() {
		item.Timestamp = time.Now()
	}
	ev := Event{
		ID:          uuid.NewString(),
		Kind:        item.Kind,
		WorkspaceID: item.WorkspaceID,
		ThreadID:    item.ThreadID,
		TurnID:      item.TurnID,
		ActorID:     item.ActorID,
		Payload:     raw,
		Timestamp:   item.Timestamp.UTC(),
	}

	// Strict lock order: tl.wmu -> e.mu.RLock (released immediately) -> listeners -> non-blocking fanout.
	tl.wmu.Lock()
	defer tl.wmu.Unlock()
	if after != nil {
		seq, err := latestSeqLocked(tl.db)
		if err != nil {
			return Event{}, err
		}
		if seq != *after {
			return Event{}, ErrSequenceChanged
		}
	}
	res, err := tl.db.Exec(
		insertEventSQL,
		ev.ID, string(ev.Kind), ev.WorkspaceID, ev.ThreadID, ev.TurnID, ev.ActorID, string(ev.Payload), ev.Timestamp,
	)
	if err != nil {
		return Event{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return Event{}, err
	}
	ev.Seq = uint64(seq)

	e.publish(userID, []Event{ev})
	return ev, nil
}

// AppendBatchForUser commits multiple events in a single SQLite transaction under the tenant write lock,
// assigning strictly monotonic seq values and notifying listeners/subscribers in exact order.
func (e *Engine) AppendBatchForUser(userID int64, items []BatchEvent) ([]Event, error) {
	evs, _, err := e.appendBatch(userID, items, "", nil)
	return evs, err
}

// AppendMessage records a send and its side effects once. A retry returns the
// original send event without appending, notifying subscribers or consuming seq.
// The first event is the receipt. Its unique ID survives dequeue, deletion and
// checkpoint eviction without a second store or a change to the journal schema.
func (e *Engine) AppendMessage(userID int64, clientID string, items []BatchEvent) (*Event, error) {
	if clientID == "" || len(items) == 0 || (items[0].Kind != EventTurnUserMessage && items[0].Kind != EventTurnQueued) {
		return nil, errors.New("invalid message batch")
	}
	receiptID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("im-xiaoming.send/"+clientID)).String()
	_, previous, err := e.appendBatch(userID, items, receiptID, nil)
	return previous, err
}

func (e *Engine) appendBatch(userID int64, items []BatchEvent, receiptID string, usage *usageDelivery) ([]Event, *Event, error) {
	if len(items) == 0 {
		return nil, nil, nil
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, nil, err
	}
	defer e.releaseLog(tl)

	now := time.Now().UTC()
	evs := make([]Event, len(items))
	for i, it := range items {
		raw, err := encodeEventPayload(it.Payload)
		if err != nil {
			return nil, nil, fmt.Errorf("encode batch event %d (%s): %w", i, it.Kind, err)
		}
		ts := it.Timestamp.UTC()
		if ts.IsZero() {
			ts = now
		}
		evs[i] = Event{
			ID:          uuid.NewString(),
			Kind:        it.Kind,
			WorkspaceID: it.WorkspaceID,
			ThreadID:    it.ThreadID,
			TurnID:      it.TurnID,
			ActorID:     it.ActorID,
			Payload:     raw,
			Timestamp:   ts,
		}
	}

	tl.wmu.Lock()
	defer tl.wmu.Unlock()
	if receiptID != "" {
		var prior Event
		var payload string
		err := tl.db.QueryRow(`SELECT seq,kind,thread_id,turn_id,payload_json FROM events WHERE id=?`, receiptID).
			Scan(&prior.Seq, &prior.Kind, &prior.ThreadID, &prior.TurnID, &payload)
		if err == nil {
			prior.ID = receiptID
			prior.Payload = json.RawMessage(payload)
			return nil, &prior, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
		evs[0].ID = receiptID
	}
	tx, err := tl.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(insertEventSQL)
	if err != nil {
		return nil, nil, err
	}
	defer stmt.Close()
	for i := range evs {
		ev := &evs[i]
		res, err := stmt.Exec(ev.ID, string(ev.Kind), ev.WorkspaceID, ev.ThreadID, ev.TurnID, ev.ActorID, string(ev.Payload), ev.Timestamp)
		if err != nil {
			return nil, nil, err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return nil, nil, err
		}
		ev.Seq = uint64(seq)
	}
	if usage != nil {
		ev := evs[0]
		_, err = tx.Exec(`INSERT INTO usage_outbox(turn_id,billing_user_id,thread_id,actor_id,payload_json,created_at) VALUES (?,?,?,?,?,?)`,
			ev.TurnID, usage.billingID, ev.ThreadID, ev.ActorID, string(usage.payload), ev.Timestamp)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	e.publish(userID, evs)
	return evs, nil, nil
}

// publish runs after commit while the tenant write lock still orders listeners and subscribers.
func (e *Engine) publish(userID int64, evs []Event) {
	e.mu.RLock()
	listeners := append([]Listener(nil), e.listeners...)
	var subs []*Subscription
	for _, s := range e.subs[userID] {
		subs = append(subs, s)
	}
	e.mu.RUnlock()

	for _, ev := range evs {
		for _, fn := range listeners {
			fn(userID, ev)
		}
		for _, s := range subs {
			select {
			case <-s.Done:
			default:
				select {
				case s.Ch <- ev:
				default:
					s.markOverflow()
				}
			}
		}
	}
}

func encodeEventPayload(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage(`{}`), nil
	}
	// Marshal RawMessage too: validate JSON and detach from the caller's buffer
	// before persisting and publishing to asynchronous subscribers.
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}
