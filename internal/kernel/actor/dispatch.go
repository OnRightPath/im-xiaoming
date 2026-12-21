package actor

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

func (r *Runtime) runThreadLoop(ctx context.Context, tc *tenant.Context, threadID string, item projection.QueueItem, done chan struct{}) {
	defer r.wg.Done()
	if item.ID != "" {
		r.runThreadPrompt(ctx, tc, threadID, item)
		if done != nil {
			close(done)
		}
	}
	for {
		ctx, next := r.nextQueuedPrompt(tc, threadID)
		if ctx == nil {
			return
		}
		r.runThreadPrompt(ctx, tc, threadID, next.QueueItem)
	}
}

type actorDispatchStep struct {
	agentID string
	relay   *relayTurnContext
}

// Only a normally finished turn without a pending question can drive another step.
type actorTurnOutcome struct {
	text        string
	canContinue bool
}

func isAgentPendingInQueue(queue []actorDispatchStep, agentID string) bool {
	for _, step := range queue {
		if strings.EqualFold(step.agentID, agentID) {
			return true
		}
	}
	return false
}

func (r *Runtime) recordTurnFailure(tc *tenant.Context, th *projection.ThreadView, actorID string, cause error) {
	if th == nil || cause == nil {
		return
	}
	if actorID == "" {
		actorID = th.AgentID
	}
	if actorID == "" {
		actorID = "system"
	}
	actorName := actorID
	if r.control != nil && actorID != "system" {
		if ag, err := r.control.GetAgent(actorID); err == nil && ag != nil && ag.Name != "" {
			actorName = ag.Name
		}
	}
	log := turnJournal{
		engine: r.journal, userID: tc.UserID, workspaceID: th.WorkspaceID,
		threadID: th.ID, turnID: uuid.NewString(), actorID: actorID,
	}
	if err := log.append(journal.EventTurnStarted, map[string]string{"actorName": actorName}); err != nil {
		log.recordInterruption(err, true)
		return
	}
	log.fail(cause)
}

func (r *Runtime) runThreadPrompt(ctx context.Context, tc *tenant.Context, threadID string, item projection.QueueItem) {
	defer r.popPendingAutoTitle(tc.UserID, threadID)

	userTurnID, prompt := item.ID, item.Content
	if hook := r.beforeRunPrompt; hook != nil {
		hook(threadID, userTurnID)
	}
	key := runKey(tc.UserID, threadID)
	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return
	}
	th, ok := st.GetThread(threadID)
	if !ok {
		return
	}
	if ctx.Err() != nil {
		if r.closeCtx.Err() == nil && r.transport != nil {
			r.recordTurnFailure(tc, th, th.AgentID, ctx.Err())
		}
		return
	}
	refreshedTC, authErr := r.refreshTenantContext(tc)
	if authErr != nil {
		r.recordTurnFailure(tc, th, th.AgentID, authErr)
		return
	}
	tc = refreshedTC

	if item.IsolatedTargets == nil {
		r.recordTurnFailure(tc, th, "system", errIsolationChanged)
		return
	}
	targets, targetErr := r.resolveTargetAgents(tc, th, prompt)
	if targetErr != nil {
		r.recordTurnFailure(tc, th, th.AgentID, targetErr)
		return
	}
	if item.PracticeAgent != "" && (len(targets) != 1 || targets[0].ID != item.PracticeAgent || th.Kind == "group" || th.WorkspaceID != item.PracticeWorkspace || th.AgentID != item.PracticeAgent) {
		r.recordTurnFailure(tc, th, "system", policy.ErrAgentDenied)
		return
	}
	if !item.MatchesTargets(isolatedTargetIDs(targets)) || item.AccessID != directoryID(th, item.IsolatedTargets) {
		r.recordTurnFailure(tc, th, "system", errIsolationChanged)
		return
	}
	var queue []actorDispatchStep
	for _, ag := range targets {
		queue = append(queue, actorDispatchStep{agentID: ag.ID})
	}
	maxHops := r.maxRelayHops
	if maxHops <= 0 {
		maxHops = defaultMaxAgentRelayHops
	}
	hopsUsed := 0
	skipRelay := item.PracticeAgent != "" || isDedicatedWhiteboardPrompt(prompt) || IsSlashCommand(prompt)
	startedAny := false

	for len(queue) > 0 && ctx.Err() == nil {
		step := queue[0]
		queue = queue[1:]

		// Serialize the decision to start a relay with in-flight user sends and capture
		// sessionGen alongside the thread snapshot so a concurrent ResetThreadAndRun
		// cannot race between snapshot and runSingleActor.
		// Release the queue lock before doing any model or workspace work.
		unlock := r.lockThreadQueue(key)
		// A completed hop can make this tenant eligible for LRU eviction.
		// Rejoin the live projection before checking for newly queued messages.
		st, err = r.proj.StateFor(tc.UserID)
		if err != nil {
			unlock()
			return
		}
		th, ok = st.GetThread(threadID)
		if !ok || (step.relay != nil && len(th.Queue) != 0) || ctx.Err() != nil {
			unlock()
			break
		}
		r.mu.Lock()
		if cur := r.active[key]; cur != nil {
			cur.agentID = step.agentID
		}
		sessionGen := r.sessionGen[key]
		r.mu.Unlock()
		unlock()

		// Refresh tenant permissions/quotas/status before each step (including relay hops).
		stepTC, refreshErr := r.refreshTenantContext(tc)
		if refreshErr != nil {
			r.recordTurnFailure(tc, th, step.agentID, refreshErr)
			return
		}
		tc = stepTC

		// Recheck availability and use the current configuration at dispatch.
		callable, listErr := r.callableAgentsForThread(tc, th)
		if listErr != nil {
			r.recordTurnFailure(tc, th, step.agentID, listErr)
			return
		}
		ag := findCallableAgent(callable, step.agentID)
		if ag == nil || ctx.Err() != nil {
			continue
		}
		if (item.PracticeAgent != "" && (th.Kind == "group" || th.WorkspaceID != item.PracticeWorkspace || th.AgentID != item.PracticeAgent)) || ag.IsIsolated() != (len(item.IsolatedTargets) > 0) || ag.ID != step.agentID || item.AccessID != directoryID(th, item.IsolatedTargets) {
			r.recordTurnFailure(tc, th, step.agentID, errIsolationChanged)
			return
		}
		// A skipped agent must not consume a hop or displace a later peer.
		if step.relay != nil {
			hopsUsed++
			step.relay.hop = hopsUsed
		}
		cwd, cwdErr := r.resolveWorkspaceCWD(tc, th.WorkspaceID)
		if cwdErr != nil {
			r.recordTurnFailure(tc, th, ag.ID, cwdErr)
			return
		}
		startedAny = true
		outcome := r.runSingleActor(ctx, tc, th, ag, cwd, userTurnID, prompt, callable, step.relay, sessionGen)
		if !outcome.canContinue || ctx.Err() != nil || hopsUsed >= maxHops {
			return
		}
		if skipRelay || ag.IsIsolated() {
			continue
		}
		// Parse against the roster shown to the sender. Revalidate each queued
		// ID at dispatch so a disabled leading mention cannot hide its siblings.
		st, err = r.proj.StateFor(tc.UserID)
		if err != nil {
			return
		}
		freshTh, exists := st.GetThread(threadID)
		if !exists {
			return
		}
		for _, nextAg := range relayTargets(freshTh, ag.ID, outcome.text, callable) {
			if nextAg.IsIsolated() || isAgentPendingInQueue(queue, nextAg.ID) {
				continue
			}
			queue = append(queue, actorDispatchStep{
				agentID: nextAg.ID,
				relay:   &relayTurnContext{fromAgentID: ag.ID, fromAgentName: ag.Name, maxHops: maxHops},
			})
		}
	}

	if !startedAny && r.transport != nil && th != nil {
		if ctx.Err() != nil {
			if r.closeCtx.Err() == nil {
				r.recordTurnFailure(tc, th, th.AgentID, ctx.Err())
			}
		} else {
			r.recordTurnFailure(tc, th, th.AgentID, errors.New("no enabled agent available"))
		}
	}
}

func effectiveModelFromMeta(meta *AgentMeta) string {
	if meta == nil {
		return ""
	}
	for _, opt := range meta.ConfigOptions {
		if strings.EqualFold(strings.TrimSpace(opt.ID), "model") {
			if val := strings.TrimSpace(opt.CurrentValue); val != "" {
				return val
			}
		}
	}
	for _, opt := range meta.ConfigOptions {
		if strings.EqualFold(strings.TrimSpace(opt.Category), "model") {
			if val := strings.TrimSpace(opt.CurrentValue); val != "" {
				return val
			}
		}
	}
	return ""
}

func (r *Runtime) runSingleActor(ctx context.Context, tc *tenant.Context, th *projection.ThreadView, ag *store.AgentRecord, cwd, userTurnID, prompt string, callablePeers []*store.AgentRecord, relay *relayTurnContext, sessionGen uint64) actorTurnOutcome {
	if ag == nil || r.transport == nil {
		return actorTurnOutcome{}
	}
	turnID := uuid.NewString()

	var userDef *store.UserAgentDefault
	if r.control != nil {
		if pref, err := r.control.GetUserAgentDefault(tc.UserID, ag.ID); err == nil {
			userDef = pref
		}
	}
	defModel, defEffort := store.ResolveAgentDefaults(ag, userDef)
	// Only inherit thread-level model/effort overrides when executing the thread's primary
	// agent; agents summoned on the fly via @mention use their own default model & effort.
	useThreadOverrides := th.Kind != "group" && ag.ID == th.AgentID
	modelName := defModel
	if useThreadOverrides && th.Model != "" {
		modelName = th.Model
	}
	effort := defEffort
	var fastMode string
	if useThreadOverrides {
		fastMode = th.FastMode
	}
	if useThreadOverrides && th.ThinkingEffort != "" {
		effort = th.ThinkingEffort
	}

	log := turnJournal{
		engine: r.journal, userID: tc.UserID, workspaceID: th.WorkspaceID,
		threadID: th.ID, turnID: turnID, actorID: ag.ID,
	}
	var authErr error
	if r.policy != nil {
		authErr = r.policy.AuthorizeTurn(tc, ag.ID, modelName)
	}
	started := map[string]string{"actorName": ag.Name, "model": modelName}
	if ag.IsIsolated() {
		started["isolatedUserTurn"] = userTurnID
	}
	if err := log.append(journal.EventTurnStarted, started); err != nil {
		log.recordInterruption(err, true)
		return actorTurnOutcome{}
	}
	if authErr != nil {
		log.fail(authErr)
		return actorTurnOutcome{}
	}

	var beforeTree *workspace.TreeSnapshot
	var grant *projectGrant
	var prompts turnPrompts
	var files map[string]runner.File
	var isolationRevision string
	var guest *GuestRequest
	if ag.IsIsolated() {
		var err error
		grant, err = r.grant(ctx, tc, log, cwd, ag, modelName, userTurnID, prompt)
		if err != nil {
			log.fail(err)
			return actorTurnOutcome{}
		}
		guest, isolationRevision, prompts = grant.guest, grant.revision, grant.prompts
		if grant.snapshot != nil {
			files = grant.snapshot.Files
		}
		cwd = runner.Workdir
	} else if r.workspace != nil {
		if roots, ok := r.transport.(interface{ OverlapsShare(string) bool }); ok && roots.OverlapsShare(cwd) {
			unlock, err := r.workspace.ReserveWrites(ctx, cwd)
			if err != nil {
				log.fail(err)
				return actorTurnOutcome{}
			}
			defer unlock()
		}
		snapCtx, snapCancel := context.WithTimeout(ctx, autoSnapshotTimeout)
		beforeTree, _ = r.workspace.CaptureTree(snapCtx, tc, cwd)
		snapCancel()
	}

	priorAskToolIDs := r.priorAskToolIDs(tc.UserID, th.ID, ag.ID)
	if grant == nil {
		var err error
		prompts, err = r.preparePrompts(ctx, tc, th, ag, cwd, userTurnID, turnID, prompt, callablePeers, relay)
		if err != nil {
			log.fail(err)
			return actorTurnOutcome{}
		}
	}
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream := newTurnStream(log, r.policy, cancelStream)
	scope, _ := ctx.Value(scopeContextKey{}).(ExecutionScope)
	if guest != nil {
		last := ""
		guest.Progress = func(phase string) {
			if phase != last {
				_ = log.append(journal.EventThreadUpdated, map[string]string{"guestPhase": phase})
				last = phase
			}
		}
	}
	res, err := r.transport.RunTurn(streamCtx, RunRequest{
		WorkspaceID: th.WorkspaceID, PeerGuide: formatAgentCollaborationGuide(ag.ID, callablePeers), Background: ctx.Value(backgroundRunKey{}) == true || scope.RunID != "",
		Scope:              scope,
		IsolationRevision:  isolationRevision,
		Guest:              guest,
		Files:              files,
		Tenant:             tc,
		ThreadID:           th.ID,
		ACPSessionID:       prompts.sessionID,
		Agent:              ag,
		CWD:                cwd,
		Profile:            ProfileChat,
		Prompt:             prompts.current,
		FreshSessionPrompt: prompts.fresh,
		buildFresh:         prompts.buildFresh,
		PermissionProfile:  sandbox.Automatic, AutoApprove: true,
		Mode:           th.Mode,
		Model:          modelName,
		ThinkingEffort: effort,
		FastMode:       fastMode,
		OnEvent: func(ev StreamEvent) {
			stream.onEvent(ev)
			if ev.Type == "permission_request" && streamCtx.Err() == nil && r.policy != nil {
				data, _ := ev.Data.(map[string]any)
				id, _ := data["requestId"].(string)
				options, _ := data["options"].([]map[string]any)
				if option := automaticToolOption(options); option != "" {
					r.policy.MarkToolReady(tc.UserID, th.ID, id, option)
					r.ApprovePendingTools(tc, th.ID)
				}
			}
		},
	})
	if guest != nil {
		guest.Progress("")
	}
	writeErr := stream.close()
	if grant != nil && grant.finish != nil {
		err = errors.Join(err, grant.finish())
	}
	if r.workspace != nil && beforeTree != nil && beforeTree.TreeOID != "" {
		afterCtx, afterCancel := context.WithTimeout(context.Background(), autoSnapshotTimeout)
		if afterTree, treeErr := r.workspace.CaptureTree(afterCtx, tc, cwd); treeErr == nil && afterTree != nil && afterTree.TreeOID != "" && afterTree.TreeOID != beforeTree.TreeOID {
			if snap, snapErr := r.workspace.FinalizeTurnSnapshot(afterCtx, tc, cwd, beforeTree.TreeOID, afterTree.TreeOID, "before-"+turnID[:8], "after-"+turnID[:8]); snapErr == nil && snap != nil && len(snap.ChangedFiles) > 0 {
				_, _ = r.journal.Append(tc, journal.EventSnapshotCreated, th.WorkspaceID, th.ID, turnID, ag.ID, projection.SnapshotView{
					ID:           uuid.NewString(),
					WorkspaceID:  th.WorkspaceID,
					ThreadID:     th.ID,
					TurnID:       turnID,
					BeforeOID:    snap.BeforeOID,
					AfterOID:     snap.AfterOID,
					Branch:       snap.Branch,
					ChangedFiles: snap.ChangedFiles,
					Label:        ag.Name + " 回合快照",
				})
			}
		}
		afterCancel()
	}
	if writeErr != nil {
		log.interrupt(writeErr)
		return actorTurnOutcome{}
	}
	if err != nil {
		log.fail(err)
		return actorTurnOutcome{}
	}
	if res == nil {
		res = &RunResult{}
	}

	if grant != nil && len(res.Changes) > 0 {
		if grant.snapshot == nil {
			log.fail(tenant.ErrForbidden)
			return actorTurnOutcome{}
		}
		if ctx.Err() != nil {
			log.fail(ctx.Err())
			return actorTurnOutcome{}
		}
		if err := r.stagePatch(log, grant.snapshot, res.Changes); err != nil {
			log.fail(err)
			return actorTurnOutcome{}
		}
	}
	newSession := res.ACPSessionID != "" && res.ACPSessionID != prompts.sessionID
	collabSigToMark := prompts.sentCollabSig
	if collabSigToMark == "" && newSession && prompts.freshCollabSig != "" {
		collabSigToMark = prompts.freshCollabSig
	}
	if hook := r.beforePersistSession; hook != nil {
		hook(th.ID, ag.ID)
	}
	// Keep the completed turn and its usage even if session persistence
	// fails, but do not dispatch another relay against stale session state.
	sessionCurrent := true
	if newSession || collabSigToMark != "" {
		sessionCurrent = r.persistSessionIfCurrent(tc, th.WorkspaceID, th.ID, ag.ID, res.ACPSessionID, sessionGen, newSession, collabSigToMark)
	}

	usage := r.turnUsage(th.ID, ag.ID, modelName, res)
	status := "done"
	switch reason := strings.ToLower(strings.TrimSpace(res.StopReason)); reason {
	case "cancelled", "canceled":
		status = "cancelled"
	case "paused", "blocked", "limited":
		status = reason
	case "max_tokens", "max_turn_requests":
		status = "limited"
	case "refusal":
		status = "blocked"
	}
	askCards := stream.askCards(priorAskToolIDs)
	if err := log.complete(status, usage, res.ContextSize, res.ContextUsed, askCards); err != nil {
		log.interrupt(err)
		return actorTurnOutcome{}
	}

	// Automatically summarize a concise semantic title in the background after the first completed turn,
	// and always release any pending auto-title entry once the turn concludes.
	if status == "done" {
		source := titleSource{agentID: ag.ID, turnID: turnID, revision: isolationRevision}
		if expectedTitle, shouldTitle := r.popPendingAutoTitle(tc.UserID, th.ID); shouldTitle {
			r.triggerAutoTitleAsync(tc, th.ID, expectedTitle, source)
		} else if isPlaceholderTitle(th.Title) {
			r.triggerAutoTitleAsync(tc, th.ID, th.Title, source)
		}
	} else {
		r.popPendingAutoTitle(tc.UserID, th.ID)
	}

	return actorTurnOutcome{
		text:        stream.fullText.String(),
		canContinue: sessionCurrent && res.StopReason == "end_turn" && len(askCards) == 0,
	}
}

func (r *Runtime) ApprovePendingTools(tc *tenant.Context, threadID string) {
	if r.policy == nil {
		return
	}
	for id, option := range r.policy.ReadyTools(tc.UserID, threadID) {
		res, ok := r.policy.ReserveApproval(tc.UserID, id)
		if !ok {
			continue
		}
		_, err := r.journal.Append(tc, journal.EventTurnPermissionDecided, res.WorkspaceID, threadID, res.TurnID, tc.Username, map[string]string{"requestId": id, "optionId": option})
		if err != nil {
			r.policy.RestoreApproval(res)
			continue
		}
		r.policy.CommitApproval(res, option)
	}
}

func automaticToolOption(options []map[string]any) string {
	var always string
	for _, opt := range options {
		id, _ := opt["optionId"].(string)
		if id == "" {
			continue
		}
		switch opt["kind"] {
		case "allow_once":
			return id
		case "allow_always":
			always = id
		}
	}
	return always
}
