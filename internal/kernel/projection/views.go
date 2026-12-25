package projection

import (
	"encoding/json"
	"slices"
	"strings"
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

	CostReported    = "reported"
	CostEstimated   = "estimated"
	CostUnavailable = "unavailable"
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
	CreatedSeq          uint64            `json:"createdSeq,omitempty"`
	CreatedByUserID     int64             `json:"createdByUserId,omitempty"`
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
	SenderUserID      int64    `json:"senderUserId,omitempty"`
	SenderUsername    string   `json:"senderUsername,omitempty"`
	SenderName        string   `json:"senderName,omitempty"`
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
	SenderUserID    int64    `json:"senderUserId,omitempty"`
	SenderUsername  string   `json:"senderUsername,omitempty"`
	SenderName      string   `json:"senderName,omitempty"`
	HumanOnly       bool     `json:"humanOnly,omitempty"`
}

func (q QueueItem) MatchesTargets(ids []string) bool {
	return q.IsolatedTargets != nil && slices.Equal(q.IsolatedTargets, ids)
}

func (q QueueItem) UserMessage() UserMessage {
	return UserMessage{
		PracticeAgent:     q.PracticeAgent,
		PracticeWorkspace: q.PracticeWorkspace,
		AccessID:          q.AccessID,
		Content:           q.Content,
		AwaitingStart:     true,
		IsolatedTargets:   q.IsolatedTargets,
		Unresolved:        q.IsolatedTargets == nil,
		SenderUserID:      q.SenderUserID,
		SenderUsername:    q.SenderUsername,
		SenderName:        q.SenderName,
	}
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
	Project           *policy.ProjectSelection `json:"project,omitempty"`
	RequestID         string                   `json:"requestId"`
	ToolCallID        string                   `json:"toolCallId,omitempty"`
	Title             string                   `json:"title"`
	Kind              string                   `json:"kind,omitempty"`
	RawInput          any                      `json:"rawInput,omitempty"`
	Options           []map[string]any         `json:"options"`
	Status            string                   `json:"status"` // pending | approved | denied | cancelled
	Decision          string                   `json:"decision,omitempty"`
	TriggeredByUserID int64                    `json:"triggeredByUserId,omitempty"`
	TriggeredByName   string                   `json:"triggeredByName,omitempty"`
	ResolvedByUserID  int64                    `json:"resolvedByUserId,omitempty"`
	ResolvedByName    string                   `json:"resolvedByName,omitempty"`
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
	SenderUserID      int64            `json:"senderUserId,omitempty"`
	SenderUsername    string           `json:"senderUsername,omitempty"`
	SenderName        string           `json:"senderName,omitempty"`
	HumanOnly         bool             `json:"humanOnly,omitempty"`
	TriggeredByUserID int64            `json:"triggeredByUserId,omitempty"`
	TriggeredByName   string           `json:"triggeredByName,omitempty"`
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

func (a *ArtifactView) clone() *ArtifactView {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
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
