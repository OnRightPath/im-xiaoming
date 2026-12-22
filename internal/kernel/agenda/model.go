package agenda

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"
)

var ErrConflict = errors.New("日程已变更，请核对最新安排后重试")

type Slot struct {
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	Due   string `json:"due,omitempty"`
}

type Schedule struct {
	Slot     Slot   `json:"slot"`
	Timezone string `json:"timezone"`
	Repeat   string `json:"repeat,omitempty"`
	Every    int    `json:"every,omitempty"`
}

type Exception struct {
	Slot   Slot      `json:"slot"`
	Status string    `json:"status,omitempty"`
	At     time.Time `json:"at"`
}

type Source struct {
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	WorkspaceID string `json:"workspaceId,omitempty"`
}

type Item struct {
	ID          string            `json:"id"`
	Version     int               `json:"version"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Priority    int               `json:"priority,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Owner       string            `json:"owner"`
	ParentID    string            `json:"parentId,omitempty"`
	Source      *Source           `json:"source,omitempty"`
	Schedule    Schedule          `json:"schedule"`
	Series      int               `json:"series,omitempty"`
	Position    int               `json:"position"`
	Exceptions  map[int]Exception `json:"exceptions,omitempty"`
	Changes     map[int]Slot      `json:"changes,omitempty"`
	Actions     []Action          `json:"actions"`
	LegacyID    string            `json:"legacyId,omitempty"`
	Done        bool              `json:"done"`
	CompletedAt *time.Time        `json:"completedAt,omitempty"`
	Deleted     bool              `json:"deleted,omitempty"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

type Action struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Enabled           bool            `json:"enabled"`
	ExecutorKind      string          `json:"executorKind"`
	WorkspaceID       string          `json:"workspaceId,omitempty"`
	Payload           json.RawMessage `json:"payload,omitempty"`
	ScheduleKind      string          `json:"scheduleKind"`
	Timezone          string          `json:"timezone,omitempty"`
	CronExpr          string          `json:"cronExpr,omitempty"`
	IntervalSec       int             `json:"intervalSec,omitempty"`
	RunAt             *time.Time      `json:"runAt,omitempty"`
	Anchor            string          `json:"anchor,omitempty"`
	OffsetMinutes     int             `json:"offsetMinutes,omitempty"`
	MisfirePolicy     string          `json:"misfirePolicy"`
	GraceMinutes      int             `json:"graceMinutes,omitempty"`
	ConcurrencyPolicy string          `json:"concurrencyPolicy"`
	TimeoutSec        int             `json:"timeoutSec"`
	Watch             bool            `json:"watch,omitempty"`
	Revision          int             `json:"revision"`
	NextAt            *time.Time      `json:"nextAt,omitempty"`
	NextPosition      int             `json:"nextPosition"`
	LastSuccess       *time.Time      `json:"lastSuccess,omitempty"`
	Baseline          string          `json:"baseline,omitempty"`
	ContextID         string          `json:"contextId,omitempty"`
}

type Approval struct {
	TurnID     string          `json:"turnId"`
	Permission json.RawMessage `json:"permission"`
}

type Run struct {
	ID          string              `json:"id"`
	ItemID      string              `json:"itemId"`
	ActionID    string              `json:"actionId"`
	Name        string              `json:"name"`
	Version     int                 `json:"version"`
	Revision    int                 `json:"revision"`
	Trigger     string              `json:"trigger"`
	Key         string              `json:"key"`
	Attempt     int                 `json:"attempt"`
	Position    int                 `json:"position"`
	ScheduledAt *time.Time          `json:"scheduledAt,omitempty"`
	StartedAt   time.Time           `json:"startedAt"`
	ExpiresAt   time.Time           `json:"expiresAt"`
	FinishedAt  *time.Time          `json:"finishedAt,omitempty"`
	Status      string              `json:"status"`
	Summary     string              `json:"summary,omitempty"`
	Error       string              `json:"error,omitempty"`
	Result      bool                `json:"result,omitempty"`
	Changed     bool                `json:"changed,omitempty"`
	Link        string              `json:"link,omitempty"`
	Deadline    string              `json:"deadline,omitempty"`
	ThreadID    string              `json:"threadId,omitempty"`
	Approvals   map[string]Approval `json:"approvals,omitempty"`
}

type Receipt struct {
	RequestHash string `json:"requestHash,omitempty"`
	ItemID      string `json:"itemId"`
	Version     int    `json:"version"`
	RunID       string `json:"runId,omitempty"`
}

type Fact struct {
	RequestHash string `json:"requestHash,omitempty"`
	RequestID   string `json:"requestId,omitempty"`
	Item        *Item  `json:"item,omitempty"`
	Run         *Run   `json:"run,omitempty"`
}

type State struct {
	Seq      uint64             `json:"seq"`
	Items    map[string]*Item   `json:"items"`
	Runs     map[string][]*Run  `json:"runs"`
	Requests map[string]Receipt `json:"requests,omitempty"`
	Consumed map[string]bool    `json:"consumed,omitempty"`
}

func NewState() State {
	return State{Items: map[string]*Item{}, Runs: map[string][]*Run{}, Requests: map[string]Receipt{}, Consumed: map[string]bool{}}
}

func (state State) Snapshot(internal bool) State {
	snapshot := State{Seq: state.Seq, Items: maps.Clone(state.Items), Runs: maps.Clone(state.Runs)}
	if internal {
		snapshot.Requests = maps.Clone(state.Requests)
		snapshot.Consumed = maps.Clone(state.Consumed)
	}
	return snapshot
}

func (item Item) Copy() Item {
	if item.Actions == nil {
		item.Actions = []Action{}
	} else {
		item.Actions = slices.Clone(item.Actions)
	}
	if item.Tags != nil {
		item.Tags = slices.Clone(item.Tags)
	}
	item.Exceptions = maps.Clone(item.Exceptions)
	item.Changes = maps.Clone(item.Changes)
	return item
}

func (item *Item) Action(id string) *Action {
	for index := range item.Actions {
		if item.Actions[index].ID == id {
			return &item.Actions[index]
		}
	}
	return nil
}

func (fact Fact) Receipt() Receipt {
	receipt := Receipt{RequestHash: fact.RequestHash}
	if fact.Item != nil {
		receipt.ItemID, receipt.Version = fact.Item.ID, fact.Item.Version
	}
	if fact.Run != nil {
		receipt.ItemID, receipt.Version, receipt.RunID = fact.Run.ItemID, fact.Run.Version, fact.Run.ID
	}
	return receipt
}

func (state *State) Apply(seq uint64, fact Fact) {
	state.Seq = seq
	if fact.RequestID != "" {
		if state.Requests == nil {
			state.Requests = map[string]Receipt{}
		}
		state.Requests[fact.RequestID] = fact.Receipt()
	}
	if fact.Item != nil {
		state.Items[fact.Item.ID] = fact.Item
	}
	run := fact.Run
	if run == nil {
		return
	}
	if run.Trigger == "scheduled" && run.Position >= 0 {
		if state.Consumed == nil {
			state.Consumed = map[string]bool{}
		}
		state.Consumed[run.Key] = true
	}
	history := []*Run{run}
	for _, prior := range state.Runs[run.ItemID] {
		if prior.Status == "uncertain" && run.Trigger == "retry" && prior.Key == run.Key && prior.Attempt < run.Attempt {
			resolved := *prior
			resolved.Status = "verified"
			resolved.Summary = "已确认未执行并重试"
			prior = &resolved
		}
		if prior.ID != run.ID && (len(history) < 20 || prior.Pending()) {
			history = append(history, prior)
		}
	}
	state.Runs[run.ItemID] = history
}

func (run Run) Pending() bool { return run.Status == "running" || run.Status == "uncertain" }

func (state State) FindRun(itemID, runID string) *Run {
	for _, run := range state.Runs[itemID] {
		if run.ID == runID {
			return run
		}
	}
	return nil
}

func (state *State) Permission(seq uint64, thread, turn string, payload json.RawMessage, asked bool) {
	var permission struct {
		RequestID string `json:"requestId"`
	}
	if thread == "" || json.Unmarshal(payload, &permission) != nil || permission.RequestID == "" {
		return
	}
	for _, runs := range state.Runs {
		for _, run := range runs {
			if run.Status != "running" || run.ThreadID != thread {
				continue
			}
			copyRun := *run
			copyRun.Approvals = maps.Clone(run.Approvals)
			if copyRun.Approvals == nil {
				copyRun.Approvals = map[string]Approval{}
			}
			if asked {
				copyRun.Approvals[permission.RequestID] = Approval{TurnID: turn, Permission: payload}
			} else {
				delete(copyRun.Approvals, permission.RequestID)
			}
			state.Apply(seq, Fact{Run: &copyRun})
			return
		}
	}
}
