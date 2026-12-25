package actor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type activeRun struct {
	cancel            context.CancelFunc
	agentID           string
	triggeredByUserID int64
	done              chan struct{}
	background        bool
	scope             ExecutionScope
}

// Runtime is the single unified Actor scheduler with strict per-thread serialization.
type Runtime struct {
	patchDir  string
	dataDir   string
	shares    *share.Index
	journal   *journal.Engine
	proj      *projection.Engine
	workspace *workspace.Manager
	policy    *policy.Gate
	control   *store.ControlStore
	transport Transport

	mu                   sync.Mutex
	closed               bool
	closeCtx             context.Context
	closeCancel          context.CancelFunc
	active               map[string]*activeRun
	queueUndo            sync.Map
	queueLocks           map[string]*threadQueueLock
	sessionGen           map[string]uint64
	pendingAutoTitle     map[string]string
	collabGuideSent      map[string]string
	maxRelayHops         int
	dequeueMaxRetries    int
	dequeueRetryBase     time.Duration
	beforeDequeueCommit  func(threadID, itemID string)
	beforePersistSession func(threadID, agentID string)
	beforeRunPrompt      func(threadID, userTurnID string)
	wg                   sync.WaitGroup
}

func NewRuntime(
	j *journal.Engine,
	p *projection.Engine,
	ws *workspace.Manager,
	gate *policy.Gate,
	ctrl *store.ControlStore,
	tr Transport,
) *Runtime {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	return &Runtime{
		journal:          j,
		proj:             p,
		workspace:        ws,
		policy:           gate,
		control:          ctrl,
		transport:        tr,
		closeCtx:         closeCtx,
		closeCancel:      closeCancel,
		active:           make(map[string]*activeRun),
		queueLocks:       make(map[string]*threadQueueLock),
		sessionGen:       make(map[string]uint64),
		pendingAutoTitle: make(map[string]string),
		collabGuideSent:  make(map[string]string),
		maxRelayHops:     defaultMaxAgentRelayHops,
	}
}

func runKey(userID int64, threadID string) string {
	return fmt.Sprintf("%d:%s", userID, threadID)
}

func (r *Runtime) SetShareIndex(idx *share.Index) {
	r.mu.Lock()
	r.shares = idx
	r.mu.Unlock()
}

func (r *Runtime) SetDataDir(dir string) {
	r.mu.Lock()
	r.dataDir = dir
	r.mu.Unlock()
}

func (r *Runtime) shareIndex() *share.Index {
	r.mu.Lock()
	idx := r.shares
	r.mu.Unlock()
	return idx
}

func (r *Runtime) ensureEphemeralRODir() (string, error) {
	r.mu.Lock()
	base := r.dataDir
	r.mu.Unlock()
	var dir string
	if strings.TrimSpace(base) != "" {
		dir = filepath.Join(base, "runtime", "ephemeral-ro")
	} else {
		dir = filepath.Join(os.TempDir(), "im-xiaoming-ephemeral-ro")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func (r *Runtime) loadTenantContext(userID int64) (*tenant.Context, error) {
	if r.control == nil || userID <= 0 {
		return nil, tenant.ErrUnauthenticated
	}
	u, err := r.control.GetUserByID(userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, tenant.ErrUnauthenticated
		}
		return nil, err
	}
	if u.Disabled {
		return nil, fmt.Errorf("%w: user account disabled", tenant.ErrForbidden)
	}
	r.mu.Lock()
	dataDir := r.dataDir
	r.mu.Unlock()
	runtimeRoot := ""
	if strings.TrimSpace(dataDir) != "" {
		runtimeRoot = filepath.Join(dataDir, "runtime", u.Username)
	} else if u.WorkspaceRoot != "" {
		runtimeRoot = filepath.Join(filepath.Dir(u.WorkspaceRoot), ".runtime-"+u.Username)
	}
	return &tenant.Context{
		UserID:        u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		WorkspaceRoot: u.WorkspaceRoot,
		SkillsRoot:    u.SkillsRoot,
		RuntimeRoot:   runtimeRoot,
		AllowedAgents: append([]string(nil), u.AllowedAgents...),
		AllowedModels: append([]string(nil), u.AllowedModels...),
		QuotaLimit2h:  u.QuotaLimit2h,
		QuotaLimitDay: u.QuotaLimitDay,
	}, nil
}

func (r *Runtime) isThreadSharedMode(ownerUserID, actorUserID int64, th *projection.ThreadView) bool {
	if actorUserID != ownerUserID {
		return true
	}
	idx := r.shareIndex()
	return idx != nil && th != nil && idx.IsThreadActivelyShared(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq)
}

// resolveSharedExecutionContext builds the split-principal execution context for a turn.
// Non-owner collaborators always run under their own ActorTC with ScopedWorkspaceRoot pinned
// strictly to either the owner's authorized shared workspace or an empty ephemeral-ro directory.
func (r *Runtime) resolveSharedExecutionContext(ownerUserID int64, actorTC *tenant.Context, th *projection.ThreadView) (execTC *tenant.Context, cwd string, writable bool, wsShared bool, err error) {
	if actorTC == nil {
		return nil, "", false, false, tenant.ErrUnauthenticated
	}
	if ownerUserID == actorTC.UserID {
		cwd, err = r.resolveWorkspaceCWD(actorTC, th.WorkspaceID)
		return actorTC, cwd, true, true, err
	}
	idx := r.shareIndex()
	wsPerm := ""
	if idx != nil && th != nil {
		wsPerm = idx.WorkspacePermission(ownerUserID, th.WorkspaceID, actorTC.UserID)
	}
	if wsPerm != "" {
		ownerTC, ownerErr := r.loadTenantContext(ownerUserID)
		ownerSt, stErr := r.proj.StateFor(ownerUserID)
		if ownerErr == nil && stErr == nil {
			if ownerWS, ok := ownerSt.GetWorkspace(th.WorkspaceID); ok {
				if safeOwnerDir, canShare, _ := share.CanShareWorkspace(ownerTC, ownerWS); canShare {
					readOnly := wsPerm != store.SharePermissionCollaborate
					return actorTC.WithSharedWorkspace(safeOwnerDir, readOnly), safeOwnerDir, !readOnly, true, nil
				}
			}
		}
	}
	roDir, roErr := r.ensureEphemeralRODir()
	if roErr != nil {
		return nil, "", false, false, roErr
	}
	return actorTC.WithSharedWorkspace(roDir, true), roDir, false, false, nil
}

// Close cancels all active turns and waits for goroutines to drain cleanly.
func (r *Runtime) Close() {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.closeCancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *Runtime) ProbeAgent(ctx context.Context, tc *tenant.Context, agentID, workspaceID, model, threadID string, mode ProbeMode) (*AgentMeta, error) {
	ag := r.pickAgent(tc, agentID)
	if ag == nil {
		return nil, fmt.Errorf("%w: agent not found", policy.ErrNotFound)
	}
	cwd, err := r.resolveWorkspaceCWD(tc, workspaceID)
	if err != nil {
		return nil, err
	}
	prober, ok := r.transport.(MetaProber)
	if !ok {
		return &AgentMeta{AgentID: ag.ID}, nil
	}
	if model == "" {
		pref, err := r.control.GetUserAgentDefault(tc.UserID, ag.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		model, _ = store.ResolveAgentDefaults(ag, pref)
	}
	if !tc.AllowsModel(model) {
		model = ""
	}
	return prober.ProbeAgent(ctx, tc, ag, cwd, model, threadID, mode)
}

func validateClientID(raw string) (string, error) {
	if raw == "" {
		return uuid.NewString(), nil
	}
	if len(raw) > 64 {
		return "", fmt.Errorf("%w: invalid clientId", policy.ErrInvalidInput)
	}
	for _, r := range raw {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return "", fmt.Errorf("%w: invalid clientId", policy.ErrInvalidInput)
		}
	}
	return raw, nil
}

func (r *Runtime) refreshTenantContext(tc *tenant.Context) (*tenant.Context, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	if r.control == nil {
		return tc, nil
	}
	u, err := r.control.GetUserByID(tc.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if count, countErr := r.control.CountUsers(); countErr == nil && count > 0 {
				return nil, tenant.ErrUnauthenticated
			}
			return tc, nil
		}
		return nil, err
	}
	if u.Disabled {
		return nil, fmt.Errorf("%w: user account disabled", tenant.ErrForbidden)
	}
	refreshed := *tc
	refreshed.Username = u.Username
	refreshed.DisplayName = u.DisplayName
	refreshed.Role = u.Role
	if u.WorkspaceRoot != "" {
		refreshed.WorkspaceRoot = u.WorkspaceRoot
	}
	if u.SkillsRoot != "" {
		refreshed.SkillsRoot = u.SkillsRoot
	}
	refreshed.AllowedAgents = append([]string(nil), u.AllowedAgents...)
	refreshed.AllowedModels = append([]string(nil), u.AllowedModels...)
	refreshed.QuotaLimit2h = u.QuotaLimit2h
	refreshed.QuotaLimitDay = u.QuotaLimitDay
	return &refreshed, nil
}

func (r *Runtime) SendMessage(tc *tenant.Context, threadID, content string, interrupt bool) error {
	_, err := r.SendMessageWithID(tc, threadID, content, interrupt, "")
	return err
}

func (r *Runtime) SendMessageWithID(tc *tenant.Context, threadID, content string, interrupt bool, clientID string) (SendResult, error) {
	return r.SubmitMessage(tc, MessageRequest{ThreadID: threadID, Content: content, Interrupt: interrupt, ClientID: clientID})
}

func (r *Runtime) SubmitMessage(tc *tenant.Context, req MessageRequest) (SendResult, error) {
	return r.submitMessage(tc, req, nil)
}

func (r *Runtime) StartMessage(tc *tenant.Context, threadID, content string, autoApprove bool) (MessageRun, error) {
	return r.StartScopedMessage(tc, ExecutionScope{}, threadID, content, autoApprove)
}

func (r *Runtime) StartScopedMessage(tc *tenant.Context, scope ExecutionScope, threadID, content string, _ bool) (MessageRun, error) {
	run := &activeRun{done: make(chan struct{}), background: true, scope: scope}
	result, err := r.submitMessage(tc, MessageRequest{ThreadID: threadID, Content: content}, run)
	if err != nil {
		return MessageRun{}, err
	}
	if result.Duplicate || result.Queued {
		return MessageRun{}, errors.New("message was not started")
	}
	return MessageRun{ID: result.TurnID, Done: run.done, Cancel: func() {
		unlock := r.lockThreadQueue(runKey(tc.UserID, threadID))
		defer unlock()
		r.cancelRunIfActive(tc.UserID, threadID, run)
	}}, nil
}

func (r *Runtime) submitMessage(tc *tenant.Context, req MessageRequest, immediate *activeRun) (SendResult, error) {
	threadID, interrupt, clientID := req.ThreadID, req.Interrupt, req.ClientID
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return SendResult{}, fmt.Errorf("%w: message content is empty", policy.ErrInvalidInput)
	}
	itemID, err := validateClientID(clientID)
	if err != nil {
		return SendResult{}, err
	}
	tc, err = r.refreshTenantContext(tc)
	if err != nil {
		return SendResult{}, err
	}
	ownerUserID := tc.UserID
	if req.OwnerUserID > 0 && req.OwnerUserID != tc.UserID {
		if immediate != nil {
			return SendResult{}, tenant.ErrForbidden
		}
		ownerUserID = req.OwnerUserID
	}

	key := runKey(ownerUserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return SendResult{}, err
	}
	th, ok := st.GetThread(threadID)
	if !ok {
		return SendResult{}, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	if th.ScheduledJobID != "" && immediate == nil {
		return SendResult{}, policy.ErrNotFound
	}
	if ownerUserID != tc.UserID {
		perm := r.effectiveSharedThreadPermission(ownerUserID, st, th, tc.UserID)
		if perm != store.SharePermissionCollaborate {
			return SendResult{}, tenant.ErrForbidden
		}
		if req.PracticeAgent != "" || req.PracticeWorkspace != "" || req.RetryTurnID != "" {
			return SendResult{}, tenant.ErrForbidden
		}
	}

	if immediate != nil && immediate.scope.OwnerKind == "agenda" {
		scope := immediate.scope
		state, _ := st.AgendaSnapshot()
		run := state.FindRun(scope.OwnerID, scope.RunID)
		if scope.WorkspaceID != th.WorkspaceID || scope.ActionID != th.ScheduledJobID || !state.Items[scope.OwnerID].CurrentRun(run) || run.ActionID != scope.ActionID || run.ThreadID != threadID || run.Status != "running" {
			return SendResult{}, policy.ErrInvalidInput
		}
	}

	sharedMode := immediate == nil && r.isThreadSharedMode(ownerUserID, tc.UserID, th)
	if sharedMode {
		return r.submitSharedMessageLocked(ownerUserID, tc, st, th, req, itemID, content, interrupt)
	}

	if _, err := r.resolveWorkspaceCWD(tc, th.WorkspaceID); err != nil {
		return SendResult{}, err
	}

	if req.PracticeAgent != "" || req.PracticeWorkspace != "" {
		if req.PracticeAgent == "" || req.PracticeAgent != th.AgentID || req.PracticeWorkspace != th.WorkspaceID || th.Kind == "group" || IsSlashCommand(content) || interrupt {
			return SendResult{}, policy.ErrAgentDenied
		}
		targets, err := r.resolveTargetAgents(tc, th, content)
		if err != nil {
			return SendResult{}, err
		}
		if len(targets) != 1 || targets[0].ID != req.PracticeAgent {
			return SendResult{}, policy.ErrAgentDenied
		}
	}
	// Also recognize messages accepted before durable receipt IDs were introduced.
	if tid, role, text, found := st.TurnIdentity(itemID); found {
		original, _ := st.RetryMessage(threadID, itemID)
		if tid != threadID || role != "user" || text != content || original.PracticeAgent != req.PracticeAgent || original.PracticeWorkspace != req.PracticeWorkspace {
			return SendResult{}, errClientIDConflict
		}
		return SendResult{TurnID: itemID, Duplicate: true}, nil
	}
	for _, item := range th.Queue {
		if item.ID == itemID {
			if item.Content != content || item.PracticeAgent != req.PracticeAgent || item.PracticeWorkspace != req.PracticeWorkspace {
				return SendResult{}, errClientIDConflict
			}
			// Safely resume draining if persisted queue items were stranded without an active worker.
			r.kickStrandedQueueLocked(ownerUserID, tc, th)
			return SendResult{Queued: true, QueueItemID: itemID, Duplicate: true}, nil
		}
	}
	item := projection.QueueItem{ID: itemID, Content: content, PracticeAgent: req.PracticeAgent, PracticeWorkspace: req.PracticeWorkspace}
	if req.RetryTurnID != "" {
		original, ok := st.RetryMessage(threadID, req.RetryTurnID)
		if !ok || original.Content != content {
			return SendResult{}, policy.ErrInvalidInput
		}
		if original.PracticeAgent != "" {
			if th.Kind == "group" || th.AgentID != original.PracticeAgent || th.WorkspaceID != original.PracticeWorkspace {
				return SendResult{}, policy.ErrAgentDenied
			}
			item.PracticeAgent, item.PracticeWorkspace = original.PracticeAgent, original.PracticeWorkspace
		}
		item.IsolatedTargets = original.IsolatedTargets
		item.AccessID = original.AccessID
		err = r.ReviseQueueItem(tc, th, &item, content)
	} else {
		item.IsolatedTargets, err = r.queueTargets(tc, th, content)
		item.AccessID = directoryID(th, item.IsolatedTargets)
	}
	if err != nil {
		return SendResult{}, err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return SendResult{}, errors.New("runtime closed")
	}
	if item.PracticeAgent != "" && (r.active[key] != nil || len(th.Queue) != 0 || th.Running) {
		r.mu.Unlock()
		return SendResult{}, fmt.Errorf("%w: 对话正在进行，请稍后再问", policy.ErrInvalidInput)
	}
	if immediate != nil && (r.active[key] != nil || len(th.Queue) != 0 || th.Running) {
		r.mu.Unlock()
		return SendResult{}, errors.New("scheduled thread is busy")
	}
	if cur := r.active[key]; cur != nil {
		r.mu.Unlock()
		result, err := r.enqueueForOwner(ownerUserID, tc, th, item, interrupt)
		if err != nil || result.Duplicate {
			return result, err
		}
		if interrupt {
			r.cancelRunIfActive(ownerUserID, threadID, cur)
		}
		return result, nil
	}
	if len(th.Queue) > 0 {
		r.mu.Unlock()
		result, err := r.enqueueForOwner(ownerUserID, tc, th, item, interrupt)
		if err != nil {
			return result, err
		}
		r.kickStrandedQueueLocked(ownerUserID, tc, th)
		return result, nil
	}
	ctx, cancel := context.WithCancel(r.closeCtx)
	run := immediate
	if run == nil {
		run = &activeRun{}
	}
	run.cancel, run.agentID, run.triggeredByUserID = cancel, th.AgentID, tc.UserID
	r.active[key] = run
	r.wg.Add(1)
	r.mu.Unlock()

	events := []journal.BatchEvent{{
		Kind: journal.EventTurnUserMessage, WorkspaceID: th.WorkspaceID, ThreadID: threadID,
		TurnID: itemID, ActorID: tc.Username, Payload: item.UserMessage(),
	}}
	if th.Archived {
		events = append(events, journal.BatchEvent{
			Kind: journal.EventThreadUpdated, WorkspaceID: th.WorkspaceID, ThreadID: threadID,
			ActorID: tc.Username, Payload: map[string]bool{"archived": false},
		})
	}
	result, err := r.commitSend(ownerUserID, item, events)
	if err != nil || result.Duplicate {
		cancel()
		r.mu.Lock()
		delete(r.active, key)
		delete(r.sessionGen, key)
		r.mu.Unlock()
		r.wg.Done()
		return result, err
	}

	if isPlaceholderTitle(th.Title) {
		short := quickFallbackTitle(content)
		r.mu.Lock()
		r.pendingAutoTitle[key] = short
		r.mu.Unlock()
		_, _ = r.journal.Append(tc, journal.EventThreadUpdated, th.WorkspaceID, threadID, "", tc.Username, map[string]any{
			"title": short,
		})
	}

	if run.background {
		ctx = context.WithValue(ctx, backgroundRunKey{}, true)
	}
	if run.scope.OwnerKind != "" {
		ctx = context.WithValue(ctx, scopeContextKey{}, run.scope)
	}
	go r.runThreadLoop(ctx, ownerUserID, tc, threadID, item, run.done)
	return result, nil
}

// submitSharedMessageLocked implements Brainstorming Mode for shared threads:
//   - Plain messages without explicit @agent persist immediately as humanOnly (zero quota, zero queue, AwaitingStart=false).
//   - Explicit @agent mentions are checked against ALL enabled agents (plus isolated aliases):
//     disallowed/isolated mentions reject 403 BEFORE persisting; valid mentions pre-check sender's quota & model,
//     then trigger ONLY the mentioned agent(s).
func (r *Runtime) submitSharedMessageLocked(
	ownerUserID int64,
	actorTC *tenant.Context,
	st *projection.TenantState,
	th *projection.ThreadView,
	req MessageRequest,
	itemID, content string,
	interrupt bool,
) (SendResult, error) {
	threadID := th.ID
	key := runKey(ownerUserID, threadID)

	if tid, role, text, found := st.TurnIdentity(itemID); found {
		if tid != threadID || role != "user" || text != content {
			return SendResult{}, errClientIDConflict
		}
		humanOnly := false
		if page := st.ThreadSnapshot(threadID); len(page.Turns) > 0 {
			for i := len(page.Turns) - 1; i >= 0; i-- {
				if page.Turns[i].ID == itemID {
					humanOnly = page.Turns[i].HumanOnly
					break
				}
			}
		}
		return SendResult{TurnID: itemID, HumanOnly: humanOnly, Duplicate: true}, nil
	}
	for _, existing := range th.Queue {
		if existing.ID == itemID {
			if existing.Content != content {
				return SendResult{}, errClientIDConflict
			}
			r.kickStrandedQueueLocked(ownerUserID, actorTC, th)
			return SendResult{Queued: true, QueueItemID: itemID, Duplicate: true}, nil
		}
	}

	// Strictly check @agent mentions against all enabled agents + isolated aliases BEFORE persisting.
	matched, err := r.resolveSharedMentions(actorTC, th, content)
	if err != nil {
		return SendResult{}, err
	}

	senderName := share.ContextDisplayName(actorTC)

	// Human-Only Brainstorming Message: zero quota, zero actor, never queued behind an active turn.
	if len(matched) == 0 {
		msg := projection.UserMessage{
			Content:         content,
			AwaitingStart:   false,
			IsolatedTargets: []string{},
			SenderUserID:    actorTC.UserID,
			SenderUsername:  actorTC.Username,
			SenderName:      senderName,
			HumanOnly:       true,
		}
		item := projection.QueueItem{
			ID:              itemID,
			Content:         content,
			IsolatedTargets: []string{},
			SenderUserID:    actorTC.UserID,
			SenderUsername:  actorTC.Username,
			SenderName:      senderName,
		}
		events := []journal.BatchEvent{{
			Kind:        journal.EventTurnUserMessage,
			WorkspaceID: th.WorkspaceID,
			ThreadID:    threadID,
			TurnID:      itemID,
			ActorID:     actorTC.Username,
			Payload:     msg,
		}}
		if th.Archived {
			events = append(events, journal.BatchEvent{
				Kind:        journal.EventThreadUpdated,
				WorkspaceID: th.WorkspaceID,
				ThreadID:    threadID,
				ActorID:     actorTC.Username,
				Payload:     map[string]bool{"archived": false},
			})
		}
		res, err := r.commitSend(ownerUserID, item, events)
		if err != nil {
			return SendResult{}, err
		}
		res.HumanOnly = true
		res.Queued = false
		return res, nil
	}

	// Explicit @agent Turn Trigger: pre-flight verify execution context & sender's quota/model BEFORE persisting.
	if _, _, _, _, err := r.resolveSharedExecutionContext(ownerUserID, actorTC, th); err != nil {
		return SendResult{}, err
	}
	for _, ag := range matched {
		effModel, _, _ := r.resolveActorModelEffort(ownerUserID, actorTC, th, ag)
		if r.policy != nil {
			if err := r.policy.AuthorizeTurn(actorTC, ag.ID, effModel); err != nil {
				return SendResult{}, err
			}
		}
	}

	item := projection.QueueItem{
		ID:              itemID,
		Content:         content,
		IsolatedTargets: []string{},
		SenderUserID:    actorTC.UserID,
		SenderUsername:  actorTC.Username,
		SenderName:      senderName,
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return SendResult{}, errors.New("runtime closed")
	}
	if cur := r.active[key]; cur != nil {
		r.mu.Unlock()
		result, err := r.enqueueForOwner(ownerUserID, actorTC, th, item, interrupt)
		if err != nil || result.Duplicate {
			return result, err
		}
		if interrupt {
			r.cancelRunIfActive(ownerUserID, threadID, cur)
		}
		return result, nil
	}
	if len(th.Queue) > 0 {
		r.mu.Unlock()
		result, err := r.enqueueForOwner(ownerUserID, actorTC, th, item, interrupt)
		if err != nil {
			return result, err
		}
		r.kickStrandedQueueLocked(ownerUserID, actorTC, th)
		return result, nil
	}
	ctx, cancel := context.WithCancel(r.closeCtx)
	run := &activeRun{
		cancel:            cancel,
		agentID:           matched[0].ID,
		triggeredByUserID: actorTC.UserID,
	}
	r.active[key] = run
	r.wg.Add(1)
	r.mu.Unlock()

	events := []journal.BatchEvent{{
		Kind:        journal.EventTurnUserMessage,
		WorkspaceID: th.WorkspaceID,
		ThreadID:    threadID,
		TurnID:      itemID,
		ActorID:     actorTC.Username,
		Payload:     item.UserMessage(),
	}}
	if th.Archived {
		events = append(events, journal.BatchEvent{
			Kind:        journal.EventThreadUpdated,
			WorkspaceID: th.WorkspaceID,
			ThreadID:    threadID,
			ActorID:     actorTC.Username,
			Payload:     map[string]bool{"archived": false},
		})
	}
	result, err := r.commitSend(ownerUserID, item, events)
	if err != nil || result.Duplicate {
		cancel()
		r.mu.Lock()
		delete(r.active, key)
		delete(r.sessionGen, key)
		r.mu.Unlock()
		r.wg.Done()
		return result, err
	}

	if ownerUserID == actorTC.UserID && isPlaceholderTitle(th.Title) {
		short := quickFallbackTitle(content)
		r.mu.Lock()
		r.pendingAutoTitle[key] = short
		r.mu.Unlock()
		_, _ = r.journal.AppendForUser(ownerUserID, journal.EventThreadUpdated, th.WorkspaceID, threadID, "", actorTC.Username, map[string]any{
			"title": short,
		})
	}

	go r.runThreadLoop(ctx, ownerUserID, actorTC, threadID, item, nil)
	return result, nil
}

func (r *Runtime) cancelRunIfActive(userID int64, threadID string, target *activeRun) {
	if target == nil {
		return
	}
	key := runKey(userID, threadID)
	r.mu.Lock()
	cur := r.active[key]
	if cur != target {
		r.mu.Unlock()
		return
	}
	cancel, agentID := cur.cancel, cur.agentID
	r.mu.Unlock()
	if r.policy != nil {
		r.policy.CancelThreadApprovals(userID, threadID)
	}
	cancel()
	if r.transport != nil {
		r.transport.CancelThread(userID, threadID, agentID)
	}
}

func (r *Runtime) cancelCurrent(userID int64, threadID string) {
	if r.policy != nil {
		r.policy.CancelThreadApprovals(userID, threadID)
	}
	key := runKey(userID, threadID)
	r.mu.Lock()
	cur := r.active[key]
	if cur == nil {
		r.mu.Unlock()
		return
	}
	cancel, agentID := cur.cancel, cur.agentID
	r.mu.Unlock()
	cancel()
	if r.transport != nil {
		r.transport.CancelThread(userID, threadID, agentID)
	}
}

type sharedCancelTransport interface {
	CancelSharedThread(ownerUserID, actorUserID int64, threadID, agentID string)
	CancelUserConnections(userID int64)
}

func (r *Runtime) CancelForOwner(ownerUserID int64, threadID string) {
	_ = r.WithThreadLock(ownerUserID, threadID, func() error {
		r.cancelCurrent(ownerUserID, threadID)
		return nil
	})
}

// effectiveSharedThreadPermission computes actorUserID's effective permission on owner's thread,
// re-verifying share.CanShareWorkspace whenever access is inherited via a workspace share.
func (r *Runtime) effectiveSharedThreadPermission(ownerUserID int64, st *projection.TenantState, th *projection.ThreadView, actorUserID int64) string {
	idx := r.shareIndex()
	if idx == nil || th == nil || th.ScheduledJobID != "" {
		return ""
	}
	perm, source := idx.ThreadPermission(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq, actorUserID)
	if perm == "" {
		return ""
	}
	if source == store.ShareTargetWorkspace && th.WorkspaceID != "" {
		ownerTC, err := r.loadTenantContext(ownerUserID)
		var wsView *projection.WorkspaceView
		if err == nil && st != nil {
			wsView, _ = st.GetWorkspace(th.WorkspaceID)
		}
		if err != nil || wsView == nil {
			return idx.DirectThreadPermission(ownerUserID, th.ID, actorUserID)
		}
		if _, canShare, _ := share.CanShareWorkspace(ownerTC, wsView); !canShare {
			return idx.DirectThreadPermission(ownerUserID, th.ID, actorUserID)
		}
	}
	return perm
}

// CancelSharedUserRuns cancels active turns AND evicts any idle pooled ACP connections
// triggered by actorUserID on ownerUserID's thread (or all threads belonging to ownerUserID
// when threadID == "").
func (r *Runtime) CancelSharedUserRuns(ownerUserID int64, threadID string, actorUserID int64) {
	if ownerUserID <= 0 || actorUserID <= 0 {
		return
	}
	type target struct {
		threadID string
		agentID  string
		run      *activeRun
	}
	prefix := fmt.Sprintf("%d:", ownerUserID)
	var targets []target
	r.mu.Lock()
	for k, cur := range r.active {
		if cur == nil || !strings.HasPrefix(k, prefix) {
			continue
		}
		tid := strings.TrimPrefix(k, prefix)
		if threadID != "" && tid != threadID {
			continue
		}
		if cur.triggeredByUserID == actorUserID {
			targets = append(targets, target{threadID: tid, agentID: cur.agentID, run: cur})
		}
	}
	r.mu.Unlock()
	for _, t := range targets {
		r.cancelRunIfActive(ownerUserID, t.threadID, t.run)
		if st, ok := r.transport.(sharedCancelTransport); ok {
			st.CancelSharedThread(ownerUserID, actorUserID, t.threadID, t.agentID)
		}
	}
	// Always evict any idle pooled ACP subprocesses for (ownerUserID, actorUserID, threadID)
	// so revoked collaborators never retain live bwrap mounts until ACPIdleTTL.
	if st, ok := r.transport.(sharedCancelTransport); ok {
		st.CancelSharedThread(ownerUserID, actorUserID, threadID, "")
	}
}

// CancelAllRunsByUser cancels all active runs owned by userID OR triggered by userID.
func (r *Runtime) CancelAllRunsByUser(userID int64) {
	if userID <= 0 {
		return
	}
	type target struct {
		ownerID  int64
		threadID string
		run      *activeRun
	}
	var targets []target
	r.mu.Lock()
	for k, cur := range r.active {
		if cur == nil {
			continue
		}
		var ownerID int64
		var tid string
		if idx := strings.IndexByte(k, ':'); idx > 0 {
			_, _ = fmt.Sscanf(k[:idx], "%d", &ownerID)
			tid = k[idx+1:]
		}
		if ownerID == userID || cur.triggeredByUserID == userID {
			targets = append(targets, target{ownerID: ownerID, threadID: tid, run: cur})
		}
	}
	r.mu.Unlock()
	for _, t := range targets {
		r.cancelRunIfActive(t.ownerID, t.threadID, t.run)
	}
	if st, ok := r.transport.(sharedCancelTransport); ok {
		st.CancelUserConnections(userID)
	}
}

func (r *Runtime) Cancel(tc *tenant.Context, threadID string) {
	_ = r.CancelThreadAndRun(tc, threadID, nil)
}

// CancelThreadAndRun keeps the next queued prompt from starting until the
// transport has cancelled the outgoing turn and any agent switch has committed.
func (r *Runtime) CancelThreadAndRun(tc *tenant.Context, threadID string, fn func() error) error {
	return r.WithThreadLock(tc.UserID, threadID, func() error {
		r.cancelCurrent(tc.UserID, threadID)
		if fn != nil {
			return fn()
		}
		return nil
	})
}

func (r *Runtime) ResetThread(tc *tenant.Context, threadID string) {
	_ = r.ResetThreadAndRun(tc, threadID, nil)
}

// ResetThreadAndRun advances the thread's session generation, cancels active work,
// clears guide caches, resets transport state, and runs fn while holding the per-thread
// serialization lock so an outgoing turn cannot restore an invalidated ACP session.
func (r *Runtime) ResetThreadAndRun(tc *tenant.Context, threadID string, fn func() error) error {
	key := runKey(tc.UserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	r.mu.Lock()
	if r.active[key] != nil {
		r.sessionGen[key]++
	} else {
		delete(r.sessionGen, key)
	}
	delete(r.pendingAutoTitle, key)
	r.mu.Unlock()

	r.cancelCurrent(tc.UserID, threadID)
	r.clearCollabGuideState(tc.UserID, threadID)
	if r.transport != nil {
		r.transport.ResetThread(tc.UserID, threadID)
	}
	if fn != nil {
		return fn()
	}
	return nil
}

func (r *Runtime) persistSessionIfCurrent(
	tc *tenant.Context,
	workspaceID, threadID, agentID, acpSessionID string,
	expectedGen uint64,
	newSession bool,
	collabSig string,
) bool {
	return r.persistSessionIfCurrentForOwner(tc.UserID, workspaceID, threadID, agentID, agentID, acpSessionID, expectedGen, newSession, collabSig)
}

func (r *Runtime) persistSessionIfCurrentForOwner(
	ownerUserID int64,
	workspaceID, threadID, sessionKey, actorID, acpSessionID string,
	expectedGen uint64,
	newSession bool,
	collabSig string,
) bool {
	key := runKey(ownerUserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	r.mu.Lock()
	stale := r.sessionGen[key] != expectedGen
	r.mu.Unlock()
	if stale {
		return false
	}
	if newSession {
		_, err := r.journal.AppendForUser(ownerUserID, journal.EventThreadUpdated, workspaceID, threadID, "", actorID, map[string]any{
			"acpSessions":       map[string]string{sessionKey: acpSessionID},
			"preserveUpdatedAt": true,
		})
		if err != nil {
			slog.Error("failed to save ACP session", "ownerUserID", ownerUserID, "threadID", threadID, "sessionKey", sessionKey, "err", err)
			return false
		}
	}
	if collabSig != "" {
		r.markCollabGuideSent(ownerUserID, threadID, sessionKey, collabSig)
	}
	return true
}

func collabGuideKey(userID int64, threadID, agentID string) string {
	return fmt.Sprintf("%d:%s:%s", userID, threadID, agentID)
}

func (r *Runtime) sentCollabGuideSignature(userID int64, threadID, agentID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.collabGuideSent[collabGuideKey(userID, threadID, agentID)]
}

func (r *Runtime) markCollabGuideSent(userID int64, threadID, agentID, sig string) {
	if sig == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.collabGuideSent) > 4096 {
		clear(r.collabGuideSent)
	}
	r.collabGuideSent[collabGuideKey(userID, threadID, agentID)] = sig
}

func (r *Runtime) clearCollabGuideState(userID int64, threadID string) {
	prefix := fmt.Sprintf("%d:%s:", userID, threadID)
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.collabGuideSent {
		if strings.HasPrefix(k, prefix) {
			delete(r.collabGuideSent, k)
		}
	}
}
