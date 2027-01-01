package journal

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

type usageDelivery struct {
	billingID                 int64
	turnID, threadID, actorID string
	payload                   json.RawMessage
	at                        time.Time
}

// CompleteSharedTurn persists the obligation in the owner's transaction.
// Delivery never holds two tenant write locks, even for reciprocal shares.
func (e *Engine) CompleteSharedTurn(ownerID, billingID int64, completion BatchEvent, usage any) error {
	if completion.Kind != EventTurnCompleted || completion.TurnID == "" || billingID <= 0 || billingID == ownerID {
		return fmt.Errorf("invalid shared turn completion")
	}
	raw, err := encodeEventPayload(usage)
	if err != nil {
		return err
	}
	delivery := usageDelivery{billingID: billingID, turnID: completion.TurnID, threadID: completion.ThreadID, actorID: completion.ActorID, payload: raw}
	evs, _, err := e.appendBatch(ownerID, []BatchEvent{completion}, "", &delivery)
	if err != nil {
		return err
	}
	delivery.at = evs[0].Timestamp
	if err := e.deliverUsage(ownerID, delivery); err != nil {
		e.usageRetries.LoadOrStore(ownerID, int64(0))
		slog.Warn("usage delivery pending", "owner", ownerID, "turn", delivery.turnID, "err", err)
	}
	return nil
}

func (e *Engine) deliverUsage(ownerID int64, d usageDelivery) error {
	// A crash after the sender commit but before acknowledgement is harmless.
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("im-xiaoming.usage/%d/%s", ownerID, d.turnID))).String()
	_, _, err := e.appendBatch(d.billingID, []BatchEvent{{Kind: EventUsageRecorded, ThreadID: d.threadID, TurnID: d.turnID, ActorID: d.actorID, Payload: d.payload, Timestamp: d.at}}, id, nil)
	if err != nil {
		return err
	}
	log, err := e.acquireLog(ownerID)
	if err != nil {
		return err
	}
	defer e.releaseLog(log)
	log.wmu.Lock()
	defer log.wmu.Unlock()
	_, err = log.db.Exec("DELETE FROM usage_outbox WHERE turn_id=?", d.turnID)
	return err
}

// RecoverUsage reads one bounded page per pass. An unavailable recipient
// does not prevent delivery to other users on the same page.
func (e *Engine) RecoverUsage(ownerID int64) (err error) {
	// Rotate past failed deliveries so an unavailable recipient cannot
	// starve later entries. Wrap around once the last page is reached.
	saved, _ := e.usageRetries.LoadAndDelete(ownerID)
	start, _ := saved.(int64)
	cursor := start
	defer func() {
		if err != nil || cursor != 0 {
			e.usageRetries.Store(ownerID, cursor)
		}
	}()
	log, err := e.acquireLog(ownerID)
	if err != nil {
		return err
	}
	defer e.releaseLog(log)
	rows, err := log.db.Query("SELECT rowid,billing_user_id,turn_id,thread_id,actor_id,payload_json,created_at FROM usage_outbox WHERE rowid>? ORDER BY rowid LIMIT 100", cursor)
	if err != nil {
		return err
	}
	defer rows.Close()
	var deliveries []usageDelivery
	for rows.Next() {
		var d usageDelivery
		var payload string
		if err := rows.Scan(&cursor, &d.billingID, &d.turnID, &d.threadID, &d.actorID, &payload, &d.at); err != nil {
			return err
		}
		d.payload = json.RawMessage(payload)
		deliveries = append(deliveries, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(deliveries) < 100 {
		if start != 0 {
			e.usageRetries.LoadOrStore(ownerID, int64(0))
		}
		cursor = 0
	}
	for _, d := range deliveries {
		if cause := e.deliverUsage(ownerID, d); cause != nil && err == nil {
			err = cause
		}
	}
	return err
}

func (e *Engine) RetryPendingUsage() {
	e.usageRetries.Range(func(key, _ any) bool {
		if err := e.RecoverUsage(key.(int64)); err != nil {
			slog.Warn("usage recovery pending", "owner", key, "err", err)
		}
		return true
	})
}
