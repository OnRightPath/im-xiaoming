package actor

import (
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestBillingPrecedenceAndReplay(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertPricing(&store.PricingRecord{ModelPattern: "test-model", InputPerM: 10, CachePerM: 1, OutputPerM: 20, PerTurn: .01}))
	j := journal.NewEngine(dir)
	defer j.Close()
	r := &Runtime{control: ctrl, journal: j}
	res := &RunResult{InputTokens: 1000000, CachedReadTokens: 800000, OutputTokens: 100000}
	u := r.turnUsage("th", "agent", "test-model", res)
	require.Equal(t, projection.CostEstimated, u.CostSource)
	require.InDelta(t, 4.81, u.CostUSD, 1e-9)
	tc := &tenant.Context{UserID: 1}
	ag := &store.AgentRecord{ID: "agent", DefaultModel: "test-model"}
	r.recordSideUsage(tc, "ws", "th", ag, res)
	res.CostReported = true
	free := r.turnUsage("th", "agent", "test-model", res)
	require.Equal(t, projection.CostReported, free.CostSource)
	require.Zero(t, free.CostUSD)
	log := turnJournal{engine: j, userID: 1, threadID: "th", workspaceID: "ws", turnID: "turn", actorID: "agent"}
	require.NoError(t, log.complete("done", free, 0, 0, nil))
	res.CostUSD = .25
	r.recordSideUsage(tc, "ws", "th", ag, res)
	missing := r.turnUsage("th", "agent", "test-model", &RunResult{ContextUsed: 506393})
	require.Equal(t, projection.CostUnavailable, missing.CostSource)
	_, err = j.Append(tc, journal.EventUsageRecorded, "ws", "th", "missing", "agent", missing)
	require.NoError(t, err)
	p := projection.NewEngine(j)
	defer p.Close()
	st, err := p.StateFor(1)
	require.NoError(t, err)
	b := st.Bootstrap()
	require.Len(t, b.RecentUsage, 4)
	require.EqualValues(t, 800000, b.RecentUsage[0].CachedReadTokens)
	require.Equal(t, "reported", b.RecentUsage[1].CostSource)
	require.EqualValues(t, 1, b.Usage.UnpricedTurns)
	require.EqualValues(t, 4, b.Usage.TurnsTotal)
	require.EqualValues(t, 3300000, b.Usage.TokensTotal)
	require.InDelta(t, 5.06, b.Usage.CostTotalUSD, 1e-9)
	require.InDelta(t, 5.06, b.Usage.CostDayUSD, 1e-9)
}
