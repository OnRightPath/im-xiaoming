package acp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

func (c *connClient) setConfigOption(ctx context.Context, sid, id, value string) ([]actor.ConfigOption, error) {
	resp, err := c.rpc.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{
			SessionId: sdk.SessionId(sid),
			ConfigId:  sdk.SessionConfigId(id),
			Value:     sdk.SessionConfigValueId(value),
		},
	})
	if err != nil {
		return nil, err
	}
	return extractConfigOptions(resp.ConfigOptions), nil
}

type turnConfigOptionSpec struct {
	label              string
	optionID           string
	targetValue        string
	ignoreNotFound     bool
	resolveConfirmedID func(*actor.AgentMeta) string
	setAppliedLocked   func()
	updateMetaOnEmpty  bool
	requireExactMatch  bool
}

func (c *connClient) applyTurnConfigOption(
	ctx context.Context,
	acpSID string,
	meta *actor.AgentMeta,
	spec turnConfigOptionSpec,
	refreshMetaCache func() *actor.AgentMeta,
	handleConfigRPCErr func(kind, target string, rpcErr error) error,
) (*actor.AgentMeta, error) {
	updated, cfgErr := c.setConfigOption(ctx, acpSID, spec.optionID, spec.targetValue)
	if cfgErr != nil {
		if spec.ignoreNotFound && isMethodNotFoundErr(cfgErr) {
			return meta, nil
		}
		return nil, handleConfigRPCErr(spec.label, spec.targetValue, cfgErr)
	}
	if len(updated) > 0 {
		c.stateMu.Lock()
		c.applyConfigOptionsLocked(updated)
		confirmedID := spec.optionID
		if spec.resolveConfirmedID != nil {
			if cid := spec.resolveConfirmedID(c.meta); cid != "" {
				confirmedID = cid
			}
		}
		confirmed := findConfigOptionCurrentValue(c.meta, confirmedID)
		if confirmed == "" && spec.setAppliedLocked != nil {
			spec.setAppliedLocked()
		}
		c.stateMu.Unlock()
		meta = refreshMetaCache()
		if spec.requireExactMatch {
			if confirmed != spec.targetValue {
				return nil, fmt.Errorf("acp rejected %s %q", spec.label, spec.targetValue)
			}
		} else if confirmed != "" && confirmed != spec.targetValue {
			return nil, fmt.Errorf("acp set %s %q rejected: session remains on %q", spec.label, spec.targetValue, confirmed)
		}
		return meta, nil
	}
	if spec.setAppliedLocked != nil {
		c.stateMu.Lock()
		spec.setAppliedLocked()
		c.stateMu.Unlock()
	}
	if spec.updateMetaOnEmpty {
		c.updateConfigOptionCurrentValue(spec.optionID, spec.targetValue)
		meta = refreshMetaCache()
	}
	return meta, nil
}

func (a *Adapter) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	if req.Tenant == nil {
		return nil, tenant.ErrUnauthenticated
	}
	if req.Agent == nil {
		return nil, errors.New("agent required")
	}
	if req.Agent.IsIsolated() {
		if !req.Tenant.IsAdmin() || req.IsolationRevision == "" || req.ACPSessionID != "" {
			return nil, tenant.ErrForbidden
		}
		switch req.Profile {
		case actor.ProfileChat:
			if (req.Files == nil) == (req.Guest == nil) || req.Guest != nil && req.Guest.Check == nil {
				return nil, tenant.ErrForbidden
			}
		case actor.ProfileTitle:
			if req.Files != nil || req.Guest != nil || req.AutoApprove || req.FreshSessionPrompt != "" {
				return nil, tenant.ErrForbidden
			}
		default:
			return nil, tenant.ErrForbidden
		}
	}
	start := time.Now()
	l, err := a.prepareLaunch(ctx, req)
	if err != nil {
		return nil, err
	}
	key := l.key
	if req.Profile == actor.ProfileChat && req.Tenant.IsAdmin() && !req.Agent.IsIsolated() {
		a.waitForWarmup(ctx, l)
	}
	c, acpSID, freshSession, err := a.openSession(ctx, req, l, false)
	if err != nil {
		return nil, err
	}
	clean := false
	defer func() {
		a.release(key, c, ctx.Err() == nil && (clean || c.pinned))
	}()

	if l.revision != "" {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go a.maintainSharedAuth(watchCtx, req.Tenant, req.Agent, l, c)
	}

	refreshMetaCache := func() *actor.AgentMeta {
		snap := c.snapshotMeta()
		a.publishLive(l, c, snap)
		return snap
	}
	c.pinned = true // rejected configuration may only be retried by this session

	// Cache fresh metadata from live connection.
	meta := refreshMetaCache()

	handleConfigRPCErr := func(kind, target string, rpcErr error) error {
		if ctx.Err() != nil {
			a.evictIfSame(key, c)
			c.close()
			return ctx.Err()
		}
		if !c.isAlive() {
			a.evictIfSame(key, c)
			c.close()
		}
		return fmt.Errorf("acp set %s %q: %w", kind, target, rpcErr)
	}

	stopCfgWatch := c.watchCancel(ctx, a.cancelGrace(), func() {
		a.evictIfSame(key, c)
		c.close()
	})
	cfgWatchActive := true
	endCfgWatch := func() {
		if cfgWatchActive {
			cfgWatchActive = false
			stopCfgWatch()
		}
	}
	defer endCfgWatch()

	curMode, curModel, _ := c.appliedConfig()
	effectiveMode := curMode
	if effectiveMode == "" {
		effectiveMode = meta.CurrentMode
	}
	if req.Mode != "" && req.Mode != effectiveMode {
		hasModes := len(meta.Modes) > 0 || meta.CurrentMode != ""
		if _, modeErr := c.rpc.SetSessionMode(ctx, sdk.SetSessionModeRequest{
			SessionId: sdk.SessionId(acpSID),
			ModeId:    sdk.SessionModeId(req.Mode),
		}); modeErr != nil {
			if !(!hasModes && isMethodNotFoundErr(modeErr)) {
				endCfgWatch()
				return nil, handleConfigRPCErr("mode", req.Mode, modeErr)
			}
		} else {
			c.setAppliedMode(req.Mode)
			meta = refreshMetaCache()
		}
	}

	req.Model = resolveMiniMaxModel(req.Agent, meta, req.Model)
	if req.Model != "" {
		modelOptID := findModelConfigOptionID(meta)
		hasModelOption := modelOptID != ""
		targetModelConfigID := modelOptID
		if targetModelConfigID == "" {
			targetModelConfigID = "model"
		}
		effectiveModel := curModel
		if effectiveModel == "" && modelOptID != "" {
			effectiveModel = findConfigOptionCurrentValue(meta, modelOptID)
		}
		if req.Model != effectiveModel {
			meta, err = c.applyTurnConfigOption(ctx, acpSID, meta, turnConfigOptionSpec{
				label:              "model",
				optionID:           targetModelConfigID,
				targetValue:        req.Model,
				ignoreNotFound:     !hasModelOption,
				resolveConfirmedID: findModelConfigOptionID,
				setAppliedLocked:   func() { c.appliedModel = req.Model },
				updateMetaOnEmpty:  hasModelOption,
			}, refreshMetaCache, handleConfigRPCErr)
			if err != nil {
				endCfgWatch()
				return nil, err
			}
		}
	}

	if req.ThinkingEffort != "" {
		if effortID := findEffortConfigOptionID(meta); effortID != "" {
			_, _, curEffort := c.appliedConfig()
			effectiveEffort := curEffort
			if effectiveEffort == "" {
				effectiveEffort = findConfigOptionCurrentValue(meta, effortID)
			}
			if req.ThinkingEffort != effectiveEffort {
				meta, err = c.applyTurnConfigOption(ctx, acpSID, meta, turnConfigOptionSpec{
					label:             "thinking effort",
					optionID:          effortID,
					targetValue:       req.ThinkingEffort,
					setAppliedLocked:  func() { c.appliedEffort = req.ThinkingEffort },
					updateMetaOnEmpty: true,
				}, refreshMetaCache, handleConfigRPCErr)
				if err != nil {
					endCfgWatch()
					return nil, err
				}
			}
		}
	} else if req.Profile == actor.ProfileTitle {
		// Best-effort: lower thinking effort to the fastest advertised level for title
		// generation so slow high-reasoning defaults do not trigger title timeouts.
		if effortID, targetEffort := lowestEffortOption(meta); effortID != "" && targetEffort != "" {
			_, _, curEffort := c.appliedConfig()
			effectiveEffort := curEffort
			if effectiveEffort == "" {
				effectiveEffort = findConfigOptionCurrentValue(meta, effortID)
			}
			if targetEffort != effectiveEffort {
				updatedMeta, optErr := c.applyTurnConfigOption(ctx, acpSID, meta, turnConfigOptionSpec{
					label:             "thinking effort",
					optionID:          effortID,
					targetValue:       targetEffort,
					ignoreNotFound:    true,
					setAppliedLocked:  func() { c.appliedEffort = targetEffort },
					updateMetaOnEmpty: true,
				}, refreshMetaCache, handleConfigRPCErr)
				if optErr == nil {
					meta = updatedMeta
				} else if ctx.Err() != nil {
					endCfgWatch()
					return nil, ctx.Err()
				} else if !c.isAlive() {
					endCfgWatch()
					return nil, optErr
				}
			}
		}
	}
	// Codex advertises fast-mode only for eligible models.
	const speedID = "fast-mode"
	if live := findConfigOptionCurrentValue(meta, speedID); req.FastMode != "" && live != "" && live != req.FastMode {
		meta, err = c.applyTurnConfigOption(ctx, acpSID, meta, turnConfigOptionSpec{
			label:             speedID,
			optionID:          speedID,
			targetValue:       req.FastMode,
			updateMetaOnEmpty: true,
			requireExactMatch: true,
		}, refreshMetaCache, handleConfigRPCErr)
		if err != nil {
			endCfgWatch()
			return nil, err
		}
	}
	endCfgWatch()

	// Some agents reset the model when applying a reasoning preset. Verify
	// the final effective settings before submitting a potentially billable prompt.
	finalMode, finalModel, finalEffort := c.appliedConfig()
	if req.Model != "" && finalModel != "" && finalModel != req.Model {
		return nil, fmt.Errorf("acp requested model %q but session switched to %q", req.Model, finalModel)
	}
	if req.Mode != "" && finalMode != "" && finalMode != req.Mode {
		return nil, fmt.Errorf("acp requested mode %q but session switched to %q", req.Mode, finalMode)
	}
	if req.ThinkingEffort != "" && finalEffort != "" && finalEffort != req.ThinkingEffort {
		return nil, fmt.Errorf("acp requested thinking effort %q but session switched to %q", req.ThinkingEffort, finalEffort)
	}
	c.pinned = false
	err = req.SelectSessionPrompt(ctx, freshSession)
	if err != nil {
		return nil, fmt.Errorf("prepare session prompt: %w", err)
	}
	turn := c.beginTurn(req)
	defer c.endTurn()

	promptText := req.Prompt
	if turn.codexPlan != nil {
		promptText = codexPlanGuide + "\n\n" + promptText
	}

	stopPromptWatch := c.watchCancel(ctx, a.cancelGrace(), func() {
		a.evictIfSame(key, c)
		c.close()
	})
	resp, err := c.rpc.Prompt(ctx, sdk.PromptRequest{
		SessionId: sdk.SessionId(acpSID),
		Prompt:    []sdk.ContentBlock{sdk.TextBlock(promptText)},
	})
	var stopReason string
	if err == nil {
		stopReason, err = turn.lifecycle.finish(ctx, resp.StopReason, c.rpc.Done(), req.OnEvent)
	}
	stopPromptWatch()
	c.flushStream()
	if err == nil && stopReason == "end_turn" && req.Agent.Backend == "antigravity" && resp.Usage == nil {
		turn.mu.Lock()
		if turn.agyExpired {
			err = errors.New("Antigravity 登录已过期")
		}
		if turn.agyDenied {
			err = errors.New("Antigravity 拒绝了模型请求（403 PERMISSION_DENIED），请检查账号授权和模型权限")
		}
		turn.mu.Unlock()
	}
	if err != nil {
		c.endTurn()
		// Always evict and close on error (including cancellation) so late notifications
		// from an interrupted prompt can never contaminate a subsequent turn.
		a.evictIfSame(key, c)
		c.close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if d := LookupProvider(req.Agent); d != nil && d.ID == "minimax" && strings.Contains(strings.ToLower(err.Error()), "401 invalid api key") {
			return nil, fmt.Errorf("MiniMax 拒绝了 API 密钥，请检查自带密钥配置，或在账号设置中重新登录 MiniMax Code (401)")
		}
		return nil, fmt.Errorf("acp prompt: %w", err)
	}
	result := turn.snapshot()

	c.applyPromptUsageForTurn(turn, result, resp.Usage)
	result.ACPSessionID = acpSID
	result.StopReason = stopReason
	if c.guest != nil {
		result.ACPSessionID = ""
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if req.Profile == actor.ProfileChat && stopReason == "end_turn" && (req.Guest == nil || req.Guest.Launch.Access == runner.Copy) {
			result.Changes, err = c.guest.Collect()
			if err != nil {
				return nil, err
			}
		}
	}
	result.DurationMs = time.Since(start).Milliseconds()
	result.Meta = refreshMetaCache()
	clean = stopReason == "end_turn"
	return result, nil
}

func (c *connClient) applyPromptUsageForTurn(turn *turnTrack, result *actor.RunResult, usage *sdk.Usage) {
	if usage == nil {
		return
	}
	var totals actor.RunResult
	applyPromptUsage(&totals, usage)

	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.turn != turn {
		return
	}
	if provider := LookupProvider(turn.req.Agent); provider != nil && provider.ID == "codex" {
		result.InputTokens = totals.InputTokens
		result.OutputTokens = totals.OutputTokens
		result.CachedReadTokens = totals.CachedReadTokens
		result.TokenUsageReported = true
		return
	}
	if !turn.tokenBaseMissing && totals.InputTokens >= turn.tokenBaseInput && totals.OutputTokens >= turn.tokenBaseOutput {
		result.InputTokens = totals.InputTokens - turn.tokenBaseInput
		result.OutputTokens = totals.OutputTokens - turn.tokenBaseOutput
		result.CachedReadTokens = max(0, totals.CachedReadTokens-turn.tokenBaseCached)
		result.CachedReadTokens = min(result.InputTokens, result.CachedReadTokens)
		result.TokenUsageReported = true
	}
	c.sessionInputTokens = totals.InputTokens
	c.sessionOutputTokens = totals.OutputTokens
	c.sessionCachedTokens = totals.CachedReadTokens
	c.sessionTokensMissing = false
}

func applyPromptUsage(result *actor.RunResult, u *sdk.Usage) {
	if u == nil {
		return
	}
	in, out := max(0, u.InputTokens), max(0, u.OutputTokens)
	if u.CachedReadTokens != nil && *u.CachedReadTokens > 0 {
		read := *u.CachedReadTokens
		if u.TotalTokens >= out && u.TotalTokens-out >= in && u.TotalTokens-out-in == read {
			in += read
		}
		result.CachedReadTokens = int64(min(read, in))
	}
	result.InputTokens = int64(in)
	result.OutputTokens = int64(out)
}

func isMethodNotFoundErr(err error) bool {
	var reqErr *sdk.RequestError
	return errors.As(err, &reqErr) && reqErr.Code == -32601
}

func modelConfigOption(m *actor.AgentMeta) *actor.ConfigOption {
	if m == nil {
		return nil
	}
	var byCategory *actor.ConfigOption
	for i := range m.ConfigOptions {
		opt := &m.ConfigOptions[i]
		if opt.ID == "model" {
			return opt
		}
		if opt.Category == "model" && byCategory == nil {
			byCategory = opt
		}
	}
	return byCategory
}

func findModelConfigOptionID(m *actor.AgentMeta) string {
	if opt := modelConfigOption(m); opt != nil {
		return opt.ID
	}
	return ""
}

func findEffortConfigOptionID(m *actor.AgentMeta) string {
	if opt := effortConfigOption(m); opt != nil {
		return opt.ID
	}
	return ""
}

func effortConfigOption(m *actor.AgentMeta) *actor.ConfigOption {
	if m == nil {
		return nil
	}
	for i := range m.ConfigOptions {
		if m.ConfigOptions[i].Category == "thought_level" {
			return &m.ConfigOptions[i]
		}
	}
	for _, cid := range []string{"thought_level", "reasoning_effort", "thinking_effort", "effort"} {
		for i := range m.ConfigOptions {
			if m.ConfigOptions[i].ID == cid {
				return &m.ConfigOptions[i]
			}
		}
	}
	return nil
}

func lowestEffortOption(m *actor.AgentMeta) (optionID, value string) {
	opt := effortConfigOption(m)
	if opt == nil || len(opt.Options) == 0 {
		return "", ""
	}
	for _, wanted := range []string{"none", "off", "disabled", "minimal", "low", "fast"} {
		for _, choice := range opt.Options {
			if strings.EqualFold(strings.TrimSpace(choice.Value), wanted) {
				return opt.ID, choice.Value
			}
		}
	}
	return "", ""
}

func findConfigOptionCurrentValue(m *actor.AgentMeta, id string) string {
	if m == nil || id == "" {
		return ""
	}
	for _, opt := range m.ConfigOptions {
		if opt.ID == id {
			return opt.CurrentValue
		}
	}
	return ""
}

// Older MiniMax selections bundled the thinking variant into the model ID.
func resolveMiniMaxModel(ag *store.AgentRecord, meta *actor.AgentMeta, model string) string {
	if !strings.HasPrefix(model, "m:minimax:") || !strings.HasSuffix(model, ":v:thinking") {
		return model
	}
	if d := LookupProvider(ag); d == nil || d.ID != "minimax" {
		return model
	}
	canonical := "minimax/" + strings.TrimSuffix(strings.TrimPrefix(model, "m:minimax:"), ":v:thinking")
	if opt := modelConfigOption(meta); opt != nil {
		for _, choice := range opt.Options {
			if choice.Value == model {
				return model
			}
		}
		if opt.CurrentValue == canonical || slices.ContainsFunc(opt.Options, func(v actor.OptionChoice) bool { return v.Value == canonical }) {
			return canonical
		}
	}
	return model
}
