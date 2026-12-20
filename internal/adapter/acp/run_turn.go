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

// ProbeAgent connects to an ACP agent once, captures its real live models, modes,
// and config options, caches them, and keeps no dangling subprocess.
func (a *Adapter) ProbeAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd, model, threadID string) (*actor.AgentMeta, error) {
	if ag == nil {
		return nil, errors.New("agent required")
	}
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	binding := ""
	if a.agentAuth != nil {
		binding = a.agentAuth.binding(tc, ag)
	}
	key := agentMetaKey(tc, ag.ID)
	if profile, ok := a.isolatedProfile(ag.SandboxID()); ok && profile.KVM != nil {
		cwd = runner.Workdir
	}
	dir := sessionCWD(tc, cwd)
	a.mu.Lock()
	if a.authChanging[binding] {
		a.mu.Unlock()
		return nil, ErrAuthBusy
	}
	epoch := a.authEpoch[binding]
	cached, ok := a.metaCache[key]
	live := a.conns[poolKey{userID: tc.UserID, threadID: threadID, agentID: ag.ID}]
	a.mu.Unlock()
	cacheMatches := ok && cached.cwd == dir && cached.binding == binding
	if opt := modelConfigOption(cached.meta); opt != nil && model != "" && opt.CurrentValue != model {
		cacheMatches = false
	}
	if threadID != "" && live != nil && live.authBinding == binding && sessionCWD(tc, live.cwd) == dir && live.isAlive() {
		meta := live.snapshotMeta()
		if opt := modelConfigOption(meta); model == "" || opt == nil || opt.CurrentValue == model {
			if meta.Commands == nil && cacheMatches {
				meta.Commands = cached.meta.Commands
			}
			return meta, nil
		}
	}
	if cacheMatches {
		return cached.meta, nil
	}
	if profile, ok := a.isolatedProfile(ag.SandboxID()); ok && profile.KVM != nil {
		return &actor.AgentMeta{AgentID: ag.ID}, nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req := actor.RunRequest{
		Tenant:   tc,
		ThreadID: "probe-" + ag.ID,
		Agent:    ag,
		CWD:      cwd,
	}
	c, err := a.spawnConn(probeCtx, req, false)
	if err != nil {
		return nil, err
	}
	defer c.close()

	ready := make(chan struct{})
	c.stateMu.Lock()
	c.commandsReady = ready
	c.stateMu.Unlock()
	sid, _, err := c.ensureSession(probeCtx, req)
	if err != nil {
		return nil, err
	}
	meta := c.snapshotMeta()
	meta.AgentID = ag.ID

	// Some agents advertise reasoning levels only for the session's current
	// model. Select the requested model on this disposable session before
	// publishing its options. Never send a prompt or change a live thread.
	if opt := modelConfigOption(meta); opt != nil && model != "" && opt.CurrentValue != model &&
		slices.ContainsFunc(opt.Options, func(v actor.OptionChoice) bool { return v.Value == model }) {
		updated, err := c.setConfigOption(probeCtx, sid, opt.ID, model)
		if probeCtx.Err() != nil {
			return nil, probeCtx.Err()
		}
		// Keep the model picker usable even when a provider rejects a stale selection.
		if err == nil && len(updated) > 0 {
			meta.ConfigOptions = updated
		}
	}

	select {
	case <-ready:
	case <-probeCtx.Done():
		return nil, probeCtx.Err()
	case <-time.After(250 * time.Millisecond):
	}
	meta.Commands = c.snapshotMeta().Commands

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authChanging[binding] || a.authEpoch[binding] != epoch {
		return nil, ErrAuthBusy
	}
	a.metaCache[key] = cachedAgentMeta{cwd: dir, binding: binding, meta: meta}
	return meta, nil
}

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
	key := poolKey{userID: req.Tenant.UserID, threadID: req.ThreadID, agentID: req.Agent.ID}
	c, err := a.acquireConn(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() {
		c.touch()
		if c.inFlight.Add(-1) == 0 && (c.guest != nil || c.privacyActive != a.privacyEnabledFor(req.Tenant)) {
			a.evictIfSame(key, c)
			c.close()
		}
	}()

	if sharedProvider(req.Tenant, req.Agent, a.NonAdminAuthPolicy()) != nil {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go a.maintainSharedAuth(watchCtx, req.Tenant, req.Agent)
	}

	stopSessWatch := c.watchCancel(ctx, a.cancelGrace(), func() {
		a.evictIfSame(key, c)
		c.close()
	})
	acpSID, freshSession, err := c.ensureSession(ctx, req)
	stopSessWatch()
	if err != nil {
		a.evictIfSame(key, c)
		c.close()
		return nil, err
	}

	refreshMetaCache := func() *actor.AgentMeta {
		snap := c.snapshotMeta()
		snap.AgentID = req.Agent.ID
		a.mu.Lock()
		if a.conns[key] == c {
			cacheKey := agentMetaKey(req.Tenant, req.Agent.ID)
			dir := sessionCWD(req.Tenant, req.CWD)
			shared := *snap
			shared.Commands = nil
			if old := a.metaCache[cacheKey]; old.cwd == dir && old.binding == c.authBinding && old.meta != nil {
				shared.Commands = old.meta.Commands
			}
			a.metaCache[cacheKey] = cachedAgentMeta{
				cwd: dir, binding: c.authBinding, meta: &shared,
			}
		}
		a.mu.Unlock()
		return snap
	}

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
			updated, cfgErr := c.setConfigOption(ctx, acpSID, targetModelConfigID, req.Model)
			if cfgErr != nil {
				if !(!hasModelOption && isMethodNotFoundErr(cfgErr)) {
					endCfgWatch()
					return nil, handleConfigRPCErr("model", req.Model, cfgErr)
				}
			} else if len(updated) > 0 {
				c.stateMu.Lock()
				c.meta.ConfigOptions = updated
				confirmedID := findModelConfigOptionID(c.meta)
				if confirmedID == "" {
					confirmedID = targetModelConfigID
				}
				confirmedModel := findConfigOptionCurrentValue(c.meta, confirmedID)
				if confirmedModel != "" {
					c.appliedModel = confirmedModel
				} else {
					c.appliedModel = req.Model
				}
				if effID := findEffortConfigOptionID(c.meta); effID != "" {
					if liveEff := findConfigOptionCurrentValue(c.meta, effID); liveEff != "" {
						c.appliedEffort = liveEff
					}
				}
				c.stateMu.Unlock()
				meta = refreshMetaCache()
				if confirmedModel != "" && confirmedModel != req.Model {
					endCfgWatch()
					return nil, fmt.Errorf("acp set model %q rejected: session remains on %q", req.Model, confirmedModel)
				}
			} else {
				c.setAppliedModel(req.Model)
				if hasModelOption {
					c.updateConfigOptionCurrentValue(modelOptID, req.Model)
					meta = refreshMetaCache()
				}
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
				updated, effErr := c.setConfigOption(ctx, acpSID, effortID, req.ThinkingEffort)
				if effErr != nil {
					endCfgWatch()
					return nil, handleConfigRPCErr("thinking effort", req.ThinkingEffort, effErr)
				}
				if len(updated) > 0 {
					c.stateMu.Lock()
					c.meta.ConfigOptions = updated
					confirmedEffort := findConfigOptionCurrentValue(c.meta, effortID)
					if confirmedEffort != "" {
						c.appliedEffort = confirmedEffort
					} else {
						c.appliedEffort = req.ThinkingEffort
					}
					if mID := findModelConfigOptionID(c.meta); mID != "" {
						if liveModel := findConfigOptionCurrentValue(c.meta, mID); liveModel != "" {
							c.appliedModel = liveModel
						}
					}
					c.stateMu.Unlock()
					meta = refreshMetaCache()
					if confirmedEffort != "" && confirmedEffort != req.ThinkingEffort {
						endCfgWatch()
						return nil, fmt.Errorf("acp set thinking effort %q rejected: session remains on %q", req.ThinkingEffort, confirmedEffort)
					}
				} else {
					c.setAppliedEffort(req.ThinkingEffort)
					c.updateConfigOptionCurrentValue(effortID, req.ThinkingEffort)
					meta = refreshMetaCache()
				}
			}
		}
	}
	// Codex advertises fast-mode only for eligible models.
	const speedID = "fast-mode"
	if live := findConfigOptionCurrentValue(meta, speedID); req.FastMode != "" && live != "" && live != req.FastMode {
		updated, err := c.setConfigOption(ctx, acpSID, speedID, req.FastMode)
		if err != nil {
			endCfgWatch()
			return nil, handleConfigRPCErr(speedID, req.FastMode, err)
		}
		if len(updated) > 0 {
			c.stateMu.Lock()
			c.meta.ConfigOptions = updated
			if model := findConfigOptionCurrentValue(c.meta, findModelConfigOptionID(c.meta)); model != "" {
				c.appliedModel = model
			}
			if effort := findConfigOptionCurrentValue(c.meta, findEffortConfigOptionID(c.meta)); effort != "" {
				c.appliedEffort = effort
			}
			c.stateMu.Unlock()
			meta = refreshMetaCache()
			if findConfigOptionCurrentValue(meta, speedID) != req.FastMode {
				return nil, fmt.Errorf("acp rejected fast-mode %q", req.FastMode)
			}
		} else {
			c.updateConfigOptionCurrentValue(speedID, req.FastMode)
			meta = refreshMetaCache()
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
	err = req.SelectSessionPrompt(ctx, freshSession)
	if err != nil {
		return nil, fmt.Errorf("prepare session prompt: %w", err)
	}
	if c.privacyWarning != "" && a.privacy.FailClosed() {
		a.evictIfSame(key, c)
		c.close()
		return nil, errors.New(c.privacyWarning)
	}
	turn := c.beginTurn(req)
	if c.privacyWarning != "" && req.Profile == actor.ProfileChat && req.OnEvent != nil {
		c.emit(actor.StreamEvent{Type: "tool_call", Data: map[string]any{"toolCallId": "privacyfs-warning", "title": c.privacyWarning, "status": "failed", "kind": "other"}})
	}
	defer c.endTurn()

	promptText := req.Prompt
	if turn.codexPlan != nil {
		promptText = codexPlanGuide + "\n\n" + promptText
	}
	if c.privacyActive && a.privacy != nil {
		maskedPrompt, count, maskErr := a.privacy.MaskPrompt(ctx, req.Tenant.UserID, req.ThreadID, promptText)
		if maskErr != nil {
			return nil, maskErr
		}
		promptText = maskedPrompt
		if c.privacyExecToken != "" && !actor.IsSlashCommand(promptText) && (count > 0 || (freshSession && a.privacy.VaultSize(req.Tenant.UserID, req.ThreadID) > 0)) {
			promptText = "[Privacy Guard Notice: Sensitive values are masked as [[TYPE_N]] placeholders. Chat replies and files written to the workspace are automatically restored on real disk. Whenever you need to execute a shell command, Python script, login, or HTTP request using the real values of [[TYPE_N]] (or reading unmasked workspace files), use the MCP tool `privacy_exec` instead of `run_command` — it restores placeholders locally during execution and automatically re-masks stdout/stderr.]\n\n" + promptText
		}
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
	result.Meta = c.snapshotMeta()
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
	if m == nil {
		return ""
	}
	for _, opt := range m.ConfigOptions {
		if opt.Category == "thought_level" {
			return opt.ID
		}
	}
	for _, cid := range []string{"thought_level", "reasoning_effort", "thinking_effort", "effort"} {
		for _, opt := range m.ConfigOptions {
			if opt.ID == cid {
				return opt.ID
			}
		}
	}
	return ""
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
