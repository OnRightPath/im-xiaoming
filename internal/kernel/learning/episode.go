package learning

import (
	"slices"
	"time"
)

// TaskAnchor locates the original task without copying selected text.
type TaskAnchor struct {
	ThreadID string `json:"threadId,omitempty"`
	TurnID   string `json:"turnId,omitempty"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Version  string `json:"version,omitempty"`
}

// An episode is temporary until its owner reviews the first attempt and saves.
// An attributed result is always derived, never supplied by a client or model.
type Episode struct {
	ID         string      `json:"id"`
	Revision   int         `json:"revision"`
	Origin     TaskAnchor  `json:"origin"`
	Board      string      `json:"board,omitempty"`
	Topic      string      `json:"topic,omitempty"`
	Previous   string      `json:"previous,omitempty"`
	Created    time.Time   `json:"created"`
	ResumedAt  *time.Time  `json:"resumedAt,omitempty"`
	Actions    []string    `json:"actions,omitempty"`
	Method     string      `json:"method,omitempty"`
	Target     *TaskAnchor `json:"target,omitempty"`
	Rule       *AxisChange `json:"rule,omitempty"`
	First      *Attempt    `json:"first,omitempty"`
	Report     string      `json:"report,omitempty"`
	Hypothesis *Hypothesis `json:"hypothesis,omitempty"`
}

type Attempt struct {
	Seq     uint64    `json:"seq"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`
	Result  string    `json:"result"`
	// Activity between the task and the edit can make attribution uncertain.
	Uncertain bool `json:"uncertain,omitempty"`
}

type Guidance struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type LearningContext struct {
	Intent          string
	Prior           string
	CanContinue     bool
	MaterialInDoubt bool
}

// Decide respects the current request before using any earlier evidence.
// Reason is safe to show. No personal history is included in agent prompts.
func Decide(c LearningContext) Guidance {
	switch {
	case c.Intent == "stop":
		return Guidance{"none", "结束本次学习。"}
	case c.CanContinue:
		return Guidance{"return", "回到原任务，试试刚才卡住的那一步。"}
	case c.MaterialInDoubt:
		return Guidance{"clarify", "先核对原文和必要条件。"}
	case c.Intent == "quick":
		return Guidance{"solve", "直接给出结论和必要条件。"}
	case c.Intent == "derive":
		return Guidance{"guide", "保留定义，先自己推一步。"}
	case c.Intent == "check":
		return Guidance{"probe", "只换一个条件，先预测哪里会变。"}
	case c.Intent == "explore":
		return Guidance{"explore", "找一个能区分两种解释的例子。"}
	case c.Intent == "apply":
		switch c.Prior {
		case "unaided":
			return Guidance{"review", "换一个条件或轴序，先自己试。"}
		case "conflict":
			return Guidance{"probe", "先核对改动的是哪个量，再试一次。"}
		case "assisted":
			return Guidance{"guide", "保留任务条件，试着自己完成关键一步。"}
		}
		return Guidance{"return", "打开要修改的文件，先约定怎样核对。"}
	default:
		return Guidance{"explain", "围绕选中的内容，先讲清眼前这一步。"}
	}
}

func (e Episode) Attribution() string {
	if e.Report == "help" || slices.Contains(e.Actions, "solve") {
		return "assisted"
	}
	if e.First == nil || e.First.Uncertain || e.Rule == nil || e.Report != "self" {
		return "unknown"
	}
	switch e.First.Result {
	case "match":
		return "unaided"
	case "mismatch":
		return "conflict"
	}
	return "unknown"
}

type EpisodeView struct {
	Episode
	Attribution   string     `json:"attribution"`
	Next          Guidance   `json:"next"`
	DelayedChange bool       `json:"delayedChange,omitempty"`
	ReviewAt      *time.Time `json:"reviewAt,omitempty"`
}

// Compare only explicitly linked observations. A second save of the same
// file, a changed number alone, or a missing/retracted parent is insufficient.
func (e Episode) View(prior *Episode) EpisodeView {
	a := e.Attribution()
	v := EpisodeView{Episode: e, Attribution: a, Next: Decide(LearningContext{Intent: "apply", Prior: a})}
	if e.Hypothesis != nil && a == "unknown" {
		v.Next = Decide(LearningContext{Intent: "check"})
	}
	if prior != nil && a == "unaided" && delayedVariant(*prior, e) {
		v.DelayedChange = true
	}
	if e.First != nil {
		days := 1
		if a == "unaided" {
			days = 7
		}
		if v.DelayedChange {
			days = 14
		}
		at := e.First.At.Add(time.Duration(days) * 24 * time.Hour)
		v.ReviewAt = &at
	}
	return v
}

// ScheduledReview follows explicit links in save order. A withdrawn link
// breaks the chain. Completing a reminder does not create an observation.
func ScheduledReview(source Episode, newestFirst []Episode, now time.Time) EpisodeView {
	selected := source.View(nil)
	family := map[string]Episode{source.ID: source}
	for _, e := range slices.Backward(newestFirst) {
		parent, ok := family[e.Previous]
		if !ok || e.Topic != source.Topic {
			continue
		}
		family[e.ID] = e
		if e.First != nil && (selected.First == nil || e.First.Seq > selected.First.Seq) {
			selected = e.View(&parent)
		}
	}
	if selected.ID != source.ID && selected.Attribution == "unaided" && selected.ReviewAt != nil && now.Before(*selected.ReviewAt) {
		selected.Next = Guidance{"none", "最近已在关联任务中首次改对，可以跳过这次重复练习。"}
	}
	return selected
}
