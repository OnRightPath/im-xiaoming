package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

const selectEventColumns = `seq, id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at`

func (e *Engine) scanEventRow(rows *sql.Rows) (Event, error) {
	var ev Event
	var kindStr, payloadStr string
	if err := rows.Scan(&ev.Seq, &ev.ID, &kindStr, &ev.WorkspaceID, &ev.ThreadID, &ev.TurnID, &ev.ActorID, &payloadStr, &ev.Timestamp); err != nil {
		return Event{}, err
	}
	ev.Kind = EventKind(kindStr)
	ev.Payload = json.RawMessage(payloadStr)
	if err := e.legacy.correct(&ev); err != nil {
		return Event{}, err
	}
	return ev, nil
}

// Replay reads events with seq > afterSeq in deterministic ascending order.
func (e *Engine) Replay(userID int64, afterSeq uint64, limit int) ([]Event, error) {
	return e.ReplayRange(userID, afterSeq, 0, limit)
}

// ReplayRange reads events with afterSeq < seq <= upToSeq (if upToSeq > 0) in ascending order.
func (e *Engine) ReplayRange(userID int64, afterSeq, upToSeq uint64, limit int) ([]Event, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)

	if limit <= 0 {
		limit = 2000
	}
	var rows *sql.Rows
	if upToSeq > 0 {
		rows, err = tl.db.Query(
			`SELECT `+selectEventColumns+` FROM events WHERE seq > ? AND seq <= ? ORDER BY seq ASC LIMIT ?`,
			afterSeq, upToSeq, limit,
		)
	} else {
		rows, err = tl.db.Query(
			`SELECT `+selectEventColumns+` FROM events WHERE seq > ? ORDER BY seq ASC LIMIT ?`,
			afterSeq, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Event
	for rows.Next() {
		ev, err := e.scanEventRow(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, ev)
	}
	return list, rows.Err()
}

// ReplayRangeEach streams a bounded sequence range to fn without retaining a page of
// event payloads in memory. The journal remains the source of truth while projections
// build their read models. fn must not append to this journal.
func (e *Engine) ReplayRangeEach(userID int64, afterSeq, upToSeq uint64, fn func(Event) error) error {
	if fn == nil {
		return errors.New("replay callback is required")
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return err
	}
	defer e.releaseLog(tl)
	if upToSeq == 0 || upToSeq <= afterSeq {
		return nil
	}
	rows, err := tl.db.Query(
		`SELECT `+selectEventColumns+` FROM events WHERE seq > ? AND seq <= ? ORDER BY seq ASC`,
		afterSeq, upToSeq,
	)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		ev, err := e.scanEventRow(rows)
		if err != nil {
			return err
		}
		if err := fn(ev); err != nil {
			return err
		}
	}
	return rows.Err()
}

// TextDeltas visits one kind of text in order within each turn. The partial
// index excludes tool payloads. IDs are tenant-wide and may span threads.
func (e *Engine) TextDeltas(ctx context.Context, userID int64, ids []string, kind EventKind, through uint64, visit func(thread, id string, seq uint64, text string) error) error {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return err
	}
	defer e.releaseLog(tl)
	for batch := range slices.Chunk(ids, 400) {
		params := make([]any, 0, len(batch)+2)
		for _, id := range batch {
			params = append(params, id)
		}
		params = append(params, kind, through)
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		rows, err := tl.db.QueryContext(ctx, `SELECT thread_id,turn_id,seq,payload_json FROM events
            WHERE kind IN ('turn.text_delta','turn.thought_delta') AND turn_id IN (`+placeholders+`)
            AND kind=? AND seq<=? ORDER BY turn_id,seq`, params...)
		if err != nil {
			return err
		}
		if err := readTextDeltas(rows, visit); err != nil {
			return err
		}
	}
	return nil
}

func readTextDeltas(rows *sql.Rows, visit func(thread, id string, seq uint64, text string) error) error {
	defer rows.Close()
	for rows.Next() {
		var thread, id string
		var seq uint64
		var raw []byte
		if err := rows.Scan(&thread, &id, &seq, &raw); err != nil {
			return err
		}
		var delta struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &delta); err != nil {
			return err
		}
		if delta.Text != "" {
			if err := visit(thread, id, seq, delta.Text); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// ToolEvents returns the ordered journal updates for one tool call. Callers merge
// these immutable facts to reconstruct the full detail on demand.
func (e *Engine) ToolEvents(userID int64, threadID, turnID, toolCallID string) ([]json.RawMessage, error) {
	if strings.TrimSpace(toolCallID) == "" || (strings.TrimSpace(threadID) == "" && strings.TrimSpace(turnID) == "") {
		return nil, errors.New("threadId/turnId and toolCallId required")
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)
	query := `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND turn_id = (
		SELECT turn_id FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND json_extract(payload_json, '$.toolCallId') = ? ORDER BY seq ASC LIMIT 1
	) AND json_extract(payload_json, '$.toolCallId') = ? ORDER BY seq ASC`
	args := []any{threadID, threadID, toolCallID, toolCallID}
	if turnID != "" {
		query = `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND turn_id = ? AND json_extract(payload_json, '$.toolCallId') = ?`
		args = []any{turnID, toolCallID}
		if threadID != "" {
			query = `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND turn_id = ? AND json_extract(payload_json, '$.toolCallId') = ?`
			args = []any{threadID, turnID, toolCallID}
		}
		query += ` ORDER BY seq ASC`
	}
	rows, err := tl.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var payloads []json.RawMessage
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		payloads = append(payloads, json.RawMessage(raw))
	}
	return payloads, rows.Err()
}

func (e *Engine) HasQueueHistory(userID int64) (bool, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return false, err
	}
	defer e.releaseLog(tl)
	var found bool
	err = tl.db.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE kind IN (?, ?))", EventTurnQueued, EventTurnQueueRevised).Scan(&found)
	return found, err
}

// LatestSeq returns the highest persisted seq for userID.
func (e *Engine) LatestSeq(userID int64) (uint64, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return 0, err
	}
	defer e.releaseLog(tl)
	return latestSeqLocked(tl.db)
}

func latestSeqLocked(db *sql.DB) (uint64, error) {
	var seq sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(seq) FROM events`).Scan(&seq); err != nil {
		return 0, err
	}
	if !seq.Valid {
		return 0, nil
	}
	return uint64(seq.Int64), nil
}
