package actor

import "im-xiaoming/internal/kernel/projection"

// All actors use the same precedence. ACP amounts are session deltas, while
// catalog estimates are equivalent model costs, not subscription charges.
func (r *Runtime) turnUsage(threadID, actorID, model string, res *RunResult) projection.UsageEntry {
	if confirmed := effectiveModelFromMeta(res.Meta); confirmed != "" {
		model = confirmed
	}
	u := projection.UsageEntry{ThreadID: threadID, ActorID: actorID, Model: model, InputTokens: res.InputTokens,
		OutputTokens: res.OutputTokens, CachedReadTokens: res.CachedReadTokens,
		TokensReported: res.TokenUsageReported || res.InputTokens > 0 || res.OutputTokens > 0,
		DurationMs:     res.DurationMs, CostSource: projection.CostUnavailable}
	if res.CostReported || res.CostUSD > 0 {
		u.CostUSD, u.CostSource = res.CostUSD, projection.CostReported
	} else if r.control != nil {
		if cost, ok := r.control.QuoteUsageUSD(model, u.InputTokens, u.OutputTokens, u.CachedReadTokens); ok {
			u.CostUSD, u.CostSource = cost, projection.CostEstimated
		}
	}
	return u
}
