package policy

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"im-xiaoming/internal/kernel/tenant"
)

var (
	ErrQuotaExceeded = errors.New("tenant cost quota exceeded")
	ErrRateLimited   = errors.New("rate limit exceeded")
	ErrAgentDenied   = errors.New("agent not authorized for tenant")
	ErrModelDenied   = errors.New("model not authorized for tenant")
	ErrInvalidInput  = errors.New("invalid input")
	ErrNotFound      = errors.New("not found")
)

// UsageProvider exposes recent cost totals for quota enforcement.
type UsageProvider interface {
	UsageWindowUSD(userID int64) (cost2h, cost24h float64)
}

type pendingApproval struct {
	autoOption        string
	requestID         string
	triggeredByUserID int64
	userID            int64
	workspaceID       string
	threadID          string
	turnID            string
	ch                chan string
	export            *projectApproval
	options           []string
	reserved          bool
	decided           bool
	cancelled         bool
}

type ProjectSelection struct {
	Files   []string `json:"files"`
	History bool     `json:"history"`
}

type projectApproval struct {
	candidates []string
	selection  ProjectSelection
}

// ApprovalReservation represents an exclusive in-flight claim on a pending tool approval
// while its decision is being durably recorded in the Journal.
type ApprovalReservation struct {
	RequestID         string
	TriggeredByUserID int64
	UserID            int64
	WorkspaceID       string
	ThreadID          string
	TurnID            string
	pending           *pendingApproval
	selection         *ProjectSelection
}

// IsRestrictedApproval reports whether this reservation is an isolated/directory
// host approval that must never be decided by cross-tenant collaborators.
func (r *ApprovalReservation) IsRestrictedApproval() bool {
	if r == nil || r.pending == nil {
		return false
	}
	return r.pending.export != nil || len(r.pending.options) > 0
}

// SelectProject validates a subset of the frozen manifest before journaling.
// Only CommitApproval publishes it to the waiting turn.
func (r *ApprovalReservation) SelectProject(option string, selection *ProjectSelection) error {
	if r.pending.options != nil && !slices.Contains(r.pending.options, option) {
		return ErrInvalidInput
	}
	export := r.pending.export
	if export == nil || option != "allow_once" {
		if selection != nil || export != nil && option != "reject_once" {
			return ErrInvalidInput
		}
		return nil
	}
	if selection == nil || selection.Files == nil || len(selection.Files) > len(export.candidates) {
		return ErrInvalidInput
	}
	seen := make(map[string]bool, len(selection.Files))
	for _, name := range selection.Files {
		if _, ok := slices.BinarySearch(export.candidates, name); !ok || seen[name] {
			return ErrInvalidInput
		}
		seen[name] = true
	}
	r.selection = &ProjectSelection{Files: slices.Clone(selection.Files), History: selection.History}
	return nil
}

// Gate is the single enforcement choke point for tenant authorization,
// agent/model allowlists, cost quota circuit breaking, workspace path containment,
// PTY authorization, and interactive tool approval.
type Gate struct {
	usage UsageProvider

	mu        sync.Mutex
	approvals map[string]*pendingApproval
}

func NewGate(usage UsageProvider) *Gate {
	return &Gate{
		usage:     usage,
		approvals: make(map[string]*pendingApproval),
	}
}

// AuthorizeAdmin verifies the caller holds admin privileges.
func (g *Gate) AuthorizeAdmin(tc *tenant.Context) error {
	if tc == nil {
		return tenant.ErrUnauthenticated
	}
	if !tc.IsAdmin() {
		return tenant.ErrForbidden
	}
	return nil
}

// AuthorizeTurn verifies agent access, model access, and 2h/24h cost quotas before dispatching an Actor.
func (g *Gate) AuthorizeTurn(tc *tenant.Context, agentID, model string) error {
	if tc == nil {
		return tenant.ErrUnauthenticated
	}
	if agentID != "" && !tc.AllowsAgent(agentID) {
		return fmt.Errorf("%w: %s", ErrAgentDenied, agentID)
	}
	if !tc.AllowsModel(model) {
		return fmt.Errorf("%w: %s", ErrModelDenied, model)
	}
	if g.usage != nil && !tc.IsAdmin() {
		c2h, c24h := g.usage.UsageWindowUSD(tc.UserID)
		if tc.QuotaLimit2h > 0 && c2h >= tc.QuotaLimit2h {
			return fmt.Errorf("%w: 2h spend $%.2f >= limit $%.2f", ErrQuotaExceeded, c2h, tc.QuotaLimit2h)
		}
		if tc.QuotaLimitDay > 0 && c24h >= tc.QuotaLimitDay {
			return fmt.Errorf("%w: 24h spend $%.2f >= limit $%.2f", ErrQuotaExceeded, c24h, tc.QuotaLimitDay)
		}
	}
	return nil
}

// AuthorizeWorkspacePath verifies tenant containment for both workspace root and relative target.
func (g *Gate) AuthorizeWorkspacePath(tc *tenant.Context, rootPath, relPath string) (string, string, error) {
	if tc == nil {
		return "", "", tenant.ErrUnauthenticated
	}
	safeRoot, err := tc.ResolveWorkspacePath(rootPath)
	if err != nil {
		return "", "", err
	}
	if relPath == "" || relPath == "." {
		return safeRoot, safeRoot, nil
	}
	target, err := tenant.ResolveInside(safeRoot, relPath)
	if err != nil {
		return "", "", err
	}
	return safeRoot, target, nil
}

// AuthorizePTY verifies tenant containment before launching an interactive shell.
func (g *Gate) AuthorizePTY(tc *tenant.Context, cwd string) (string, error) {
	if tc == nil {
		return "", tenant.ErrUnauthenticated
	}
	return tc.ResolveWorkspacePath(cwd)
}

// RegisterApproval creates a wait channel for an asynchronous tool approval prompt.
func (g *Gate) RegisterApproval(requestID string, userID int64, threadID string) <-chan string {
	return g.RegisterActorApproval(requestID, userID, userID, threadID)
}

// RegisterActorApproval binds the execution principal independently of the journal owner.
func (g *Gate) RegisterActorApproval(requestID string, userID, actorID int64, threadID string) <-chan string {
	return g.registerApproval(requestID, userID, actorID, threadID, nil)
}

// The selection is readable after the approval channel returns allow_once.
func (g *Gate) RegisterProjectApproval(requestID string, userID int64, threadID string, sortedFiles []string) (<-chan string, *ProjectSelection) {
	export := &projectApproval{candidates: sortedFiles}
	return g.registerApproval(requestID, userID, userID, threadID, export), &export.selection
}

func (g *Gate) RegisterDirectoryApproval(requestID string, userID int64, threadID string, options []string) <-chan string {
	return g.registerApproval(requestID, userID, userID, threadID, nil, options...)
}

func (g *Gate) registerApproval(requestID string, userID, actorID int64, threadID string, export *projectApproval, options ...string) <-chan string {
	ch := make(chan string, 1)
	g.mu.Lock()
	g.approvals[requestID] = &pendingApproval{
		requestID:         requestID,
		triggeredByUserID: actorID,
		userID:            userID,
		threadID:          threadID,
		ch:                ch,
		export:            export,
		options:           slices.Clone(options),
	}
	g.mu.Unlock()
	return ch
}

// AttachApprovalTurn binds authoritative workspace and turn metadata from the journal stream
// onto an already-registered pending approval.
func (g *Gate) AttachApprovalTurn(requestID string, userID int64, workspaceID, threadID, turnID string) {
	if g == nil || requestID == "" {
		return
	}
	g.mu.Lock()
	if p, ok := g.approvals[requestID]; ok && p.userID == userID && (p.threadID == "" || p.threadID == threadID) {
		if workspaceID != "" {
			p.workspaceID = workspaceID
		}
		if p.threadID == "" && threadID != "" {
			p.threadID = threadID
		}
		if turnID != "" {
			p.turnID = turnID
		}
	}
	g.mu.Unlock()
}

func (g *Gate) UnregisterApproval(requestID string) {
	g.mu.Lock()
	if p, ok := g.approvals[requestID]; ok {
		p.cancelled = true
		delete(g.approvals, requestID)
	}
	g.mu.Unlock()
}

// ReserveApproval exclusively claims a pending tool approval belonging to userID
// without releasing the waiting agent until CommitApproval is called.
func (g *Gate) ReserveApproval(userID int64, requestID string) (*ApprovalReservation, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.approvals[requestID]
	if !ok || p.userID != userID || p.reserved || p.decided || p.cancelled {
		return nil, false
	}
	p.reserved = true
	return &ApprovalReservation{
		RequestID:         p.requestID,
		TriggeredByUserID: p.triggeredByUserID,
		UserID:            p.userID,
		WorkspaceID:       p.workspaceID,
		ThreadID:          p.threadID,
		TurnID:            p.turnID,
		pending:           p,
	}, true
}

// CommitApproval finalizes a previously reserved approval and delivers optionID
// to the waiting agent callback.
func (g *Gate) CommitApproval(resv *ApprovalReservation, optionID string) bool {
	if resv == nil || resv.pending == nil {
		return false
	}
	g.mu.Lock()
	p, ok := g.approvals[resv.RequestID]
	if !ok || p != resv.pending || !p.reserved || p.decided || p.cancelled {
		g.mu.Unlock()
		return false
	}
	if p.options != nil && !slices.Contains(p.options, optionID) {
		g.mu.Unlock()
		g.RestoreApproval(resv)
		return false
	}
	if p.export != nil && optionID == "allow_once" {
		if resv.selection == nil {
			g.mu.Unlock()
			g.RestoreApproval(resv)
			return false
		}
		p.export.selection = *resv.selection
	}
	p.decided = true
	delete(g.approvals, resv.RequestID)
	g.mu.Unlock()

	select {
	case p.ch <- optionID:
	default:
	}
	return true
}

// RestoreApproval releases a reservation after persistence fails so the waiting
// callback remains blocked and the caller can safely retry.
func (g *Gate) RestoreApproval(resv *ApprovalReservation) {
	if resv == nil || resv.pending == nil {
		return
	}
	g.mu.Lock()
	if p, ok := g.approvals[resv.RequestID]; ok && p == resv.pending && p.reserved && !p.decided && !p.cancelled {
		p.reserved = false
	}
	g.mu.Unlock()
}

// DecideApproval unblocks a pending tool approval belonging to userID.
func (g *Gate) DecideApproval(userID int64, requestID, optionID string) bool {
	resv, ok := g.ReserveApproval(userID, requestID)
	if !ok {
		return false
	}
	return g.CommitApproval(resv, optionID)
}

func (g *Gate) CancelThreadApprovals(userID int64, threadID string) {
	g.mu.Lock()
	var targets []*pendingApproval
	for id, p := range g.approvals {
		if p.userID == userID && p.threadID == threadID {
			p.cancelled = true
			targets = append(targets, p)
			delete(g.approvals, id)
		}
	}
	g.mu.Unlock()
	for _, p := range targets {
		select {
		case p.ch <- "":
		default:
		}
	}
}

// MarkToolReady publishes the preferred approval option only after the request is journaled.
func (g *Gate) MarkToolReady(userID int64, threadID, id, option string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.approvals[id]; p != nil && p.userID == userID && p.threadID == threadID && p.turnID != "" && p.export == nil && len(p.options) == 0 {
		p.autoOption = option
	}
}

func (g *Gate) ReadyTools(userID int64, threadID string) map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ready := map[string]string{}
	for id, p := range g.approvals {
		if p.userID == userID && p.threadID == threadID && p.autoOption != "" {
			ready[id] = p.autoOption
		}
	}
	return ready
}
