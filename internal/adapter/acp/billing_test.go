package acp

import (
	"context"
	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/store"
	"testing"
)

func TestSessionCostBaselines(t *testing.T) {
	c := &connClient{meta: &actor.AgentMeta{}}
	check := func(amount float64, reported bool, want float64) {
		t.Helper()
		turn := c.beginTurn(actor.RunRequest{})
		if amount >= 0 {
			require.NoError(t, c.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: sdk.SessionId(c.sessionIDValue()), Update: sdk.SessionUpdate{UsageUpdate: &sdk.SessionUsageUpdate{Cost: &sdk.Cost{Amount: amount, Currency: "USD"}}}}))
		}
		got := turn.snapshot()
		c.endTurn()
		require.Equal(t, reported, got.CostReported)
		require.InDelta(t, want, got.CostUSD, 1e-10)
	}
	c.installSession("restored", nil, nil, true)
	check(41, false, 0)
	check(41.25, true, .25)
	check(41.25, true, 0)
	check(-1, false, 0)
	check(45, false, 0)
	check(.01, false, 0)
	check(.03, true, .02)
	c.installSession("fresh", nil, nil, false)
	check(0, true, 0)
	check(.3, true, .3)
}
func TestPromptCacheNormalization(t *testing.T) {
	for _, tt := range []struct{ in, read, total, want int }{
		{1000, 800, 1050, 800}, {200, 800, 1050, 800}, {1000, -9, 1050, 0}, {1000, 2000, 1050, 1000},
	} {
		var res actor.RunResult
		applyPromptUsage(&res, &sdk.Usage{InputTokens: tt.in, OutputTokens: 50, TotalTokens: tt.total, CachedReadTokens: &tt.read})
		require.EqualValues(t, 1000, res.InputTokens)
		require.EqualValues(t, 50, res.OutputTokens)
		require.EqualValues(t, tt.want, res.CachedReadTokens)
	}
}

func TestCodexPromptUsageIsPerTurn(t *testing.T) {
	client := &connClient{meta: &actor.AgentMeta{}}
	client.installSession("restored", nil, nil, true)
	req := actor.RunRequest{Agent: &store.AgentRecord{ID: "codex-secondary", Backend: "codex"}}
	for _, input := range []int{1000, 1500, 300} {
		turn := client.beginTurn(req)
		result := turn.snapshot()
		cached := input / 2
		client.applyPromptUsageForTurn(turn, result, &sdk.Usage{
			InputTokens: input, OutputTokens: 50, TotalTokens: input + 50, CachedReadTokens: &cached,
		})
		require.True(t, result.TokenUsageReported)
		require.EqualValues(t, input, result.InputTokens)
		require.EqualValues(t, 50, result.OutputTokens)
		require.EqualValues(t, cached, result.CachedReadTokens)
		client.endTurn()
	}
}

func TestPromptUsageSessionTotalsBecomePerTurnDeltas(t *testing.T) {
	c := &connClient{meta: &actor.AgentMeta{}}
	c.installSession("restored", nil, nil, true)
	cache := 600
	first := c.beginTurn(actor.RunRequest{})
	firstResult := first.snapshot()
	c.applyPromptUsageForTurn(first, firstResult, &sdk.Usage{
		InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200, CachedReadTokens: &cache,
	})
	require.False(t, firstResult.TokenUsageReported)
	require.Zero(t, firstResult.InputTokens)
	c.endTurn()

	cache = 750
	second := c.beginTurn(actor.RunRequest{})
	secondResult := second.snapshot()
	c.applyPromptUsageForTurn(second, secondResult, &sdk.Usage{
		InputTokens: 1400, OutputTokens: 300, TotalTokens: 1700, CachedReadTokens: &cache,
	})
	require.True(t, secondResult.TokenUsageReported)
	require.EqualValues(t, 400, secondResult.InputTokens)
	require.EqualValues(t, 100, secondResult.OutputTokens)
	require.EqualValues(t, 150, secondResult.CachedReadTokens)
}

func TestPromptUsageCounterResetEstablishesNewBaseline(t *testing.T) {
	c := &connClient{meta: &actor.AgentMeta{}}
	first := c.beginTurn(actor.RunRequest{})
	firstResult := first.snapshot()
	applyPromptUsage(firstResult, &sdk.Usage{InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200})
	c.stateMu.Lock()
	c.sessionInputTokens, c.sessionOutputTokens = firstResult.InputTokens, firstResult.OutputTokens
	c.sessionTokensMissing = false
	c.stateMu.Unlock()
	c.endTurn()

	reset := c.beginTurn(actor.RunRequest{})
	resetResult := reset.snapshot()
	c.applyPromptUsageForTurn(reset, resetResult, &sdk.Usage{InputTokens: 50, OutputTokens: 10, TotalTokens: 60})
	require.False(t, resetResult.TokenUsageReported)
	c.endTurn()

	next := c.beginTurn(actor.RunRequest{})
	nextResult := next.snapshot()
	c.applyPromptUsageForTurn(next, nextResult, &sdk.Usage{InputTokens: 80, OutputTokens: 15, TotalTokens: 95})
	require.True(t, nextResult.TokenUsageReported)
	require.EqualValues(t, 30, nextResult.InputTokens)
	require.EqualValues(t, 5, nextResult.OutputTokens)
}

func TestResumedSessionCostUsesSecondReadingAsTurnDelta(t *testing.T) {
	c := &connClient{meta: &actor.AgentMeta{}}
	c.installSession("restored", nil, nil, true)
	turn := c.beginTurn(actor.RunRequest{})
	update := func(amount float64) {
		t.Helper()
		err := c.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: sdk.SessionId(c.sessionIDValue()), Update: sdk.SessionUpdate{
			UsageUpdate: &sdk.SessionUsageUpdate{Cost: &sdk.Cost{Amount: amount, Currency: "USD"}},
		}})
		require.NoError(t, err)
	}
	update(41)
	require.False(t, turn.snapshot().CostReported)
	update(41.5)
	result := turn.snapshot()
	require.True(t, result.CostReported)
	require.InDelta(t, .5, result.CostUSD, 1e-10)
}
