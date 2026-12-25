package actor

import (
	"context"
	"time"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

type Profile string

const (
	ProfileChat    Profile = "chat"
	ProfileReview  Profile = "review"
	ProfileLearn   Profile = "learn"
	ProfileTitle   Profile = "title"
	ProfileBtw     Profile = "btw"
	ProfileSummary Profile = "summary"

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

type ProbeMode uint8

const (
	ProbeCached ProbeMode = iota
	ProbeWait             // wait for an overdue catalogue refresh
	ProbeForce            // explicitly bypass both cached and process-local catalogues
)

type AgentMeta struct {
	Refreshing    bool           `json:"refreshing,omitempty"`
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
	OwnerUserID             int64
	SharedThread            bool
	SharedWorkspaceWritable bool
	WorkspaceID             string
	PeerGuide               string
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
	ProbeAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd, model, threadID string, mode ProbeMode) (*AgentMeta, error)
}

type SendResult struct {
	Queued      bool   `json:"queued"`
	HumanOnly   bool   `json:"humanOnly,omitempty"`
	Duplicate   bool   `json:"duplicate,omitempty"`
	TurnID      string `json:"turnId,omitempty"`
	QueueItemID string `json:"queueItemId,omitempty"`
}

type MessageRequest struct {
	OwnerUserID       int64  `json:"ownerUserId,omitempty"`
	PracticeAgent     string `json:"practiceAgent,omitempty"`
	PracticeWorkspace string `json:"practiceWorkspace,omitempty"`
	ThreadID          string `json:"threadId"`
	Content           string `json:"content"`
	Interrupt         bool   `json:"interrupt"`
	ClientID          string `json:"clientId"`
	RetryTurnID       string `json:"retryTurnId,omitempty"`
}

type MessageRun struct {
	ID     string
	Done   <-chan struct{}
	Cancel func()
}
