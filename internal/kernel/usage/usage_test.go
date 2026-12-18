package usage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/usage"
	"im-xiaoming/internal/store"
)

type fakeScanner struct {
	records map[int64][]journal.UsageRecord
	err     map[int64]error
	seen    map[int64][2]time.Time
}

func (f *fakeScanner) ScanUsage(userID int64, since, until time.Time, fn func(journal.UsageRecord) error) error {
	if f.seen == nil {
		f.seen = map[int64][2]time.Time{}
	}
	f.seen[userID] = [2]time.Time{since, until}
	if err := f.err[userID]; err != nil {
		return err
	}
	for _, rec := range f.records[userID] {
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
	return nil
}

func rec(ts time.Time, actor, model string, cost float64, in, out int64) journal.UsageRecord {
	return journal.UsageRecord{
		ActorID:        actor,
		Model:          model,
		CostUSD:        cost,
		CostSource:     journal.UsageCostReported,
		InputTokens:    in,
		OutputTokens:   out,
		TokensReported: true,
		Timestamp:      ts,
	}
}

func TestParseRangeDefaultsAndRejectsUnknown(t *testing.T) {
	for _, raw := range []string{"", "24h", " 7D ", "30d", "all"} {
		_, ok := usage.ParseRange(raw)
		require.True(t, ok, raw)
	}
	r, ok := usage.ParseRange("")
	require.True(t, ok)
	require.Equal(t, usage.Range24h, r)
	_, ok = usage.ParseRange("90d")
	require.False(t, ok)

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	require.Equal(t, now.Add(-24*time.Hour), usage.Range24h.Since(now))
	require.Equal(t, now.Add(-7*24*time.Hour), usage.Range7d.Since(now))
	require.Equal(t, now.Add(-30*24*time.Hour), usage.Range30d.Since(now))
	require.True(t, usage.RangeAll.Since(now).IsZero())
}

func TestBuildAggregatesUsersAgentsModelsAndDays(t *testing.T) {
	now := time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)
	sc := &fakeScanner{records: map[int64][]journal.UsageRecord{
		1: {
			rec(now.Add(-1*time.Hour), "codex", "gpt-5", 2.0, 100, 20),
			rec(now.Add(-2*time.Hour), "kimi", "kimi-k2", 1.0, 50, 10),
			rec(now.Add(-30*time.Hour), "codex", "gpt-5", 9.0, 900, 90), // outside 24h window
		},
		2: {
			{
				ActorID:    "codex",
				Model:      "",
				CostSource: journal.UsageCostUnavailable,
				CostUSD:    77,
				Timestamp:  now.Add(-3 * time.Hour),
			},
		},
		3: {
			rec(now.Add(-4*time.Hour), "codex", "gpt-5", 5.0, 10, 5),
		},
	}}
	users := []*store.UserRecord{
		{ID: 1, Username: "alice", DisplayName: "Alice", Role: "admin"},
		{ID: 2, Username: "bob", DisplayName: "Bob", Role: "user", QuotaLimitDay: 5},
		{ID: 3, Username: "carol", DisplayName: "Carol", Role: "user"},
	}

	rep := usage.Build(sc, users, map[string]string{"codex": "Codex CLI"}, usage.Range24h, now)

	require.Equal(t, usage.Range24h, rep.Range)
	require.NotNil(t, rep.Since)
	require.Equal(t, now.Add(-24*time.Hour), *rep.Since)
	require.Equal(t, now, rep.Until)
	require.Len(t, rep.Users, 3)

	// Users are ranked by cost; the 30h-old turn must not leak into the 24h window.
	require.Equal(t, []string{"carol", "alice", "bob"}, []string{rep.Users[0].Username, rep.Users[1].Username, rep.Users[2].Username})
	alice := rep.Users[1]
	require.InDelta(t, 3.0, alice.Totals.CostUSD, 1e-9)
	require.Equal(t, int64(2), alice.Totals.Turns)
	require.Equal(t, int64(150), alice.Totals.InputTokens)
	require.Equal(t, int64(30), alice.Totals.OutputTokens)
	require.Zero(t, alice.Totals.UnpricedTurns)
	require.Len(t, alice.ByAgent, 2)
	require.Equal(t, "codex", alice.ByAgent[0].Key)
	require.Equal(t, "Codex CLI", alice.ByAgent[0].Name)
	require.Equal(t, "kimi", alice.ByAgent[1].Key)
	require.Len(t, alice.ByModel, 2)
	require.Equal(t, "gpt-5", alice.ByModel[0].Key)

	// Unpriced turns contribute no cost but are surfaced explicitly.
	bob := rep.Users[2]
	require.Zero(t, bob.Totals.CostUSD)
	require.Equal(t, int64(1), bob.Totals.UnpricedTurns)
	require.Equal(t, int64(1), bob.Totals.UnknownTokenTurns)
	require.Equal(t, "unknown", bob.ByModel[0].Key)
	require.Equal(t, 5.0, bob.QuotaLimitDay)

	// Report totals equal the sum of priced turns across users.
	require.InDelta(t, 8.0, rep.Totals.CostUSD, 1e-9)
	require.Equal(t, int64(4), rep.Totals.Turns)
	require.Equal(t, int64(1), rep.Totals.UnpricedTurns)
	require.Len(t, rep.Daily, 1)
	require.Equal(t, now.Format("2006-01-02"), rep.Daily[0].Date)

	// Every user is scanned with the requested window.
	for _, id := range []int64{1, 2, 3} {
		require.Equal(t, now.Add(-24*time.Hour), sc.seen[id][0])
		require.Equal(t, now, sc.seen[id][1])
	}
}

func TestBuildIsolatesBrokenTenantJournal(t *testing.T) {
	now := time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)
	sc := &fakeScanner{
		records: map[int64][]journal.UsageRecord{2: {rec(now.Add(-time.Hour), "codex", "gpt-5", 1.0, 1, 1)}},
		err:     map[int64]error{1: errors.New("journal locked")},
	}
	users := []*store.UserRecord{
		{ID: 1, Username: "broken"},
		{ID: 2, Username: "healthy"},
		{ID: 3, Username: "idle"},
	}

	rep := usage.Build(sc, users, nil, usage.RangeAll, now)
	require.Len(t, rep.Users, 3)
	require.Nil(t, rep.Since, "all-time reports carry no lower bound")

	var broken, healthy usage.UserStat
	for _, u := range rep.Users {
		switch u.Username {
		case "broken":
			broken = u
		case "healthy":
			healthy = u
		}
	}
	require.Equal(t, "journal locked", broken.Error)
	require.Zero(t, broken.Totals.Turns)
	require.Empty(t, healthy.Error)
	require.InDelta(t, 1.0, healthy.Totals.CostUSD, 1e-9)
	require.InDelta(t, 1.0, rep.Totals.CostUSD, 1e-9)
}

func TestBuildFoldsLargeBreakdownsIntoOtherRow(t *testing.T) {
	now := time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC)
	var recs []journal.UsageRecord
	for i := 0; i < 25; i++ {
		recs = append(recs, rec(now.Add(-time.Hour), string(rune('a'+i)), "m", float64(i+1), 1, 1))
	}
	sc := &fakeScanner{records: map[int64][]journal.UsageRecord{1: recs}}

	rep := usage.Build(sc, []*store.UserRecord{{ID: 1, Username: "heavy"}}, nil, usage.Range24h, now)
	require.Len(t, rep.Users, 1)
	rows := rep.Users[0].ByAgent
	require.Len(t, rows, 21)
	require.True(t, rows[20].Other)
	require.Equal(t, "other", rows[20].Key)
	require.Equal(t, int64(5), rows[20].Turns, "the five cheapest agents fold into the other row")
	require.InDelta(t, 15.0, rows[20].CostUSD, 1e-9, "costs 1..5 fold into the other row")

	var sum float64
	var turns int64
	for _, r := range rows {
		sum += r.CostUSD
		turns += r.Turns
	}
	require.InDelta(t, rep.Users[0].Totals.CostUSD, sum, 1e-9, "breakdown rows must sum to the user total")
	require.Equal(t, rep.Users[0].Totals.Turns, turns)
}
