package actor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

type Profile string

const (
	ProfileChat   Profile = "chat"
	ProfileReview Profile = "review"
	ProfileLearn  Profile = "learn"
	ProfileTitle  Profile = "title"

	sideActorTimeout    = 90 * time.Second
	autoSnapshotTimeout = 3 * time.Second
)

type OptionChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ConfigOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Category     string         `json:"category,omitempty"`
	CurrentValue string         `json:"currentValue"`
	Options      []OptionChoice `json:"options"`
}

type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"inputHint,omitempty"`
}

type AgentMeta struct {
	AgentID       string         `json:"agentId"`
	CurrentMode   string         `json:"currentMode,omitempty"`
	Modes         []OptionChoice `json:"modes,omitempty"`
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
	Commands      []SlashCommand `json:"commands,omitempty"`
}

type StreamEvent struct {
	Type string
	Data any
}

type ExecutionScope struct {
	OwnerKind   string
	OwnerID     string
	ActionID    string
	RunID       string
	WorkspaceID string
}

type scopeContextKey struct{}
type backgroundRunKey struct{}

type RunRequest struct {
	WorkspaceID        string
	PeerGuide          string
	Background         bool
	Scope              ExecutionScope
	Guest              *GuestRequest
	IsolationRevision  string
	Files              map[string]runner.File
	Tenant             *tenant.Context
	ThreadID           string
	ACPSessionID       string
	Agent              *store.AgentRecord
	CWD                string
	Profile            Profile
	Prompt             string
	FreshSessionPrompt string
	buildFresh         func(context.Context) (string, error)
	CurrentApproval    func() string
	PermissionProfile  string
	AutoApprove        bool
	Mode               string
	Model              string
	FastMode           string
	ThinkingEffort     string
	OnEvent            func(StreamEvent)
}

type RunResult struct {
	Changes            map[string]*runner.File
	ACPSessionID       string
	StopReason         string
	InputTokens        int64
	OutputTokens       int64
	CachedReadTokens   int64
	TokenUsageReported bool
	CostReported       bool
	ContextSize        int64
	ContextUsed        int64
	CostUSD            float64
	DurationMs         int64
	Meta               *AgentMeta
}

type Transport interface {
	RunTurn(ctx context.Context, req RunRequest) (*RunResult, error)
	CancelThread(userID int64, threadID, agentID string)
	ResetThread(userID int64, threadID string)
	CloseAll()
}

// MetaProber is optionally implemented by Transport to discover live ACP models, modes, and options.
type MetaProber interface {
	ProbeAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd, model, threadID string) (*AgentMeta, error)
}

// PrivacySyncer is optionally implemented by Transport to evict idle pooled connections
// whose mounted FUSE/MCP privacy state no longer matches a user's updated preference.
type PrivacySyncer interface {
	EvictUserPrivacyMismatch(userID int64) int
}

// GlobalPrivacySyncer is optionally implemented by Transport to evict idle pooled
// connections across all users after a global privacy toggle changes.
type GlobalPrivacySyncer interface {
	EvictAllPrivacyMismatch() int
}

type activeRun struct {
	cancel      context.CancelFunc
	agentID     string
	done        chan struct{}
	autoApprove *bool
	scope       ExecutionScope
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

func (r *Runtime) ProbeAgent(ctx context.Context, tc *tenant.Context, agentID, workspaceID, model, threadID string) (*AgentMeta, error) {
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
	return prober.ProbeAgent(ctx, tc, ag, cwd, model, threadID)
}

// RefreshUserPrivacy evicts idle pooled transport connections for userID whose
// privacy overlay state no longer matches the user's current setting.
func (r *Runtime) RefreshUserPrivacy(userID int64) int {
	if syncer, ok := r.transport.(PrivacySyncer); ok {
		return syncer.EvictUserPrivacyMismatch(userID)
	}
	return 0
}

// RefreshAllPrivacy evicts idle pooled transport connections across all users whose
// privacy overlay state no longer matches the effective server/user privacy setting.
func (r *Runtime) RefreshAllPrivacy() int {
	if syncer, ok := r.transport.(GlobalPrivacySyncer); ok {
		return syncer.EvictAllPrivacyMismatch()
	}
	return 0
}

type SendResult struct {
	Queued      bool   `json:"queued"`
	Duplicate   bool   `json:"duplicate,omitempty"`
	TurnID      string `json:"turnId,omitempty"`
	QueueItemID string `json:"queueItemId,omitempty"`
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

type MessageRequest struct {
	PracticeAgent     string `json:"practiceAgent,omitempty"`
	PracticeWorkspace string `json:"practiceWorkspace,omitempty"`
	ThreadID          string `json:"threadId"`
	Content           string `json:"content"`
	Interrupt         bool   `json:"interrupt"`
	ClientID          string `json:"clientId"`
	RetryTurnID       string `json:"retryTurnId,omitempty"`
}

func (r *Runtime) SubmitMessage(tc *tenant.Context, req MessageRequest) (SendResult, error) {
	return r.submitMessage(tc, req, nil)
}

type MessageRun struct {
	ID     string
	Done   <-chan struct{}
	Cancel func()
}

func (r *Runtime) StartMessage(tc *tenant.Context, threadID, content string, autoApprove bool) (MessageRun, error) {
	return r.StartScopedMessage(tc, ExecutionScope{}, threadID, content, autoApprove)
}

func (r *Runtime) StartScopedMessage(tc *tenant.Context, scope ExecutionScope, threadID, content string, autoApprove bool) (MessageRun, error) {
	run := &activeRun{done: make(chan struct{}), autoApprove: &autoApprove, scope: scope}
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

	if run.autoApprove != nil {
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
	r.sessionGen[key]++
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
			if cur.autoApprove != nil {
				th.AutoApprove = *cur.autoApprove
			}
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
		callable := r.callableAgentsForThread(tc, th)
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

func (r *Runtime) isAgentCallable(tc *tenant.Context, ag *store.AgentRecord) bool {
	return ag != nil && ag.Enabled && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin())
}

func (r *Runtime) callableAgentsForThread(tc *tenant.Context, th *projection.ThreadView) []*store.AgentRecord {
	if r.control == nil {
		return nil
	}
	all, _ := r.control.ListAgents()
	return r.agentRoster(tc, th, all, false)
}

// Keep group members first when aliases overlap. During mention parsing retain
// disabled isolated aliases so they can be denied instead of falling through.
func (r *Runtime) agentRoster(tc *tenant.Context, th *projection.ThreadView, all []*store.AgentRecord, mentions bool) []*store.AgentRecord {
	var out []*store.AgentRecord
	byID := make(map[string]*store.AgentRecord, len(all))
	for _, ag := range all {
		if r.isAgentCallable(tc, ag) || mentions && ag.IsIsolated() {
			byID[ag.ID] = ag
		}
	}
	if th != nil && th.Kind == "group" {
		for _, id := range th.GroupMembers {
			if ag := byID[id]; ag != nil {
				out = append(out, ag)
				delete(byID, id)
			}
		}
	}
	for _, ag := range all {
		if byID[ag.ID] != nil {
			out = append(out, ag)
		}
	}
	return out
}

func (r *Runtime) resolveTargetAgents(tc *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	targets, err := r.selectAgents(tc, th, prompt)
	if err != nil {
		return nil, err
	}
	for _, ag := range targets {
		if ag.IsIsolated() != targets[0].IsIsolated() {
			return nil, errors.New("请分开发送给隔离代理和普通代理")
		}
	}
	return targets, nil
}

func (r *Runtime) selectAgents(tc *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	var out []*store.AgentRecord
	command := IsSlashCommand(prompt)
	if r.control == nil {
		return nil, errors.New("no enabled agent available")
	}
	if !command && strings.ContainsAny(prompt, "@＠") {
		all, err := r.control.ListAgents()
		if err != nil {
			return nil, err
		}
		matched := matchMentionedAgents(prompt, r.agentRoster(tc, th, all, true))
		for _, ag := range matched {
			if !r.isAgentCallable(tc, ag) {
				return nil, policy.ErrAgentDenied
			}
		}
		// Reserved IDs must match an actual isolated recipient, even after removal.
		for _, id := range grouprouting.IsolatedMentions(prompt) {
			if !slices.ContainsFunc(matched, func(ag *store.AgentRecord) bool {
				return ag.IsIsolated() && (strings.EqualFold(ag.ID, id) || strings.EqualFold(ag.ID, strings.TrimRight(id, ".")))
			}) {
				return nil, policy.ErrAgentDenied
			}
		}
		if len(matched) > 0 {
			return matched, nil
		}
	}

	if th.Kind != "group" || len(th.GroupMembers) == 0 {
		if th.AgentID != "" {
			if !tc.AllowsAgent(th.AgentID) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, th.AgentID)
			}
			if r.control != nil {
				if ag, err := r.control.GetAgent(th.AgentID); err == nil && ag != nil && ag.AdminOnly && !tc.IsAdmin() {
					return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, th.AgentID)
				}
			}
		}
		if ag := r.pickAgent(tc, th.AgentID); ag != nil && (!command || th.AgentID == "" || ag.ID == th.AgentID) {
			return []*store.AgentRecord{ag}, nil
		}
		return nil, errors.New("no enabled agent available")
	}

	if th.GroupMode == "free" && !command {
		for _, id := range th.GroupMembers {
			if ag, err := r.control.GetAgent(id); err == nil && r.isAgentCallable(tc, ag) {
				out = append(out, ag)
			} else if strings.HasPrefix(id, "isolated-") {
				return nil, policy.ErrAgentDenied
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%w: no authorized group member available", policy.ErrAgentDenied)
		}
		return out, nil
	}

	hostID := groupHostID(th)
	if hostID != "" && !tc.AllowsAgent(hostID) {
		return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, hostID)
	}
	if ag, err := r.control.GetAgent(hostID); err == nil && r.isAgentCallable(tc, ag) {
		out = append(out, ag)
		return out, nil
	}
	if hostID != "" && r.control != nil {
		if ag, err := r.control.GetAgent(hostID); err == nil && ag != nil && ag.AdminOnly && !tc.IsAdmin() {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, hostID)
		}
	}
	return nil, errors.New("no enabled agent available")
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
		PermissionProfile:  th.PermissionProfile, AutoApprove: th.AutoApprove,
		Mode:            th.Mode,
		Model:           modelName,
		ThinkingEffort:  effort,
		FastMode:        fastMode,
		CurrentApproval: func() string { return r.approvalProfile(tc, th.ID) },
		OnEvent: func(ev StreamEvent) {
			stream.onEvent(ev)
			if ev.Type == "permission_request" && streamCtx.Err() == nil && ctx.Value(backgroundRunKey{}) != true && scope.RunID == "" && r.policy != nil {
				data, _ := ev.Data.(map[string]any)
				id, _ := data["requestId"].(string)
				options, _ := data["options"].([]map[string]any)
				for _, opt := range options {
					if option, _ := opt["optionId"].(string); opt["kind"] == "allow_once" && option != "" {
						r.policy.MarkToolReady(tc.UserID, th.ID, id, option)
						r.ApprovePendingTools(tc, th.ID)
						break
					}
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

	// Automatically summarize a concise semantic title in the background after the first completed turn.
	if status == "done" {
		source := titleSource{agentID: ag.ID, turnID: turnID, revision: isolationRevision}
		if expectedTitle, shouldTitle := r.popPendingAutoTitle(tc.UserID, th.ID); shouldTitle {
			r.triggerAutoTitleAsync(tc, th.ID, expectedTitle, source)
		} else if isPlaceholderTitle(th.Title) {
			r.triggerAutoTitleAsync(tc, th.ID, th.Title, source)
		}
	}

	return actorTurnOutcome{
		text:        stream.fullText.String(),
		canContinue: sessionCurrent && res.StopReason == "end_turn" && len(askCards) == 0,
	}
}

type mentionAlias struct {
	text  string
	runes []rune
	agent *store.AgentRecord
	tier  int // 0 = exact agent ID, 1 = single-token display name, 2 = multi-word display name
	rank  int
}

func isASCIIIdentRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-'
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9')
}

// matchMentionedAgents finds unique callable agents mentioned via '@' or full-width '＠'
// in order of appearance, skipping fenced/inline code blocks (including unclosed fences)
// and email-like prefixes.
// Exact Agent IDs always take priority over display names so picking "@codex" followed by
// prose like "qq 登录是什么问题" never gets hijacked by another agent named "Codex qq".
func matchMentionedAgents(text string, candidates []*store.AgentRecord) []*store.AgentRecord {
	if len(candidates) == 0 || !strings.ContainsAny(text, "@＠") {
		return nil
	}
	stripped := grouprouting.MentionText(text)
	if !strings.ContainsAny(stripped, "@＠") {
		return nil
	}

	aliases := make([]mentionAlias, 0, len(candidates)*2)
	for rank, ag := range candidates {
		if ag == nil {
			continue
		}
		id := strings.TrimSpace(ag.ID)
		if id != "" {
			aliases = append(aliases, mentionAlias{text: id, runes: []rune(id), agent: ag, tier: 0, rank: rank})
		}
		name := strings.TrimSpace(ag.Name)
		if name != "" && !strings.EqualFold(name, id) {
			tier := 1
			if strings.ContainsAny(name, " \t") {
				tier = 2
			}
			aliases = append(aliases, mentionAlias{text: name, runes: []rune(name), agent: ag, tier: tier, rank: rank})
		}
	}
	if len(aliases) == 0 {
		return nil
	}
	sort.SliceStable(aliases, func(i, j int) bool {
		if aliases[i].tier != aliases[j].tier {
			return aliases[i].tier < aliases[j].tier
		}
		if len(aliases[i].runes) != len(aliases[j].runes) {
			return len(aliases[i].runes) > len(aliases[j].runes)
		}
		return aliases[i].rank < aliases[j].rank
	})

	runes := []rune(stripped)
	var out []*store.AgentRecord
	picked := map[string]bool{}

	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' && runes[i] != '＠' {
			continue
		}
		if i > 0 && grouprouting.DisallowedBeforeMention(runes[i-1]) {
			continue
		}
		rest := runes[i+1:]
		if len(rest) == 0 {
			break
		}
		for _, al := range aliases {
			n := len(al.runes)
			if len(rest) < n {
				continue
			}
			if !strings.EqualFold(string(rest[:n]), al.text) {
				continue
			}
			if n < len(rest) {
				next := rest[n]
				if next == '@' || next == '＠' {
					continue
				}
				lastAlias := al.runes[n-1]
				if isASCIIIdentRune(lastAlias) {
					if isASCIIIdentRune(next) {
						continue
					}
					if next == '.' && n+1 < len(rest) && isASCIIAlphaNum(rest[n+1]) {
						continue
					}
				}
			}
			if !picked[al.agent.ID] {
				picked[al.agent.ID] = true
				out = append(out, al.agent)
			}
			i += n
			break
		}
	}
	return out
}

func (r *Runtime) approvalProfile(tc *tenant.Context, threadID string) string {
	if st, err := r.proj.StateFor(tc.UserID); err == nil {
		if th, ok := st.GetThread(threadID); ok {
			return sandbox.Profile(th.PermissionProfile, th.AutoApprove)
		}
	}
	return sandbox.Strict
}

func (r *Runtime) ApprovePendingTools(tc *tenant.Context, threadID string) {
	if r.policy == nil {
		return
	}
	for id, option := range r.policy.ReadyTools(tc.UserID, threadID) {
		if r.approvalProfile(tc, threadID) != sandbox.Automatic {
			return
		}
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
