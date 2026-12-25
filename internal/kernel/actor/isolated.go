package actor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/pkg/sensitive"
	"im-xiaoming/internal/store"
)

func (r *Runtime) SetPatchDir(dir string) {
	r.patchDir = dir
	projectbroker.Sweep(dir, r.patchNeedsRecovery)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-r.closeCtx.Done():
				return
			case <-ticker.C:
				projectbroker.Sweep(dir, r.patchNeedsRecovery)
			}
		}
	}()
}

func (r *Runtime) patchNeedsRecovery(scope projectbroker.Scope, id string) bool {
	st, err := r.proj.StateFor(scope.User)
	if err != nil {
		return true
	}
	v, _, ok := st.PatchForTurn(scope.Workspace, scope.Thread, scope.Turn)
	return ok && v.ID == id && (v.Status == "applying" || v.Status == "reverting")
}

// Only the destination is shown on the approval card. The revision is
// private to the invocation and must never be serialized into the journal.
type IsolationTarget struct {
	MemoryMiB  int                `json:"memoryMiB,omitempty"`
	Projects   []IsolationProject `json:"-"`
	Revision   string             `json:"-"`
	ProfileKey string             `json:"-"`
	Remote     string             `json:"remote,omitempty"`
	Image      string             `json:"image"`
	Hosts      []string           `json:"hosts,omitempty"`
}

type IsolationProject struct {
	ID, Root, Trees string
}

type GuestRequest struct {
	Progress     func(string)
	Reserve      func(context.Context) (<-chan struct{}, error)
	RetainBudget func(func())
	Launch       runner.Launch
	Check        func(context.Context) error
	ReadFiles    func(context.Context) (map[string]runner.File, error)
	Stopped      func()
}

type isolationTransport interface {
	IsolationTarget(context.Context, *tenant.Context, *store.AgentRecord) (IsolationTarget, error)
}

func (r *Runtime) isolationTarget(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (IsolationTarget, error) {
	v, ok := r.transport.(isolationTransport)
	if !ok || !tc.IsAdmin() {
		return IsolationTarget{}, tenant.ErrForbidden
	}
	return v.IsolationTarget(ctx, tc, ag)
}

type projectGrant struct {
	guest    *GuestRequest
	finish   func() error
	snapshot *projectbroker.Snapshot
	revision string
	prompts  turnPrompts
}

// A project grant belongs to this invocation only. Neither thread auto-approve
// nor a permission option invented by the worker can grant export or writeback.
func (r *Runtime) grant(ctx context.Context, tc *tenant.Context, log turnJournal, dir string, ag *store.AgentRecord, model, userTurnID, prompt string) (*projectGrant, error) {
	if r.workspace == nil || r.policy == nil || r.patchDir == "" || !tc.IsAdmin() || log.workspaceID == "" {
		return nil, tenant.ErrForbidden
	}
	target, err := r.isolationTarget(ctx, tc, ag)
	if err != nil {
		return nil, err
	}
	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	thread, ok := st.GetThread(log.threadID)
	if !ok || thread.WorkspaceID != log.workspaceID {
		return nil, tenant.ErrForbidden
	}
	if thread.Directory != nil && thread.Directory.Agent == ag.ID && target.MemoryMiB == 0 {
		return nil, errIsolationChanged
	}
	if target.MemoryMiB != 0 && thread.Kind != "group" && thread.AgentID == ag.ID {
		grant, err := r.directoryGrant(ctx, tc, log, dir, ag, model, prompt, target, thread)
		if err != nil || grant != nil {
			return grant, err
		}
	}
	var history []*projection.TurnView
	if !IsSlashCommand(prompt) {
		turns, _ := st.ThreadTimeline(log.threadID)
		prior := splitTimelineAroundCurrentTurn(turns, userTurnID, log.turnID, prompt).beforeUser
		history = approvedExchanges(prior, ag.ID, "")
	}
	catalog, err := r.workspace.ProjectCatalog(ctx, tc, dir, st.AcceptedProjectFiles(log.workspaceID))
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	names := slices.AppendSeq(make([]string, 0, len(catalog.Files)), maps.Keys(catalog.Files))
	slices.Sort(names)
	ch, selection := r.policy.RegisterProjectApproval(id, tc.UserID, log.threadID, names)
	defer r.policy.UnregisterApproval(id)
	r.policy.AttachApprovalTurn(id, tc.UserID, log.workspaceID, log.threadID, log.turnID)
	digest := sha256.New()
	if err := json.NewEncoder(digest).Encode(catalog.Files); err != nil {
		return nil, err
	}
	ask := projection.PermissionView{
		RequestID: id, Kind: "project.export", Title: fmt.Sprintf("%s · %d 个文件可选，已过滤 %d 项", ag.Name, len(catalog.Files), catalog.Omitted),
		RawInput: map[string]any{"target": target, "files": names, "userTurnId": userTurnID, "historyPairs": len(history) / 2, "sha256": fmt.Sprintf("%x", digest.Sum(nil))},
		Options: []map[string]any{
			{"optionId": "allow_once", "name": "仅本轮发送", "kind": "allow_once"},
			{"optionId": "reject_once", "name": "取消", "kind": "reject_once"},
		},
	}
	if err = log.append(journal.EventTurnPermissionAsked, ask); err != nil {
		return nil, err
	}
	timeout := time.NewTimer(10 * time.Minute)
	defer timeout.Stop()
	select {
	case answer := <-ch:
		if answer != "allow_once" {
			return nil, context.Canceled
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timeout.C:
		_ = log.append(journal.EventTurnPermissionDecided, map[string]string{"requestId": id, "optionId": "reject_expired"})
		return nil, errors.New("副本授权已过期")
	}
	// The tenant, workspace, or agent may have changed during review.
	fresh, err := r.refreshTenantContext(tc)
	if err != nil {
		return nil, err
	}
	if !fresh.IsAdmin() {
		return nil, tenant.ErrForbidden
	}
	if err = r.policy.AuthorizeTurn(fresh, ag.ID, model); err != nil {
		return nil, err
	}
	root, err := r.resolveWorkspaceCWD(fresh, log.workspaceID)
	if err != nil || root != dir {
		return nil, tenant.ErrForbidden
	}
	if r.control != nil {
		current, err := r.control.GetAgent(ag.ID)
		if err != nil || !current.Enabled || !current.IsIsolated() || current.Command != ag.Command {
			return nil, tenant.ErrForbidden
		}
	}
	if !selection.History {
		history = nil
	}
	grant := &projectGrant{revision: target.Revision, prompts: isolatedPrompt(ag, history, dir, prompt)}
	if target.MemoryMiB != 0 {
		grant.guest = &GuestRequest{
			Launch: runner.Launch{MemoryMiB: target.MemoryMiB, Resource: runner.Resource{Access: runner.Copy}},
			Check: func(current context.Context) error {
				return r.checkGuest(current, tc, log, dir, ag, model, target, nil)
			},
			ReadFiles: func(current context.Context) (map[string]runner.File, error) {
				snap, err := catalog.Select(current, dir, selection.Files)
				if err != nil {
					return nil, err
				}
				grant.snapshot = snap
				return snap.Files, nil
			},
		}
		return grant, ctx.Err()
	}
	grant.snapshot, err = catalog.Select(ctx, dir, selection.Files)
	if err != nil {
		return nil, err
	}
	return grant, ctx.Err()
}

func (r *Runtime) stagePatch(log turnJournal, snap *projectbroker.Snapshot, changes map[string]*runner.File) error {
	edits, err := snap.Prepare(changes)
	if err != nil || len(edits) == 0 {
		return err
	}
	scope := projectbroker.Scope{User: log.userID, Workspace: log.workspaceID, Thread: log.threadID, Turn: log.turnID, Agent: log.actorID}
	v, err := (projectbroker.Patch{Scope: scope, Root: snap.Root, Edits: edits}).Save(r.patchDir)
	if err != nil {
		return err
	}
	return log.append(journal.EventTurnPatch, v)
}

// Match a completed reply to the user turn named by its own host grant.
// A timeline can also contain queued messages, other agents and rejected turns.
func approvedExchanges(turns []*projection.TurnView, agentID, replyID string) []*projection.TurnView {
	users := make(map[string]*projection.TurnView)
	var pairs []*projection.TurnView
	for _, t := range turns {
		if t.Role == "user" {
			users[t.ID] = t
			continue
		}
		if t.Role != "assistant" || t.ActorID != agentID || t.Status != "done" || replyID != "" && replyID != t.ID {
			continue
		}
		if user := users[t.IsolatedUserTurn]; user != nil {
			pairs = append(pairs, user, t)
			continue
		}
		for _, p := range t.Permissions {
			if p.Project == nil || p.Kind != "project.export" || p.ToolCallID != "" || p.Status != "approved" || p.Decision != "allow_once" {
				continue
			}
			input, _ := p.RawInput.(map[string]any)
			id, _ := input["userTurnId"].(string)
			if user := users[id]; user != nil {
				pairs = append(pairs, user, t)
			}
			break
		}
	}
	if len(pairs) > 12 {
		pairs = pairs[len(pairs)-12:]
	}
	return pairs
}

var privatePath = regexp.MustCompile(`(?i)(?:/(?:home|users|root|private|var|tmp|mnt|media|opt|srv|run)/|[a-z]:[\\/]users[\\/])[^\s"'<>，。；）)]+`)

// Keep user-provided relative paths usable. Mask local identifiers before
// truncation so cutting a secret in half cannot defeat the detector.
func isolatedText(text, cwd string) string {
	if cwd != "" && cwd != "/" {
		text = strings.ReplaceAll(text, cwd, runner.Workdir)
	}
	text = privatePath.ReplaceAllString(text, "[local path]")
	var out strings.Builder
	at := 0
	for _, span := range sensitive.DetectDeterministic(text) {
		out.WriteString(text[at:span.Start])
		out.WriteString("[redacted]")
		at = span.End
	}
	if at == 0 {
		return text
	}
	out.WriteString(text[at:])
	return out.String()
}

func isolatedPrompt(ag *store.AgentRecord, prior []*projection.TurnView, cwd, prompt string) turnPrompts {
	return projectPrompt(ag, prior, cwd, prompt, "Work only in /workspace. Changes require human review. Recheck files each turn.")
}

func projectPrompt(ag *store.AgentRecord, prior []*projection.TurnView, cwd, prompt, instruction string) turnPrompts {
	prompt = isolatedText(prompt, cwd)
	if IsSlashCommand(prompt) {
		return turnPrompts{current: prompt, fresh: prompt}
	}
	var parts []string
	if ag.SystemPrompt != "" {
		parts = append(parts, isolatedText(ag.SystemPrompt, cwd))
	}
	parts = append(parts, instruction)
	for i := 0; i+1 < len(prior); i += 2 {
		parts = append(parts, "User: "+truncateContextBody(isolatedText(prior[i].Content, cwd), 1536)+"\nAssistant: "+truncateContextBody(isolatedText(prior[i+1].Content, cwd), 2048))
	}
	parts = append(parts, "[User]\n"+prompt)
	text := strings.Join(parts, "\n\n")
	return turnPrompts{current: text, fresh: text}
}

var errIsolationChanged = errors.New("隔离收件人已变化，请确认目标后重新发送")

func isolatedTargetIDs(agents []*store.AgentRecord) []string {
	ids := []string{}
	for _, ag := range agents {
		if ag.IsIsolated() {
			ids = append(ids, ag.ID)
		}
	}
	return ids
}

// Capture the isolation boundary under the thread lock. Plain direct messages
// already have a stable ID and need no roster lookup.
func (r *Runtime) queueTargets(tc *tenant.Context, th *projection.ThreadView, text string) ([]string, error) {
	if th.Kind != "group" && !strings.ContainsAny(text, "@＠") {
		return th.DefaultIsolationTargets(text), nil
	}
	agents, err := r.resolveTargetAgents(tc, th, text)
	if err != nil {
		return nil, err
	}
	return isolatedTargetIDs(agents), nil
}

// ReviseQueueItem checks edits and retries against the original recipients.
// Only the text can change, never the binding.
func (r *Runtime) ReviseQueueItem(tc *tenant.Context, th *projection.ThreadView, item *projection.QueueItem, text string) error {
	return r.ReviseQueueItemForOwner(tc.UserID, tc, th, item, text)
}

// ReviseQueueItemForOwner validates queue text edits for both private and shared threads.
// In shared Brainstorming Mode threads, queued items always target explicit @mentioned
// non-isolated agents, so edits must keep at least one authorized non-isolated @agent mention.
func (r *Runtime) ReviseQueueItemForOwner(ownerUserID int64, tc *tenant.Context, th *projection.ThreadView, item *projection.QueueItem, text string) error {
	if r.isThreadSharedMode(ownerUserID, tc.UserID, th) {
		mentioned, err := r.resolveSharedMentions(tc, th, text)
		if err != nil {
			return err
		}
		if len(mentioned) == 0 {
			return fmt.Errorf("%w: queued message in shared thread must mention an @agent", policy.ErrInvalidInput)
		}
		item.Content = text
		return nil
	}
	targets, err := r.queueTargets(tc, th, text)
	if err != nil {
		return err
	}
	if !item.MatchesTargets(targets) || item.AccessID != directoryID(th, targets) {
		return errIsolationChanged
	}
	item.Content = text
	return nil
}

// nativeHistory excludes complete user rounds which attempted an export,
// including rejected and interrupted requests.
func nativeHistory(turns []*projection.TurnView) []*projection.TurnView {
	var out []*projection.TurnView
	for round, targets := range projection.DialogueRounds(turns) {
		if targets.Native() {
			out = append(out, round...)
		}
	}
	return out
}
