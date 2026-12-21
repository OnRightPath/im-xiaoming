package actor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type activeRun struct {
	cancel     context.CancelFunc
	agentID    string
	done       chan struct{}
	background bool
	scope      ExecutionScope
}

// Runtime is the single unified Actor scheduler with strict per-thread serialization.
type Runtime struct {
	patchDir  string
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
	key := runKey(tc.UserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	st, err := r.proj.StateFor(tc.UserID)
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
	if immediate != nil && immediate.scope.OwnerKind == "agenda" {
		scope := immediate.scope
		state, _ := st.AgendaSnapshot()
		run := state.FindRun(scope.OwnerID, scope.RunID)
		if scope.WorkspaceID != th.WorkspaceID || scope.ActionID != th.ScheduledJobID || !state.Items[scope.OwnerID].CurrentRun(run) || run.ActionID != scope.ActionID || run.ThreadID != threadID || run.Status != "running" {
			return SendResult{}, policy.ErrInvalidInput
		}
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
			r.kickStrandedQueueLocked(tc, th)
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
		result, err := r.enqueue(tc, th, item, interrupt)
		if err != nil || result.Duplicate {
			return result, err
		}
		if interrupt {
			r.cancelRunIfActive(tc.UserID, threadID, cur)
		}
		return result, nil
	}
	if len(th.Queue) > 0 {
		r.mu.Unlock()
		result, err := r.enqueue(tc, th, item, interrupt)
		if err != nil {
			return result, err
		}
		r.kickStrandedQueueLocked(tc, th)
		return result, nil
	}
	ctx, cancel := context.WithCancel(r.closeCtx)
	run := immediate
	if run == nil {
		run = &activeRun{}
	}
	run.cancel, run.agentID = cancel, th.AgentID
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
	result, err := r.commitSend(tc.UserID, item, events)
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
	go r.runThreadLoop(ctx, tc, threadID, item, run.done)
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
	key := runKey(tc.UserID, threadID)
	unlock := r.lockThreadQueue(key)
	defer unlock()

	r.mu.Lock()
	stale := r.sessionGen[key] != expectedGen
	r.mu.Unlock()
	if stale {
		return false
	}
	if newSession {
		_, err := r.journal.Append(tc, journal.EventThreadUpdated, workspaceID, threadID, "", agentID, map[string]any{
			"acpSessions":       map[string]string{agentID: acpSessionID},
			"preserveUpdatedAt": true,
		})
		if err != nil {
			slog.Error("failed to save ACP session", "userID", tc.UserID, "threadID", threadID, "agentID", agentID, "err", err)
			return false
		}
	}
	if collabSig != "" {
		r.markCollabGuideSent(tc.UserID, threadID, agentID, collabSig)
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
