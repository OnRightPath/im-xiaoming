package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/adapter/pricing"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/remote"
	"im-xiaoming/internal/store"
)

// SystemRuntime exposes live runtime settings and idle-reclaim hooks implemented by the ACP adapter.
type SystemRuntime interface {
	NonAdminAuthPolicy() string
	SetNonAdminAuthPolicy(policy string)
	IdleTTL() time.Duration
	SetIdleTTL(ttl time.Duration)
	EvictIdleNow() int
	PoolStats() (total, inFlight int)
}

// AgentAuthInspector reports fast, non-spawning local credential status for agents.
type AgentAuthInspector interface {
	QuickState(tc *tenant.Context, ag *store.AgentRecord) (state string, detail string, canManage bool)
}

// AgentHomeInspector optionally exposes isolated home metadata for agent auth services.
type AgentHomeInspector interface {
	AgentHomesDir() string
	HasIsolatedHome(ag *store.AgentRecord) bool
}

// AgentRuntimeController optionally provides per-agent pool inspection, eviction, and live probing.
type AgentRuntimeController interface {
	EvictAgent(agentID string, includeInFlight bool) int
	AgentPoolStats() map[string]acp.AgentRuntimeStats
	TestAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd string) *acp.AgentTestResult
}

type IsolatedProfileRuntime interface {
	IsolatedProfiles() []isolated.Profile
	UpdateIsolatedProfile(isolated.Profile) (int, error)
}

type RemoteTools interface {
	List(userID int64) []remote.NodeInfo
	Request(ctx context.Context, userID int64, nodeID, method string, payload any, out any) error
}

var safeIdentRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Service is the domain Application Command Service between HTTP transport and the Kernel.
// Every state mutation passes through validation, PolicyGate authorization, and durable Journal logging.
type Service struct {
	cfg             config.Config
	control         *store.ControlStore
	journal         *journal.Engine
	proj            *projection.Engine
	workspace       *workspace.Manager
	policy          *policy.Gate
	actor           *actor.Runtime
	pricing         *pricing.Syncer
	sysRuntime      SystemRuntime
	agentRuntime    AgentRuntimeController
	isolatedRuntime IsolatedProfileRuntime
	agentAuth       AgentAuthInspector
	quotaInvalidate func(string)
	sandbox         *sandbox.Engine
	scheduler       *scheduler.Service
	remoteTools     RemoteTools
	shares          *share.Index
	shareNotifier   share.Notifier
	shareGateMu     sync.RWMutex
	contactReqMu    sync.Mutex
	contactReqHits  map[int64][]time.Time

	summaryMu       sync.Mutex
	summaryInFlight map[string]bool
	summaryStop     chan struct{}
	summaryStopped  bool
	summaryWG       sync.WaitGroup

	autoArchiveDays atomic.Int32
	archiveMu       sync.Mutex
	archiveInterval time.Duration
	archiveStarted  bool
	archiveStop     chan struct{}
	archiveDone     chan struct{}
	systemUpdateMu  sync.Mutex
}

func NewService(
	cfg config.Config,
	ctrl *store.ControlStore,
	j *journal.Engine,
	p *projection.Engine,
	ws *workspace.Manager,
	gate *policy.Gate,
	rt *actor.Runtime,
	pr *pricing.Syncer,
) *Service {
	s := &Service{
		cfg:         cfg,
		control:     ctrl,
		journal:     j,
		proj:        p,
		workspace:   ws,
		policy:      gate,
		actor:       rt,
		pricing:     pr,
		summaryStop: make(chan struct{}),
	}
	if cfg.ThreadAutoArchiveDays > 0 {
		s.autoArchiveDays.Store(int32(cfg.ThreadAutoArchiveDays))
	}
	return s
}

func (s *Service) SetSystemController(rt SystemRuntime, sb *sandbox.Engine) {
	s.sysRuntime = rt
	if ac, ok := rt.(AgentRuntimeController); ok {
		s.agentRuntime = ac
	}
	if ir, ok := rt.(IsolatedProfileRuntime); ok {
		s.isolatedRuntime = ir
	}
	s.sandbox = sb
}

func (s *Service) SetAgentAuthInspector(inspector AgentAuthInspector) {
	s.agentAuth = inspector
}

func (s *Service) SetRemoteTools(tools RemoteTools) {
	s.remoteTools = tools
}

func (s *Service) SetQuotaInvalidator(fn func(string)) {
	s.quotaInvalidate = fn
}

// ResolveWorkspaceDir resolves workspaceID strictly: empty ID resolves to the tenant's
// default workspace root, while an explicit unknown/deleted workspaceID returns ErrNotFound.
func (s *Service) ResolveWorkspaceDir(tc *tenant.Context, workspaceID string) (string, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		safeRoot, _, err := s.policy.AuthorizeWorkspacePath(tc, "", "")
		return safeRoot, err
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return "", err
	}
	wsView, ok := st.GetWorkspace(wsID)
	if !ok {
		return "", fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, wsID)
	}
	safeRoot, _, err := s.policy.AuthorizeWorkspacePath(tc, wsView.Path, "")
	return safeRoot, err
}

// Dispatch executes a typed command envelope and returns a JSON-serializable response map.
func (s *Service) Dispatch(ctx context.Context, tc *tenant.Context, cmdType string, raw json.RawMessage) (map[string]any, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}

	var ownerWrap struct {
		OwnerUserID int64 `json:"ownerUserId"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &ownerWrap)
	}
	ownerUserID := tc.UserID
	if ownerWrap.OwnerUserID > 0 && ownerWrap.OwnerUserID != tc.UserID {
		ownerUserID = ownerWrap.OwnerUserID
	}
	crossTenant := ownerUserID != tc.UserID

	// Handle contact & share commands directly before generic cross-tenant routing.
	switch cmdType {
	case "contact.request":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.contactRequest(tc, raw)
	case "contact.accept":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.contactAccept(tc, raw)
	case "contact.reject":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.contactReject(tc, raw)
	case "contact.remove":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.contactRemove(tc, raw)
	case "share.thread.upsert":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareThreadUpsert(tc, raw)
	case "share.thread.revoke":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareThreadRevoke(tc, raw)
	case "share.workspace.upsert":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareWorkspaceUpsert(tc, raw)
	case "share.workspace.revoke":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareWorkspaceRevoke(tc, raw)
	case "share.thread.fork":
		return s.shareThreadFork(ctx, tc, raw)
	case "share.summary.update":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareSummaryUpdate(tc, raw)
	case "share.summary.regenerate":
		if crossTenant {
			return nil, tenant.ErrForbidden
		}
		return s.shareSummaryRegenerate(tc, raw)
	case "thread.fork":
		if crossTenant {
			return s.shareThreadFork(ctx, tc, raw)
		}
	}

	if crossTenant {
		switch cmdType {
		case "thread.send", "thread.cancel", "thread.permission.decide",
			"thread.queue.revise", "thread.queue.prioritize", "thread.queue.remove", "thread.queue.clear", "thread.queue.undo",
			"thread.update", "thread.title.generate",
			"thread.create",
			"workspace.file.write", "workspace.file.trash", "workspace.file.restore", "workspace.file.delete",
			"workspace.dir.create", "workspace.git.commit", "workspace.snapshot.capture", "workspace.snapshot.restore",
			"docx.apply_edits", "docx.resolve_revisions",
			"artifact.upsert", "anchor.create", "anchor.update", "anchor.reply", "anchor.delete":
		default:
			return nil, tenant.ErrForbidden
		}
	}

	if strings.HasPrefix(cmdType, "thread.") && cmdType != "thread.permission.decide" && cmdType != "thread.create" {
		var target struct {
			ThreadID  string   `json:"threadId"`
			ThreadIDs []string `json:"threadIds"`
		}
		if err := json.Unmarshal(raw, &target); err != nil {
			return nil, policy.ErrInvalidInput
		}
		state, err := s.proj.StateFor(ownerUserID)
		if err != nil {
			return nil, err
		}
		for _, id := range append(target.ThreadIDs, target.ThreadID) {
			if thread, ok := state.GetThread(strings.TrimSpace(id)); ok && thread.ScheduledJobID != "" {
				return nil, policy.ErrNotFound
			}
		}
	}
	switch cmdType {
	case "workspace.patch":
		return s.reviewPatch(ctx, tc, raw)
	case "workspace.register":
		return s.workspaceRegister(ctx, tc, raw)
	case "workspace.update":
		return s.workspaceUpdate(tc, raw)
	case "workspace.archive_batch":
		return s.workspaceArchiveBatch(tc, raw)
	case "workspace.delete":
		return s.workspaceDelete(tc, raw)
	case "workspace.file.write":
		return s.fileWrite(ownerUserID, tc, raw)
	case "workspace.dir.create":
		return s.dirCreate(ownerUserID, tc, raw)
	case "workspace.file.trash", "workspace.file.restore":
		var req struct{ WorkspaceID, Path, Token string }
		if err := decodePayload(raw, &req); err != nil {
			return nil, err
		}
		if (req.Token != "") != (cmdType == "workspace.file.restore") {
			return nil, policy.ErrInvalidInput
		}
		dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, req.WorkspaceID, true)
		if err != nil {
			return nil, err
		}
		trashRoot := scopedTC.RuntimeRoot
		if ownerUserID != tc.UserID {
			ownerTC, _, err := s.tenantContextForUserID(ownerUserID)
			if err != nil {
				return nil, tenant.ErrForbidden
			}
			trashRoot = ownerTC.RuntimeRoot
		}
		token, err := s.workspace.TrashForOwner(trashRoot, scopedTC, dir, req.Path, req.Token)
		if err != nil {
			return nil, err
		}
		op := "delete"
		if req.Token != "" {
			op = "restore"
		}
		_, err = s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, req.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: op, Path: req.Path})
		return map[string]any{"token": token, "journalFailed": err != nil}, nil
	case "workspace.file.delete":
		return s.fileDelete(ownerUserID, tc, raw)
	case "workspace.git.commit":
		return s.gitCommit(ctx, ownerUserID, tc, raw)
	case "workspace.snapshot.capture":
		return s.snapshotCapture(ctx, ownerUserID, tc, raw)
	case "workspace.snapshot.restore":
		return s.snapshotRestore(ctx, ownerUserID, tc, raw)
	case "docx.apply_edits":
		return s.docxApplyEdits(ownerUserID, tc, raw)
	case "docx.resolve_revisions":
		return s.docxResolveRevisions(ownerUserID, tc, raw)

	case "thread.create":
		return s.threadCreate(ownerUserID, tc, raw)
	case "thread.update":
		return s.threadUpdate(ownerUserID, tc, raw)
	case "thread.directory.confirm":
		var req struct{ ThreadID, AccessID, ItemID, Content string }
		if err := decodePayload(raw, &req); err != nil {
			return nil, err
		}
		seq, err := s.actor.ConfirmQueuedDirectory(tc, req.ThreadID, req.AccessID, req.ItemID, req.Content)
		return map[string]any{"seq": seq}, err
	case "thread.directory.revoke", "thread.directory.preview", "thread.directory.merge":
		var req struct{ ThreadID, AccessID, Version string }
		if err := decodePayload(raw, &req); err != nil {
			return nil, err
		}
		if cmdType == "thread.directory.revoke" {
			seq, err := s.actor.RevokeDirectory(tc, req.ThreadID, req.AccessID)
			return map[string]any{"seq": seq}, err
		}
		if (cmdType == "thread.directory.merge") != (req.Version != "") {
			return nil, policy.ErrInvalidInput
		}
		preview, err := s.actor.MergeDirectory(ctx, tc, req.ThreadID, req.AccessID, req.Version)
		if err != nil {
			return nil, err
		}
		if req.Version != "" {
			return map[string]any{"ok": true}, nil
		}
		return map[string]any{"preview": preview}, nil
	case "thread.delete":
		return s.threadDelete(tc, raw)
	case "thread.fork":
		return s.threadFork(ctx, tc, raw)
	case "thread.turn.delete_last":
		return s.threadTurnDeleteLast(tc, raw)
	case "thread.title.generate":
		return s.threadTitleGenerate(ctx, ownerUserID, tc, raw)
	case "thread.send":
		return s.threadSend(tc, raw)
	case "thread.cancel":
		return s.threadCancel(ownerUserID, tc, raw)
	case "thread.review":
		return s.threadReview(tc, raw)
	case "thread.queue.revise":
		return s.threadQueueRevise(ownerUserID, tc, raw)
	case "thread.queue.prioritize":
		return s.threadQueuePrioritize(ownerUserID, tc, raw)
	case "thread.queue.remove":
		return s.threadQueueRemove(ownerUserID, tc, raw)
	case "thread.queue.undo":
		return s.threadQueueUndo(ownerUserID, tc, raw)
	case "thread.queue.clear":
		return s.threadQueueClear(ownerUserID, tc, raw)
	case "thread.permission.decide":
		return s.permissionDecide(ownerUserID, tc, raw)

	case "artifact.upsert":
		return s.artifactUpsert(ownerUserID, tc, raw)
	case "anchor.create":
		return s.anchorCreate(ownerUserID, tc, raw)
	case "anchor.update":
		return s.anchorUpdate(ownerUserID, tc, raw)
	case "anchor.reply":
		return s.anchorReply(ctx, ownerUserID, tc, raw)
	case "anchor.delete":
		return s.anchorDelete(ownerUserID, tc, raw)
	case "scratch.create":
		return s.scratchCreate(tc, raw)
	case "scratch.update":
		return s.scratchUpdate(tc, raw)
	case "scratch.delete":
		return s.scratchDelete(tc, raw)
	case "skills.save":
		return s.skillSave(tc, raw)
	case "skills.delete":
		return s.skillDelete(tc, raw)
	case "user.agent_defaults.set":
		return s.userAgentDefaultsSet(tc, raw)

	case "agenda.save", "agenda.occurrence", "agenda.complete", "agenda.reopen", "agenda.delete", "agenda.run", "agenda.retry", "agenda.verify":
		if s.scheduler == nil {
			return nil, fmt.Errorf("scheduler unavailable")
		}
		var cmd agenda.Command
		if err := decodePayload(raw, &cmd); err != nil {
			return nil, err
		}
		if cmdType == "agenda.retry" && cmd.RunID == "" {
			return nil, policy.ErrInvalidInput
		}
		receipt, err := s.scheduler.AgendaCommand(tc, cmdType, cmd)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"ok": true, "receipt": receipt}
		// Give queued edits the canonical fields (including generated action IDs)
		// even when the live event has not reached the client yet.
		if cmdType == "agenda.save" {
			if st, err := s.proj.StateFor(tc.UserID); err == nil {
				if item := st.AgendaItem(receipt.ItemID); item != nil && item.Version == receipt.Version {
					result["item"] = item
				}
			}
		}
		return result, nil
	case "schedule.upsert":
		return s.scheduleUpsert(tc, raw)
	case "schedule.toggle":
		return s.scheduleToggle(tc, raw)
	case "schedule.delete":
		return s.scheduleDelete(tc, raw)
	case "schedule.run_now":
		return s.scheduleRunNow(tc, raw)
	case "schedule.run.cancel":
		return s.scheduleRunCancel(tc, raw)

	case "admin.user.create":
		return s.adminUserCreate(tc, raw)
	case "admin.user.delete":
		return s.adminUserDelete(tc, raw)
	case "admin.user.update":
		return s.adminUserUpdate(tc, raw)
	case "admin.agent.create", "admin.agent.upsert":
		return s.adminAgentUpsert(tc, raw, cmdType == "admin.agent.create")
	case "admin.isolated.profile.update":
		return s.adminIsolatedProfileUpdate(tc, raw)
	case "admin.agent.delete":
		return s.adminAgentDelete(tc, raw)
	case "admin.agent.reorder":
		return s.adminAgentReorder(tc, raw)
	case "admin.agent.clone":
		return s.adminAgentClone(tc, raw)
	case "admin.agent.restart":
		return s.adminAgentRestart(tc, raw)
	case "admin.agent.test":
		return s.adminAgentTest(ctx, tc, raw)
	case "admin.agent.discover":
		return s.adminAgentDiscover(tc)
	case "admin.mcp.upsert":
		return s.adminMCPUpsert(tc, raw)
	case "admin.mcp.delete":
		return s.adminMCPDelete(tc, raw)
	case "admin.relay.upsert":
		return s.adminRelayUpsert(tc, raw)
	case "admin.relay.delete":
		return s.adminRelayDelete(tc, raw)
	case "admin.pricing.upsert":
		return s.adminPricingUpsert(tc, raw)
	case "admin.pricing.delete":
		return s.adminPricingDelete(tc, raw)
	case "admin.pricing.sync":
		return s.adminPricingSync(ctx, tc)
	case "admin.system.update":
		return s.adminSystemUpdate(ctx, tc, raw)
	case "admin.system.reclaim":
		return s.adminSystemReclaim(ctx, tc)

	default:
		return nil, fmt.Errorf("%w: unknown command %q", policy.ErrInvalidInput, cmdType)
	}
}

func decodePayload(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	return nil
}

func validateIdent(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !safeIdentRe.MatchString(name) || strings.Contains(name, "..") {
		return "", fmt.Errorf("%w: invalid identifier %q", policy.ErrInvalidInput, name)
	}
	return name, nil
}
