package projection

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
)

const (
	maxRetainedSnapshots  = 100
	maxSlimToolTitleRunes = 240
	maxSlimThinkingBytes  = 4096
	maxSlimSnapshotFiles  = 20
)

type WorkspaceView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Archived  bool      `json:"archived,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type DirectoryGrant struct {
	History      bool   `json:"history,omitempty"`
	ID           string `json:"id"`
	Agent        string `json:"agent"`
	Share        string `json:"share"`
	Tree         string `json:"tree,omitempty"`
	RootKey      string `json:"rootKey"`
	DirectoryKey string `json:"directoryKey"`
	Binding      string `json:"binding"`
}

type ThreadView struct {
	WriteNotice         string            `json:"writeNotice,omitempty"`
	GuestPhase          string            `json:"guestPhase,omitempty"`
	SavedTrees          []DirectoryGrant  `json:"savedTrees,omitempty"`
	PendingWrite        string            `json:"pendingWrite,omitempty"`
	ScheduledJobID      string            `json:"scheduledJobId,omitempty"`
	Directory           *DirectoryGrant   `json:"directory,omitempty"`
	ID                  string            `json:"id"`
	WorkspaceID         string            `json:"workspaceId"`
	Title               string            `json:"title"`
	Kind                string            `json:"kind"` // direct | group
	AgentID             string            `json:"agentId"`
	ACPSessionID        string            `json:"acpSessionId,omitempty"`
	ACPSessions         map[string]string `json:"acpSessions,omitempty"` // agentID -> acpSessionID
	Mode                string            `json:"mode,omitempty"`
	Model               string            `json:"model"`
	FastMode            string            `json:"fastMode,omitempty"`
	ThinkingEffort      string            `json:"thinkingEffort"`
	PermissionProfile   string            `json:"permissionProfile,omitempty"`
	AutoApprove         bool              `json:"autoApprove"`
	Pinned              bool              `json:"pinned"`
	Archived            bool              `json:"archived"`
	GroupMode           string            `json:"groupMode,omitempty"` // host | free
	GroupHostID         string            `json:"groupHostId,omitempty"`
	GroupMembers        []string          `json:"groupMembers,omitempty"`
	ParentThreadID      string            `json:"parentThreadId,omitempty"`
	ForkedFromTurnID    string            `json:"forkedFromTurnId,omitempty"`
	Running             bool              `json:"running"`
	LastCompletedSeq    uint64            `json:"lastCompletedSeq,omitempty"`
	LastCompletedAt     *time.Time        `json:"lastCompletedAt,omitempty"`
	LastCompletedStatus string            `json:"lastCompletedStatus,omitempty"`
	ReviewedSeq         uint64            `json:"reviewedSeq,omitempty"`
	Queue               []QueueItem       `json:"queue"`
	UpdatedAt           time.Time         `json:"updatedAt"`
	CreatedAt           time.Time         `json:"createdAt"`
}

func (t *ThreadView) clone() *ThreadView {
	cp := *t
	cp.SavedTrees = slices.Clone(t.SavedTrees)
	if t.Directory != nil {
		access := *t.Directory
		cp.Directory = &access
	}
	if t.LastCompletedAt != nil {
		ts := *t.LastCompletedAt
		cp.LastCompletedAt = &ts
	}
	if t.ACPSessions != nil {
		cp.ACPSessions = make(map[string]string, len(t.ACPSessions))
		for k, v := range t.ACPSessions {
			cp.ACPSessions[k] = v
		}
	}
	if t.GroupMembers != nil {
		cp.GroupMembers = append([]string(nil), t.GroupMembers...)
	}
	if t.Queue != nil {
		cp.Queue = append([]QueueItem(nil), t.Queue...)
		for i := range cp.Queue {
			cp.Queue[i].IsolatedTargets = slices.Clone(cp.Queue[i].IsolatedTargets)
		}
	} else {
		cp.Queue = []QueueItem{}
	}
	return &cp
}

func (t *ThreadView) SessionIDFor(agentID string) string {
	if t == nil {
		return ""
	}
	if t.ACPSessions != nil {
		if sid := t.ACPSessions[agentID]; sid != "" {
			return sid
		}
	}
	if t.Kind != "group" && (agentID == "" || agentID == t.AgentID) {
		return t.ACPSessionID
	}
	return ""
}

// IsolatedTargets distinguishes a known native route ([]) from an unresolved
// legacy mention (nil). Preserve empty arrays through events and checkpoints.
type QueueItem struct {
	PracticeAgent     string   `json:"practiceAgent,omitempty"`
	PracticeWorkspace string   `json:"practiceWorkspace,omitempty"`
	AccessID          string   `json:"accessId,omitempty"`
	ID                string   `json:"id"`
	Content           string   `json:"content"`
	IsolatedTargets   []string `json:"isolatedTargets,omitzero"`
}

type UserMessage struct {
	PracticeAgent     string `json:"practiceAgent,omitempty"`
	PracticeWorkspace string `json:"practiceWorkspace,omitempty"`
	AccessID          string `json:"accessId,omitempty"`
	// Preserve unresolved legacy edits even after their original mention was removed.
	Unresolved      bool     `json:"unresolved,omitempty"`
	Content         string   `json:"content"`
	AwaitingStart   bool     `json:"awaitingStart,omitempty"`
	IsolatedTargets []string `json:"isolatedTargets,omitzero"`
}

func (q QueueItem) MatchesTargets(ids []string) bool {
	return q.IsolatedTargets != nil && slices.Equal(q.IsolatedTargets, ids)
}

func (q QueueItem) UserMessage() UserMessage {
	return UserMessage{PracticeAgent: q.PracticeAgent, PracticeWorkspace: q.PracticeWorkspace, AccessID: q.AccessID, Content: q.Content, AwaitingStart: true, IsolatedTargets: q.IsolatedTargets, Unresolved: q.IsolatedTargets == nil}
}

type ToolView struct {
	ToolCallID       string             `json:"toolCallId"`
	ParentToolCallID string             `json:"parentToolCallId,omitempty"`
	Title            string             `json:"title"`
	Kind             string             `json:"kind"`
	Status           string             `json:"status"`
	ActionContext    *ToolActionContext `json:"actionContext,omitempty"`
	HasDetails       bool               `json:"hasDetails,omitempty"`
}

// ToolEvent is the journal payload. Raw I/O stays on the event side of the
// boundary; reducers convert it to ToolView before retaining any state.
type ToolEvent struct {
	ToolCallID       string             `json:"toolCallId"`
	ParentToolCallID string             `json:"parentToolCallId,omitempty"`
	Title            string             `json:"title"`
	Kind             string             `json:"kind"`
	Status           string             `json:"status"`
	ActionContext    *ToolActionContext `json:"actionContext,omitempty"`
	RawInput         any                `json:"rawInput,omitempty"`
	RawOutput        any                `json:"rawOutput,omitempty"`
	HasDetails       bool               `json:"hasDetails,omitempty"`
}

// ToolDetail is reconstructed only for an explicit detail request.
type ToolDetail struct {
	ToolView
	RawInput  any `json:"rawInput,omitempty"`
	RawOutput any `json:"rawOutput,omitempty"`
}

// ToolActionContext is the bounded, durable summary needed to rebuild workspace
// context. Full tool I/O stays in the event journal and is loaded only on request.
type ToolActionContext struct {
	Workdir string           `json:"workdir,omitempty"`
	Command string           `json:"command,omitempty"`
	Paths   []ToolActionPath `json:"paths,omitempty"`
}

type ToolActionPath struct {
	Path     string `json:"path"`
	Write    bool   `json:"write,omitempty"`
	Explicit bool   `json:"explicit,omitempty"`
}

// SlimToolView caps titles in the metadata projection. Tool I/O is never part of ToolView.
func SlimToolView(tv ToolView) ToolView {
	var truncated bool
	tv.Title, truncated = compactToolTitle(tv.Title)
	if truncated {
		tv.HasDetails = true
	}
	return tv
}

type PlanStep struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

type PermissionView struct {
	Project    *policy.ProjectSelection `json:"project,omitempty"`
	RequestID  string                   `json:"requestId"`
	ToolCallID string                   `json:"toolCallId,omitempty"`
	Title      string                   `json:"title"`
	Kind       string                   `json:"kind,omitempty"`
	RawInput   any                      `json:"rawInput,omitempty"`
	Options    []map[string]any         `json:"options"`
	Status     string                   `json:"status"` // pending | approved | denied | cancelled
	Decision   string                   `json:"decision,omitempty"`
}

type SnapshotView struct {
	DirectoryKey     string    `json:"directoryKey,omitempty"`
	TreeID           string    `json:"treeId,omitempty"`
	Share            string    `json:"share,omitempty"`
	Agent            string    `json:"agent,omitempty"`
	ID               string    `json:"id"`
	WorkspaceID      string    `json:"workspaceId"`
	ThreadID         string    `json:"threadId,omitempty"`
	TurnID           string    `json:"turnId,omitempty"`
	BeforeOID        string    `json:"beforeOid"`
	AfterOID         string    `json:"afterOid"`
	Branch           string    `json:"branch,omitempty"`
	ChangedFiles     []string  `json:"changedFiles"`
	ChangedFileCount int       `json:"changedFileCount,omitempty"`
	Label            string    `json:"label"`
	CreatedAt        time.Time `json:"createdAt"`
}

func (s *SnapshotView) clone() *SnapshotView {
	if s == nil {
		return nil
	}
	cp := *s
	if s.ChangedFiles != nil {
		cp.ChangedFiles = append([]string(nil), s.ChangedFiles...)
	}
	return &cp
}

func (s *SnapshotView) cloneSlim() *SnapshotView {
	if s == nil {
		return nil
	}
	cp := *s
	total := len(s.ChangedFiles)
	if s.ChangedFileCount > total {
		total = s.ChangedFileCount
	}
	cp.ChangedFileCount = total
	if len(s.ChangedFiles) > maxSlimSnapshotFiles {
		cp.ChangedFiles = append([]string(nil), s.ChangedFiles[:maxSlimSnapshotFiles]...)
	} else if s.ChangedFiles != nil {
		cp.ChangedFiles = append([]string(nil), s.ChangedFiles...)
	}
	return &cp
}

type TurnBlock struct {
	// Journal coordinates for the checkpoint. Only the reducer chooses block boundaries.
	FirstSeq    uint64   `json:"firstSeq,omitempty"`
	TextBytes   int      `json:"textBytes,omitempty"`
	Gap         int      `json:"gap,omitempty"`
	Kind        string   `json:"kind"` // thought | text | tool_group | permission
	Text        string   `json:"text,omitempty"`
	Omitted     bool     `json:"omitted,omitempty"`
	ToolCallIDs []string `json:"toolCallIds,omitempty"`
	RequestID   string   `json:"requestId,omitempty"`
}

func cloneTurnBlocks(blocks []TurnBlock, omitThoughts bool) []TurnBlock {
	if blocks == nil {
		return nil
	}
	out := make([]TurnBlock, len(blocks))
	for i, b := range blocks {
		cp := b
		if b.ToolCallIDs != nil {
			cp.ToolCallIDs = append([]string(nil), b.ToolCallIDs...)
		}
		if omitThoughts && cp.Kind == "thought" {
			cp.Text = ""
			cp.Omitted = true
		}
		out[i] = cp
	}
	return out
}

type PatchView = projectbroker.View

// TurnSource points directly to the original immutable journal deltas, even
// for a fork of a fork. The copied block lengths delimit the frozen prefix.
type TurnSource struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type TurnView struct {
	PracticeAgent     string           `json:"practiceAgent,omitempty"`
	PracticeWorkspace string           `json:"practiceWorkspace,omitempty"`
	AccessID          string           `json:"accessId,omitempty"`
	IsolatedUserTurn  string           `json:"isolatedUserTurn,omitempty"`
	TextSource        TurnSource       `json:"textSource,omitzero"`
	CreatedSeq        uint64           `json:"createdSeq,omitempty"`
	Revision          uint64           `json:"revision,omitempty"`
	IsolatedTargets   []string         `json:"isolatedTargets,omitzero"`
	Patch             *PatchView       `json:"patch,omitempty"`
	RecoveryForTurnID string           `json:"recoveryForTurnId,omitempty"`
	ID                string           `json:"id"`
	WorkspaceID       string           `json:"workspaceId,omitempty"`
	ThreadID          string           `json:"threadId"`
	Role              string           `json:"role"` // user | assistant
	ActorID           string           `json:"actorId"`
	ActorName         string           `json:"actorName,omitempty"`
	Content           string           `json:"content"`
	Thinking          string           `json:"thinking,omitempty"`
	HasThinking       bool             `json:"hasThinking,omitempty"`
	ThinkingOmitted   bool             `json:"thinkingOmitted,omitempty"`
	Blocks            []TurnBlock      `json:"blocks,omitempty"`
	Tools             []ToolView       `json:"tools,omitempty"`
	Background        bool             `json:"background,omitempty"`
	Plan              []PlanStep       `json:"plan,omitempty"`
	Permissions       []PermissionView `json:"permissions,omitempty"`
	AskCards          any              `json:"askCards,omitempty"`
	Snapshot          *SnapshotView    `json:"snapshot,omitempty"`
	Status            string           `json:"status"` // streaming | done | paused | blocked | limited | cancelled | interrupted | error
	Model             string           `json:"model,omitempty"`
	InputTokens       int64            `json:"inputTokens,omitempty"`
	CachedReadTokens  int64            `json:"cachedReadTokens,omitempty"`
	TokensReported    bool             `json:"tokensReported,omitempty"`
	CostSource        string           `json:"costSource,omitempty"`
	OutputTokens      int64            `json:"outputTokens,omitempty"`
	ContextSize       int64            `json:"contextSize,omitempty"`
	ContextUsed       int64            `json:"contextUsed,omitempty"`
	CostUSD           float64          `json:"costUsd,omitempty"`
	DurationMs        int64            `json:"durationMs,omitempty"`
	CreatedAt         time.Time        `json:"createdAt"`
	writer            *strings.Builder
}

// The projection owns the writer. Its String results are immutable prefixes,
// so a reader or checkpoint can safely retain the current text after unlock.
func (t *TurnView) clone() *TurnView {
	cp := *t
	cp.writer = nil
	cp.IsolatedTargets = slices.Clone(t.IsolatedTargets)
	cp.Blocks = cloneTurnBlocks(t.Blocks, false)
	if t.Tools != nil {
		cp.Tools = append([]ToolView(nil), t.Tools...)
		for i := range cp.Tools {
			cp.Tools[i].ActionContext = cloneToolActionContext(cp.Tools[i].ActionContext)
		}
	}
	if t.Plan != nil {
		cp.Plan = append([]PlanStep(nil), t.Plan...)
	}
	if t.Permissions != nil {
		cp.Permissions = append([]PermissionView(nil), t.Permissions...)
	}
	cp.Snapshot = t.Snapshot.clone()
	return &cp
}

func (t *TurnView) cloneSlim() *TurnView {
	cp := *t
	cp.IsolatedTargets = slices.Clone(t.IsolatedTargets)
	cp.writer = nil
	cp.ThinkingOmitted = t.Status != "streaming" && t.textSize("thought") > maxSlimThinkingBytes
	cp.Blocks = cloneTurnBlocks(t.Blocks, cp.ThinkingOmitted)
	if t.Tools != nil {
		cp.Tools = make([]ToolView, len(t.Tools))
		for i, tv := range t.Tools {
			cp.Tools[i] = SlimToolView(tv)
			cp.Tools[i].ActionContext = cloneToolActionContext(tv.ActionContext)
		}
	}
	if t.Plan != nil {
		cp.Plan = append([]PlanStep(nil), t.Plan...)
	}
	if t.Permissions != nil {
		cp.Permissions = append([]PermissionView(nil), t.Permissions...)
	}
	cp.Snapshot = t.Snapshot.cloneSlim()
	return &cp
}

type ArtifactView struct {
	ID              string    `json:"id"`
	WorkspaceID     string    `json:"workspaceId"`
	Kind            string    `json:"kind"` // file | docx | thread | learn
	Title           string    `json:"title"`
	SourcePath      string    `json:"sourcePath,omitempty"`
	BaselineContent string    `json:"baselineContent,omitempty"`
	CurrentContent  string    `json:"currentContent,omitempty"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type SideMessage struct {
	Role      string    `json:"role"`
	ActorID   string    `json:"actorId,omitempty"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"createdAt"`
}

type AnchorView struct {
	ID         string          `json:"id"`
	ArtifactID string          `json:"artifactId"`
	Kind       string          `json:"kind"`   // annotation | quickask | remark
	Status     string          `json:"status"` // open | resolved | accepted | rejected
	Intent     string          `json:"intent,omitempty"`
	Quote      string          `json:"quote"`
	Line       int             `json:"line,omitempty"`
	Note       string          `json:"note,omitempty"`
	Selector   json.RawMessage `json:"selector,omitempty"`
	SnapshotID string          `json:"snapshotId,omitempty"`
	Messages   []SideMessage   `json:"messages"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

func (a *AnchorView) clone() *AnchorView {
	cp := *a
	if a.Selector != nil {
		cp.Selector = append(json.RawMessage(nil), a.Selector...)
	}
	if a.Messages != nil {
		cp.Messages = append([]SideMessage(nil), a.Messages...)
	} else {
		cp.Messages = []SideMessage{}
	}
	return &cp
}

type ScratchView struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspaceId,omitempty"`
	Title       string    `json:"title,omitempty"`
	Content     string    `json:"content"`
	Status      string    `json:"status"`               // open | promoted | archived
	SourceKind  string    `json:"sourceKind,omitempty"` // thread | file | whiteboard | manual
	SourceRef   string    `json:"sourceRef,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (sc *ScratchView) clone() *ScratchView {
	cp := *sc
	if sc.Tags != nil {
		cp.Tags = append([]string(nil), sc.Tags...)
	}
	return &cp
}

type LearnStep struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	SVG     string `json:"svg,omitempty"`
}

type MentalModel struct {
	Name        string `json:"name"`
	Explanation string `json:"explanation"`
	Example     string `json:"example,omitempty"`
}

type RetellAttempt struct {
	Unrated   bool      `json:"unrated,omitempty"`
	Input     string    `json:"input"`
	Feedback  string    `json:"feedback"`
	Score     int       `json:"score"`
	CreatedAt time.Time `json:"createdAt"`
}

type LearnTopicView struct {
	ID            string          `json:"id"`
	WorkspaceID   string          `json:"workspaceId"`
	ArtifactID    string          `json:"artifactId,omitempty"`
	Title         string          `json:"title"`
	SourceText    string          `json:"sourceText"`
	WhiteboardSVG string          `json:"whiteboardSvg"`
	Steps         []LearnStep     `json:"steps"`
	MentalModels  []MentalModel   `json:"mentalModels"`
	RetellHistory []RetellAttempt `json:"retellHistory"`
	MasteryScore  int             `json:"masteryScore"`
	UpdatedAt     time.Time       `json:"updatedAt"`
}

func (l *LearnTopicView) clone() *LearnTopicView {
	cp := *l
	if l.Steps != nil {
		cp.Steps = append([]LearnStep(nil), l.Steps...)
	}
	if l.MentalModels != nil {
		cp.MentalModels = append([]MentalModel(nil), l.MentalModels...)
	}
	if l.RetellHistory != nil {
		cp.RetellHistory = append([]RetellAttempt(nil), l.RetellHistory...)
	} else {
		cp.RetellHistory = []RetellAttempt{}
	}
	return &cp
}

const (
	CostReported    = "reported"
	CostEstimated   = "estimated"
	CostUnavailable = "unavailable"
)

type UsageEntry struct {
	ThreadID         string    `json:"threadId"`
	ActorID          string    `json:"actorId"`
	Model            string    `json:"model"`
	InputTokens      int64     `json:"inputTokens"`
	CachedReadTokens int64     `json:"cachedReadTokens,omitempty"`
	TokensReported   bool      `json:"tokensReported,omitempty"`
	CostSource       string    `json:"costSource,omitempty"`
	OutputTokens     int64     `json:"outputTokens"`
	CostUSD          float64   `json:"costUsd"`
	DurationMs       int64     `json:"durationMs"`
	Timestamp        time.Time `json:"ts"`
}

type UsageSummary struct {
	Cost2hUSD         float64 `json:"cost2hUsd"`
	CostDayUSD        float64 `json:"costDailyUsd"`
	CostTotalUSD      float64 `json:"costTotalUsd"`
	TokensTotal       int64   `json:"tokensTotal"`
	UnknownTokenTurns int64   `json:"unknownTokenTurns"`
	UnpricedTurns     int64   `json:"unpricedTurns"`
	Unpriced2hTurns   int64   `json:"unpriced2hTurns"`
	Unpriced24hTurns  int64   `json:"unpriced24hTurns"`
	TurnsTotal        int64   `json:"turnsTotal"`
}

type BootstrapPayload struct {
	Agenda           agenda.State      `json:"agenda"`
	ScheduledThreads []string          `json:"scheduledThreads,omitempty"`
	Seq              uint64            `json:"seq"`
	Workspaces       []*WorkspaceView  `json:"workspaces"`
	Threads          []*ThreadView     `json:"threads"`
	Artifacts        []*ArtifactView   `json:"artifacts"`
	Anchors          []*AnchorView     `json:"anchors"`
	Scratches        []*ScratchView    `json:"scratches"`
	LearnTopics      []*LearnTopicView `json:"learnTopics"`
	Snapshots        []*SnapshotView   `json:"snapshots"`
	Usage            UsageSummary      `json:"usage"`
	RecentUsage      []UsageEntry      `json:"recentUsage"`
}

type checkpointDoc struct {
	Agenda             agenda.State               `json:"agenda"`
	LastRemoval        uint64                     `json:"lastRemoval,omitempty"`
	LastSeq            uint64                     `json:"lastSeq"`
	Workspaces         map[string]*WorkspaceView  `json:"workspaces"`
	Threads            map[string]*ThreadView     `json:"threads"`
	Turns              map[string][]*TurnView     `json:"turns"`
	AwaitingStart      map[string]string          `json:"awaitingStart,omitempty"`
	Artifacts          map[string]*ArtifactView   `json:"artifacts"`
	Anchors            map[string]*AnchorView     `json:"anchors"`
	Scratches          map[string]*ScratchView    `json:"scratches,omitempty"`
	LearnTopics        map[string]*LearnTopicView `json:"learnTopics"`
	Snapshots          []*SnapshotView            `json:"snapshots"`
	RecentUsage        []UsageEntry               `json:"recentUsage"`
	UsageTotalCost     float64                    `json:"usageTotalCost"`
	UsageTotalTokens   int64                      `json:"usageTotalTokens"`
	UsageUnknownTokens int64                      `json:"usageUnknownTokens"`
	UsageUnpriced      int64                      `json:"usageUnpriced"`
	UsageTotalTurns    int64                      `json:"usageTotalTurns"`
}

type orphanTurn struct {
	workspaceID string
	threadID    string
	turnID      string
	actorID     string
}

type unstartedUserTurn struct {
	workspaceID string
	threadID    string
	userTurnID  string
	actorID     string
}

type TenantState struct {
	agenda             agenda.State
	lastRemoval        uint64
	mu                 sync.RWMutex
	LastSeq            uint64
	lastCheckpointSeq  uint64
	lastCheckpointAt   time.Time
	lastAccessUnixNano atomic.Int64
	Workspaces         map[string]*WorkspaceView
	Threads            map[string]*ThreadView
	Turns              map[string][]*TurnView
	turnByID           map[string]*TurnView
	awaitingStart      map[string]string // threadID -> accepted user turnID awaiting assistant start
	history            textHistory
	Artifacts          map[string]*ArtifactView
	Anchors            map[string]*AnchorView
	Scratches          map[string]*ScratchView
	LearnTopics        map[string]*LearnTopicView
	Snapshots          []*SnapshotView
	RecentUsage        []UsageEntry // bounded to rolling 24h window
	UsageTotalCost     float64
	UsageTotalTokens   int64
	UsageUnknownTokens int64
	UsageUnpriced      int64
	UsageTotalTurns    int64
}

func newTenantState() *TenantState {
	st := &TenantState{
		Workspaces:    make(map[string]*WorkspaceView),
		Threads:       make(map[string]*ThreadView),
		Turns:         make(map[string][]*TurnView),
		turnByID:      make(map[string]*TurnView),
		awaitingStart: make(map[string]string),
		Artifacts:     make(map[string]*ArtifactView),
		Anchors:       make(map[string]*AnchorView),
		agenda:        agenda.NewState(),
		Scratches:     make(map[string]*ScratchView),
		LearnTopics:   make(map[string]*LearnTopicView),
	}
	st.touch()
	return st
}

func (s *TenantState) touch() {
	s.lastAccessUnixNano.Store(time.Now().UnixNano())
}

func hasNilEntry[T any](items map[string]*T) bool {
	for _, item := range items {
		if item == nil {
			return true
		}
	}
	return false
}

func decodeValidatedCheckpoint(raw []byte, headerSeq, journalMaxSeq uint64) (*TenantState, error) {
	var doc checkpointDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.LastSeq != headerSeq {
		return nil, fmt.Errorf("checkpoint seq mismatch: header=%d doc=%d", headerSeq, doc.LastSeq)
	}
	if headerSeq > journalMaxSeq {
		return nil, fmt.Errorf("checkpoint seq %d exceeds journal max seq %d", headerSeq, journalMaxSeq)
	}
	// A matching sequence alone cannot make a structurally corrupt snapshot
	// safe for bootstrap, orphan recovery or timeline lookups. Fall back to replay.
	if hasNilEntry(doc.Workspaces) || hasNilEntry(doc.Threads) || hasNilEntry(doc.Artifacts) ||
		hasNilEntry(doc.Anchors) || hasNilEntry(doc.Scratches) || hasNilEntry(doc.LearnTopics) {
		return nil, fmt.Errorf("checkpoint contains null entity")
	}
	for _, snap := range doc.Snapshots {
		if snap == nil {
			return nil, fmt.Errorf("checkpoint contains null snapshot")
		}
	}
	tmp := newTenantState()
	if doc.Agenda.Items == nil || doc.Agenda.Runs == nil || doc.Agenda.Seq > headerSeq || hasNilEntry(doc.Agenda.Items) {
		return nil, fmt.Errorf("missing or invalid agenda checkpoint")
	}
	for _, runs := range doc.Agenda.Runs {
		for _, run := range runs {
			if run == nil {
				return nil, fmt.Errorf("invalid agenda run")
			}
		}
	}
	tmp.agenda = doc.Agenda
	tmp.LastSeq = doc.LastSeq
	tmp.lastRemoval = doc.LastRemoval
	tmp.lastCheckpointSeq = doc.LastSeq
	if doc.Workspaces != nil {
		tmp.Workspaces = doc.Workspaces
	}
	if doc.Threads != nil {
		tmp.Threads = doc.Threads
	}
	if doc.Turns != nil {
		tmp.Turns = doc.Turns
	}
	if doc.AwaitingStart != nil {
		tmp.awaitingStart = doc.AwaitingStart
	}
	if doc.Artifacts != nil {
		tmp.Artifacts = doc.Artifacts
	}
	if doc.Anchors != nil {
		tmp.Anchors = doc.Anchors
	}
	if doc.Scratches != nil {
		tmp.Scratches = doc.Scratches
	}
	if doc.LearnTopics != nil {
		tmp.LearnTopics = doc.LearnTopics
	}
	tmp.Snapshots = doc.Snapshots
	tmp.RecentUsage = doc.RecentUsage
	tmp.UsageTotalCost = doc.UsageTotalCost
	tmp.UsageTotalTokens = doc.UsageTotalTokens
	tmp.UsageUnknownTokens = doc.UsageUnknownTokens
	tmp.UsageTotalTurns = doc.UsageTotalTurns
	tmp.UsageUnpriced = doc.UsageUnpriced
	for tid, list := range tmp.Turns {
		for _, t := range list {
			if t == nil || t.ThreadID != tid || t.ID == "" || tmp.turnByID[t.ID] != nil {
				return nil, fmt.Errorf("invalid checkpoint turn in thread %q", tid)
			}
			if t.CreatedSeq == 0 || t.CreatedSeq > t.Revision || t.Revision > headerSeq {
				return nil, fmt.Errorf("invalid turn sequence in thread %q", tid)
			}
			for _, b := range t.Blocks {
				if b.FirstSeq != 0 && (b.FirstSeq < t.CreatedSeq || b.FirstSeq > headerSeq || b.TextBytes <= 0 || b.Gap < 0 || b.Gap > 2) {
					return nil, fmt.Errorf("invalid block position in thread %q", tid)
				}
			}
			tmp.turnByID[t.ID] = t
		}
	}
	for tid, id := range tmp.awaitingStart {
		t := tmp.turnByID[id]
		if t == nil || t.ThreadID != tid || t.Role != "user" || tmp.Threads[tid] == nil {
			return nil, fmt.Errorf("invalid pending checkpoint turn in thread %q", tid)
		}
	}
	return tmp, nil
}

func (s *TenantState) installFromLocked(src *TenantState) {
	s.LastSeq = src.LastSeq
	s.lastRemoval = src.lastRemoval
	s.lastCheckpointSeq = src.lastCheckpointSeq
	s.Workspaces = src.Workspaces
	s.Threads = src.Threads
	s.Turns = src.Turns
	s.turnByID = src.turnByID
	s.awaitingStart = src.awaitingStart
	if s.awaitingStart == nil {
		s.awaitingStart = make(map[string]string)
	}
	s.Artifacts = src.Artifacts
	s.Anchors = src.Anchors
	s.agenda = src.agenda
	s.Scratches = src.Scratches
	s.LearnTopics = src.LearnTopics
	s.Snapshots = src.Snapshots
	s.RecentUsage = src.RecentUsage
	s.UsageTotalCost = src.UsageTotalCost
	s.UsageTotalTokens = src.UsageTotalTokens
	s.UsageUnknownTokens = src.UsageUnknownTokens
	s.UsageTotalTurns = src.UsageTotalTurns
	s.UsageUnpriced = src.UsageUnpriced
}

func (s *TenantState) marshalCheckpoint() (uint64, []byte, error) {
	// Take a fast structural snapshot under RLock (<1ms) and release the lock BEFORE running
	// json.Marshal so high-volume live appends (SendMessage / streaming deltas) never stall on
	// serializing tens of megabytes of historical turn state.
	s.mu.RLock()
	ws := make(map[string]*WorkspaceView, len(s.Workspaces))
	for k, w := range s.Workspaces {
		cp := *w
		ws[k] = &cp
	}
	threads := make(map[string]*ThreadView, len(s.Threads))
	for k, t := range s.Threads {
		threads[k] = t.clone()
	}
	turns := make(map[string][]*TurnView, len(s.Turns))
	for tid, list := range s.Turns {
		copied := make([]*TurnView, len(list))
		for i, t := range list {
			copied[i] = t.clone()
		}
		turns[tid] = copied
	}
	artifacts := make(map[string]*ArtifactView, len(s.Artifacts))
	for k, a := range s.Artifacts {
		cp := *a
		artifacts[k] = &cp
	}
	anchors := make(map[string]*AnchorView, len(s.Anchors))
	for k, a := range s.Anchors {
		anchors[k] = a.clone()
	}
	scratches := make(map[string]*ScratchView, len(s.Scratches))
	for k, sc := range s.Scratches {
		scratches[k] = sc.clone()
	}
	topics := make(map[string]*LearnTopicView, len(s.LearnTopics))
	for k, l := range s.LearnTopics {
		topics[k] = l.clone()
	}
	snapshots := make([]*SnapshotView, len(s.Snapshots))
	for i, sn := range s.Snapshots {
		snapshots[i] = sn.clone()
	}
	recentUsage := append([]UsageEntry(nil), s.RecentUsage...)
	var awaitingStart map[string]string
	if len(s.awaitingStart) > 0 {
		awaitingStart = make(map[string]string, len(s.awaitingStart))
		for k, v := range s.awaitingStart {
			awaitingStart[k] = v
		}
	}
	doc := checkpointDoc{
		Agenda:             s.agenda.Snapshot(true),
		LastRemoval:        s.lastRemoval,
		LastSeq:            s.LastSeq,
		Workspaces:         ws,
		Threads:            threads,
		Turns:              turns,
		AwaitingStart:      awaitingStart,
		Artifacts:          artifacts,
		Anchors:            anchors,
		Scratches:          scratches,
		LearnTopics:        topics,
		Snapshots:          snapshots,
		RecentUsage:        recentUsage,
		UsageTotalCost:     s.UsageTotalCost,
		UsageTotalTokens:   s.UsageTotalTokens,
		UsageUnknownTokens: s.UsageUnknownTokens,
		UsageTotalTurns:    s.UsageTotalTurns,
		UsageUnpriced:      s.UsageUnpriced,
	}
	s.mu.RUnlock()

	b, err := json.Marshal(doc)
	return doc.LastSeq, b, err
}

func (s *TenantState) hasRunningThreadsLocked() bool {
	// An accepted send is active before the first assistant turn starts.
	if len(s.awaitingStart) > 0 {
		return true
	}
	for _, th := range s.Threads {
		if th.Running {
			return true
		}
	}
	return false
}

func (s *TenantState) hasRunningThreads() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasRunningThreadsLocked()
}

func (s *TenantState) findOrphanedTurnsLocked() []orphanTurn {
	var orphans []orphanTurn
	for tid, turns := range s.Turns {
		wsID := ""
		if th := s.Threads[tid]; th != nil {
			wsID = th.WorkspaceID
		}
		for _, t := range turns {
			if t.Status == "streaming" {
				orphans = append(orphans, orphanTurn{
					workspaceID: wsID,
					threadID:    tid,
					turnID:      t.ID,
					actorID:     t.ActorID,
				})
			}
		}
	}
	return orphans
}

func (s *TenantState) findUnstartedUserTurnsLocked() []unstartedUserTurn {
	if len(s.awaitingStart) == 0 {
		return nil
	}
	var out []unstartedUserTurn
	for tid, userTurnID := range s.awaitingStart {
		if userTurnID == "" {
			continue
		}
		th := s.Threads[tid]
		if th == nil || th.Running {
			continue
		}
		userTurn := s.turnByID[userTurnID]
		if userTurn == nil || userTurn.ThreadID != tid {
			continue
		}
		hasStreaming := false
		for _, t := range s.Turns[tid] {
			if t != nil && t.Status == "streaming" {
				hasStreaming = true
				break
			}
		}
		if hasStreaming {
			continue
		}
		wsID := th.WorkspaceID
		if wsID == "" {
			wsID = userTurn.WorkspaceID
		}
		actorID := th.AgentID
		if actorID == "" && th.Kind == "group" {
			actorID = th.GroupHostID
			if actorID == "" && len(th.GroupMembers) > 0 {
				actorID = th.GroupMembers[0]
			}
		}
		if actorID == "" {
			actorID = "system"
		}
		out = append(out, unstartedUserTurn{
			workspaceID: wsID,
			threadID:    tid,
			userTurnID:  userTurnID,
			actorID:     actorID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].threadID < out[j].threadID })
	return out
}

func (s *TenantState) ScheduledContexts(actionID string) []*ThreadView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var contexts []*ThreadView
	for _, thread := range s.Threads {
		if thread.ScheduledJobID == actionID {
			contexts = append(contexts, thread.clone())
		}
	}
	sort.Slice(contexts, func(left, right int) bool { return contexts[left].UpdatedAt.After(contexts[right].UpdatedAt) })
	return contexts
}

func (s *TenantState) AgendaSnapshot() (agenda.State, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agenda.Snapshot(true), s.LastSeq
}

func (s *TenantState) Bootstrap() BootstrapPayload {
	s.mu.RLock()
	defer s.mu.RUnlock()
	wsList := make([]*WorkspaceView, 0, len(s.Workspaces))
	for _, w := range s.Workspaces {
		cp := *w
		wsList = append(wsList, &cp)
	}
	sort.Slice(wsList, func(i, j int) bool { return wsList[i].CreatedAt.Before(wsList[j].CreatedAt) })

	var background []string
	thList := make([]*ThreadView, 0, len(s.Threads))
	for _, t := range s.Threads {
		if t.ScheduledJobID != "" {
			background = append(background, t.ID)
			continue
		}
		thList = append(thList, t.clone())
	}
	sort.Slice(thList, func(i, j int) bool {
		if thList[i].Pinned != thList[j].Pinned {
			return thList[i].Pinned
		}
		return thList[i].UpdatedAt.After(thList[j].UpdatedAt)
	})

	artList := make([]*ArtifactView, 0, len(s.Artifacts))
	for _, a := range s.Artifacts {
		cp := *a
		artList = append(artList, &cp)
	}
	ancList := make([]*AnchorView, 0, len(s.Anchors))
	for _, a := range s.Anchors {
		ancList = append(ancList, a.clone())
	}
	scratchList := make([]*ScratchView, 0, len(s.Scratches))
	for _, sc := range s.Scratches {
		scratchList = append(scratchList, sc.clone())
	}
	sort.Slice(scratchList, func(i, j int) bool { return scratchList[i].UpdatedAt.After(scratchList[j].UpdatedAt) })
	learnList := make([]*LearnTopicView, 0, len(s.LearnTopics))
	for _, l := range s.LearnTopics {
		learnList = append(learnList, l.clone())
	}
	snaps := make([]*SnapshotView, 0, len(s.Snapshots))
	for _, sn := range s.Snapshots {
		snaps = append(snaps, sn.cloneSlim())
	}
	cutoff24h := time.Now().UTC().Add(-24 * time.Hour)
	recentUsage := make([]UsageEntry, 0, len(s.RecentUsage))
	for _, u := range s.RecentUsage {
		if !u.Timestamp.Before(cutoff24h) {
			recentUsage = append(recentUsage, u)
		}
	}
	return BootstrapPayload{
		Agenda: s.agenda.Snapshot(false), ScheduledThreads: background,
		Seq:         s.LastSeq,
		Workspaces:  wsList,
		Threads:     thList,
		Artifacts:   artList,
		Anchors:     ancList,
		Scratches:   scratchList,
		LearnTopics: learnList,
		Snapshots:   snaps,
		Usage:       s.usageSummaryLocked(),
		RecentUsage: recentUsage,
	}
}

func (s *TenantState) PracticeScope(id string) (WorkspaceView, uint64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws := s.Workspaces[id]
	if ws == nil || ws.Archived {
		return WorkspaceView{}, s.LastSeq, false
	}
	return *ws, s.LastSeq, true
}

func (s *TenantState) GetWorkspace(id string) (*WorkspaceView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, ok := s.Workspaces[id]
	if !ok {
		return nil, false
	}
	cp := *w
	return &cp, true
}

// WorkspacePaths returns a snapshot map of workspaceID -> absolute path.
func (s *TenantState) WorkspacePaths() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.Workspaces) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.Workspaces))
	for id, w := range s.Workspaces {
		if w != nil && w.Path != "" {
			out[id] = w.Path
		}
	}
	return out
}

// AcceptedProjectFiles grants eligibility for the next picker only. A fresh
// scan and explicit approval are required even for a previously created file.
func (s *TenantState) AcceptedProjectFiles(workspaceID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var paths []string
	for _, turn := range s.turnByID {
		if turn.WorkspaceID == workspaceID && turn.Patch != nil && turn.Patch.Status == "applied" {
			paths = append(paths, turn.Patch.Added...)
		}
	}
	return paths
}

// PatchForTurn binds the immutable review to its original actor and workspace.
func (s *TenantState) PatchForTurn(ws, thread, turnID string) (projectbroker.View, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t := s.turnByID[turnID]
	th := s.Threads[thread]
	if th == nil || th.WorkspaceID != ws || t == nil || t.ThreadID != thread || t.WorkspaceID != ws || t.Patch == nil {
		return projectbroker.View{}, "", false
	}
	return *t.Patch, t.ActorID, true
}

func (s *TenantState) GetThread(id string) (*ThreadView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.Threads[id]
	if !ok {
		return nil, false
	}
	return t.clone(), true
}

// QueuedThreadIDs returns IDs of all threads that currently hold persisted queued items,
// ordered deterministically by thread ID without cloning unrelated projection collections.
func (s *TenantState) QueuedThreadIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for id, t := range s.Threads {
		if t != nil && len(t.Queue) > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// StaleThreadRef identifies an active, non-running thread eligible for auto-archiving.
type StaleThreadRef struct {
	ID          string
	WorkspaceID string
}

// FindStaleThreads returns all non-archived, non-running threads whose last activity
// timestamp is at or before cutoff, ordered deterministically by ID.
func (s *TenantState) FindStaleThreads(cutoff time.Time) []StaleThreadRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []StaleThreadRef
	for _, t := range s.Threads {
		if t == nil || t.Archived || t.Running || len(t.Queue) > 0 || s.awaitingStart[t.ID] != "" {
			continue
		}
		lastActive := t.UpdatedAt
		if lastActive.IsZero() {
			lastActive = t.CreatedAt
		}
		if lastActive.IsZero() || lastActive.After(cutoff) {
			continue
		}
		out = append(out, StaleThreadRef{
			ID:          t.ID,
			WorkspaceID: t.WorkspaceID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *TenantState) GetAnchor(id string) (*AnchorView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.Anchors[id]
	if !ok {
		return nil, false
	}
	return a.clone(), true
}

func (s *TenantState) GetLearnTopic(id string) (*LearnTopicView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.LearnTopics[id]
	if !ok {
		return nil, false
	}
	return t.clone(), true
}

func (s *TenantState) UsageSummary() UsageSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.usageSummaryLocked()
}

func (s *TenantState) usageSummaryLocked() UsageSummary {
	now := time.Now().UTC()
	c2h := now.Add(-2 * time.Hour)
	c24h := now.Add(-24 * time.Hour)
	out := UsageSummary{
		CostTotalUSD:      s.UsageTotalCost,
		TokensTotal:       s.UsageTotalTokens,
		UnknownTokenTurns: s.UsageUnknownTokens,
		TurnsTotal:        s.UsageTotalTurns,
		UnpricedTurns:     s.UsageUnpriced,
	}
	for _, u := range s.RecentUsage {
		if u.CostSource == CostUnavailable {
			out.Unpriced24hTurns++
			if !u.Timestamp.Before(c2h) {
				out.Unpriced2hTurns++
			}
		}
		if !u.Timestamp.Before(c2h) {
			out.Cost2hUSD += u.CostUSD
		}
		if !u.Timestamp.Before(c24h) {
			out.CostDayUSD += u.CostUSD
		}
	}
	return out
}
