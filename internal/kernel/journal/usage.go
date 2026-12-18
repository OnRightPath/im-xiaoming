package journal

import (
	"encoding/json"
	"fmt"
	"time"
)

// Usage cost sources mirror projection.Cost* so statistics stay comparable with
// the per-tenant projection without importing it (projection depends on journal).
const (
	UsageCostReported    = "reported"
	UsageCostEstimated   = "estimated"
	UsageCostUnavailable = "unavailable"
)

// UsageRecord is one decoded usage.recorded fact, normalized exactly like the
// projection reducer: unavailable costs contribute zero and unknown token
// counts are dropped instead of being guessed.
type UsageRecord struct {
	Seq              uint64
	ThreadID         string
	ActorID          string
	Model            string
	InputTokens      int64
	OutputTokens     int64
	CachedReadTokens int64
	TokensReported   bool
	CostSource       string
	CostUSD          float64
	DurationMs       int64
	Timestamp        time.Time
}

// Priced reports whether the record carries a usable cost figure.
func (u UsageRecord) Priced() bool { return u.CostSource != UsageCostUnavailable }

// ScanUsage streams usage.recorded facts for userID in ascending seq order.
// A zero since or until means unbounded on that side. Callers receive records
// lazily so a long journal never has to be materialized in memory.
func (e *Engine) ScanUsage(userID int64, since, until time.Time, fn func(UsageRecord) error) error {
	if fn == nil {
		return fmt.Errorf("usage scan requires a callback")
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return err
	}
	defer e.releaseLog(tl)

	query := `SELECT seq, id, thread_id, actor_id, payload_json, created_at FROM events WHERE kind = ?`
	args := []any{string(EventUsageRecorded)}
	if !since.IsZero() {
		query += ` AND created_at >= ?`
		args = append(args, since.UTC())
	}
	if !until.IsZero() {
		query += ` AND created_at < ?`
		args = append(args, until.UTC())
	}
	query += ` ORDER BY seq ASC`

	rows, err := tl.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var ev Event
		var payloadStr string
		if err := rows.Scan(&ev.Seq, &ev.ID, &ev.ThreadID, &ev.ActorID, &payloadStr, &ev.Timestamp); err != nil {
			return err
		}
		ev.Kind = EventUsageRecorded
		ev.Payload = json.RawMessage(payloadStr)
		if err := e.legacy.correct(&ev); err != nil {
			return err
		}
		rec := decodeUsageRecord(ev)
		// The SQL bound is a driver-dependent prefilter; enforce the exact
		// window here so a boundary mismatch can never leak or drop a record.
		if !since.IsZero() && rec.Timestamp.Before(since) {
			continue
		}
		if !until.IsZero() && !rec.Timestamp.Before(until) {
			continue
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return rows.Err()
}

func decodeUsageRecord(ev Event) UsageRecord {
	var p struct {
		Model            string  `json:"model"`
		InputTokens      int64   `json:"inputTokens"`
		OutputTokens     int64   `json:"outputTokens"`
		CachedReadTokens int64   `json:"cachedReadTokens"`
		TokensReported   bool    `json:"tokensReported"`
		CostSource       string  `json:"costSource"`
		CostUSD          float64 `json:"costUsd"`
		DurationMs       int64   `json:"durationMs"`
	}
	_ = json.Unmarshal(ev.Payload, &p)

	u := UsageRecord{
		Seq:              ev.Seq,
		ThreadID:         ev.ThreadID,
		ActorID:          ev.ActorID,
		Model:            p.Model,
		InputTokens:      p.InputTokens,
		OutputTokens:     p.OutputTokens,
		CachedReadTokens: p.CachedReadTokens,
		TokensReported:   p.TokensReported,
		CostSource:       p.CostSource,
		CostUSD:          p.CostUSD,
		DurationMs:       p.DurationMs,
		Timestamp:        ev.Timestamp.UTC(),
	}
	if u.CostSource != UsageCostReported && u.CostSource != UsageCostEstimated {
		u.CostSource = UsageCostUnavailable
		u.CostUSD = 0
	}
	// Older records carry no validity marker; keep positive counts unless a
	// legacy correction removed them.
	if !u.TokensReported && (u.InputTokens > 0 || u.OutputTokens > 0) {
		u.TokensReported = true
	}
	if !u.TokensReported {
		u.InputTokens, u.OutputTokens, u.CachedReadTokens = 0, 0, 0
	}
	return u
}
