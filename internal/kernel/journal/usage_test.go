package journal_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
)

func usageBatch(ts time.Time, model string, cost float64, in, out int64) journal.BatchEvent {
	return journal.BatchEvent{
		Kind:        journal.EventUsageRecorded,
		WorkspaceID: "ws",
		ThreadID:    "th",
		ActorID:     "agent",
		Timestamp:   ts,
		Payload: map[string]any{
			"model":            model,
			"costUsd":          cost,
			"costSource":       journal.UsageCostReported,
			"inputTokens":      in,
			"outputTokens":     out,
			"tokensReported":   true,
			"cachedReadTokens": 7,
			"durationMs":       1200,
		},
	}
}

func collectUsage(t *testing.T, eng *journal.Engine, userID int64, since, until time.Time) []journal.UsageRecord {
	t.Helper()
	var out []journal.UsageRecord
	require.NoError(t, eng.ScanUsage(userID, since, until, func(rec journal.UsageRecord) error {
		out = append(out, rec)
		return nil
	}))
	return out
}

func TestJournal_ScanUsageHonorsHalfOpenWindow(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	_, err := eng.AppendBatchForUser(7, []journal.BatchEvent{
		usageBatch(base.Add(-2*time.Hour), "old", 1, 10, 5),
		usageBatch(base, "edge-in", 2, 20, 10),
		usageBatch(base.Add(500*time.Millisecond), "sub-second", 4, 40, 20),
		usageBatch(base.Add(90*time.Minute), "later", 8, 80, 40),
	})
	require.NoError(t, err)
	// Non-usage events must never leak into usage statistics.
	_, err = eng.AppendBatchForUser(7, []journal.BatchEvent{{
		Kind:      journal.EventTurnCompleted,
		ThreadID:  "th",
		Timestamp: base,
		Payload:   map[string]any{"costUsd": 999.0},
	}})
	require.NoError(t, err)

	all := collectUsage(t, eng, 7, time.Time{}, time.Time{})
	require.Len(t, all, 4)
	require.Equal(t, []string{"old", "edge-in", "sub-second", "later"}, []string{all[0].Model, all[1].Model, all[2].Model, all[3].Model})
	require.Equal(t, int64(7), all[0].CachedReadTokens)
	require.Equal(t, int64(1200), all[0].DurationMs)
	require.True(t, all[0].Priced())

	// since is inclusive, until is exclusive, and sub-second boundaries must not be lost.
	window := collectUsage(t, eng, 7, base, base.Add(90*time.Minute))
	require.Len(t, window, 2)
	require.Equal(t, "edge-in", window[0].Model)
	require.Equal(t, "sub-second", window[1].Model)

	sub := collectUsage(t, eng, 7, base.Add(500*time.Millisecond), time.Time{})
	require.Len(t, sub, 2)
	require.Equal(t, "sub-second", sub[0].Model)
	require.Equal(t, "later", sub[1].Model)

	// Tenants stay physically isolated.
	require.Empty(t, collectUsage(t, eng, 8, time.Time{}, time.Time{}))
}

func TestJournal_ScanUsageNormalizesUnknownCostAndTokens(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	_, err := eng.AppendBatchForUser(3, []journal.BatchEvent{
		{
			Kind:      journal.EventUsageRecorded,
			ThreadID:  "th",
			ActorID:   "agent",
			Timestamp: time.Now().UTC(),
			Payload: map[string]any{
				"model":        "unpriced",
				"costUsd":      25.0,
				"costSource":   journal.UsageCostUnavailable,
				"inputTokens":  11,
				"outputTokens": 3,
			},
		},
		{
			Kind:      journal.EventUsageRecorded,
			ThreadID:  "th",
			ActorID:   "agent",
			Timestamp: time.Now().UTC(),
			Payload: map[string]any{
				"model":          "no-tokens",
				"costUsd":        1.5,
				"costSource":     journal.UsageCostEstimated,
				"tokensReported": false,
			},
		},
		{
			Kind:      journal.EventUsageRecorded,
			ThreadID:  "th",
			ActorID:   "agent",
			Timestamp: time.Now().UTC(),
			Payload: map[string]any{
				"model":        "legacy-positive",
				"costUsd":      0.25,
				"inputTokens":  10,
				"outputTokens": 4,
			},
		},
	})
	require.NoError(t, err)

	recs := collectUsage(t, eng, 3, time.Time{}, time.Time{})
	require.Len(t, recs, 3)

	require.Equal(t, journal.UsageCostUnavailable, recs[0].CostSource)
	require.Zero(t, recs[0].CostUSD, "unpriced turns must never contribute cost")
	require.False(t, recs[0].Priced())
	require.True(t, recs[0].TokensReported, "positive legacy counts stay valid")
	require.Equal(t, int64(14), recs[0].InputTokens+recs[0].OutputTokens)

	require.Equal(t, journal.UsageCostEstimated, recs[1].CostSource)
	require.InDelta(t, 1.5, recs[1].CostUSD, 1e-9)
	require.False(t, recs[1].TokensReported)
	require.Zero(t, recs[1].InputTokens)
	require.Zero(t, recs[1].OutputTokens)

	require.Equal(t, journal.UsageCostUnavailable, recs[2].CostSource, "missing source means unavailable")
	require.Zero(t, recs[2].CostUSD)
	require.Equal(t, int64(14), recs[2].InputTokens+recs[2].OutputTokens)
}

func TestJournal_ScanUsagePropagatesCallbackError(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	_, err := eng.AppendBatchForUser(1, []journal.BatchEvent{usageBatch(time.Now().UTC(), "m", 1, 1, 1)})
	require.NoError(t, err)

	sentinel := errBoom{}
	err = eng.ScanUsage(1, time.Time{}, time.Time{}, func(journal.UsageRecord) error { return sentinel })
	require.ErrorIs(t, err, sentinel)
	require.Error(t, eng.ScanUsage(1, time.Time{}, time.Time{}, nil))
}

type errBoom struct{}

func (errBoom) Error() string { return "boom" }
