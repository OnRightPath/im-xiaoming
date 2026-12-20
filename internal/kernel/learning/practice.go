package learning

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A record contains only host-observed actions. It becomes durable as one
// immutable unit, by explicit consent after practice. No drafts or chat text.
type Record struct {
	TeacherVersion string    `json:"teacherVersion,omitempty"`
	Previous       string    `json:"previous,omitempty"`
	ID             string    `json:"id"`
	Topic          string    `json:"topic"`
	Version        string    `json:"version"`
	Seed           int       `json:"seed"`
	Strategy       string    `json:"strategy"`
	Created        time.Time `json:"created"`
	Repeat         bool      `json:"repeat,omitempty"`
	Steps          []Step    `json:"steps"`
}

type Step struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	Value    string    `json:"value,omitempty"` // canonical numbers or option index only
	External bool      `json:"external,omitempty"`
}

type Observation struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	Answer   string    `json:"answer,omitempty"`
	Assisted bool      `json:"assisted,omitempty"`
	Feedback
}

type View struct {
	teacherVersion string
	previous       string
	created        time.Time
	Coaching       *Coaching `json:"coaching,omitempty"`
	seed           int
	Task           Task          `json:"task"`
	Steps          []Observation `json:"steps"`
	Judgement      string        `json:"judgement"`
	Hints          int           `json:"hints"`
	Revealed       bool          `json:"revealed"`
	Repeat         bool          `json:"repeat"`
	Saved          bool          `json:"saved"`
	Next           Decision      `json:"next"`
}

func (r Record) Exercise() (Exercise, error) {
	if r.Version != rubric && r.Version != legacyRubric {
		return Exercise{}, errors.New("题目版本已经改变，请换一题")
	}
	return buildVersion(r.ID, r.Topic, r.Seed, r.Strategy, "", r.Version)
}

func (r Record) Add(action Step) (Record, error) {
	task, err := r.Exercise()
	if err != nil {
		return r, err
	}
	switch action.Kind {
	case "submit":
		answer, _, err := task.Check(action.Value)
		if err != nil {
			return r, err
		}
		if task.Format == "choice" {
			answer = strconv.Itoa(slices.Index(task.Options, answer) + 1)
		}
		action.Value = answer
	case "hint", "example", "reveal", "ask":
		action.Value = ""
		action.External = false
	default:
		return r, errors.New("未知练习操作")
	}
	hints := 0
	for _, prior := range r.Steps {
		if prior.ID == action.ID {
			if prior.Kind != action.Kind || prior.Value != action.Value || prior.External != action.External {
				return r, errors.New("这个操作已经提交过，内容不一致")
			}
			return r, nil
		}
		if prior.Kind == "hint" {
			hints++
		}
		if prior.Kind == "example" && action.Kind == "example" {
			return r, errors.New("已经看过例子")
		}
		if prior.Kind == "reveal" && (action.Kind == "hint" || action.Kind == "example" || action.Kind == "reveal") {
			return r, errors.New("已经看过讲解")
		}
	}
	if action.Kind == "hint" && (r.TeacherVersion == teacherVersion || r.TeacherVersion == shapeFeedback) {
		v, err := Assess(r)
		if err != nil {
			return r, err
		}
		hints = v.Hints
	}
	if action.Kind == "hint" && hints >= len(task.Hints) {
		return r, errors.New("已经看过全部提示")
	}
	if len(r.Steps) >= 128 {
		return r, errors.New("这道题已练习多次，可以换个例子")
	}
	r.Steps = append(slices.Clip(r.Steps), action)
	return r, nil
}

// Assess always replays in host order. Neither a later hint nor a correct
// retry can replace an earlier independent attempt.
func Assess(r Record) (View, error) {
	t, err := r.Exercise()
	if err != nil {
		return View{}, err
	}
	v := View{teacherVersion: r.TeacherVersion, previous: r.Previous, created: r.Created, seed: r.Seed, Task: t.Task, Steps: []Observation{}, Judgement: "unknown", Repeat: r.Repeat}
	helped, attempted := r.Repeat, false
	for _, step := range r.Steps {
		o := Observation{ID: step.ID, At: step.At, Kind: step.Kind}
		switch step.Kind {
		case "hint":
			if v.Hints >= len(t.Hints) {
				return View{}, errors.New("提示版本不匹配")
			}
			o.Text = t.Hints[v.Hints]
			if (v.teacherVersion == teacherVersion || v.teacherVersion == shapeFeedback) && v.Hints == 0 && slices.ContainsFunc(v.Steps, func(prev Observation) bool { return strings.Contains(prev.Text, o.Text) }) {
				o.Text = t.Hints[1]
				v.Hints++
			}
			v.Hints++
		case "example":
			o.Text = exampleFor(t.Topic)
		case "reveal":
			v.Revealed = true
			o.Text = t.Solution() + "。" + t.Rationale
		case "ask":
			o.Text = "已选择向对话求助，之后的作答只作练习。"
		case "submit":
			o.Answer, o.Feedback, err = t.Check(step.Value)
			if err != nil {
				return View{}, err
			}
			o.Assisted = helped || step.External
			if v.teacherVersion == shapeFeedback && o.Focus == "axes" {
				o.Text = "三个数量都出现了。先把每个数指回接口中的轴名，哪一位没有对上？"
			}
			if !attempted {
				switch {
				case o.Result == "conflict":
					v.Judgement = "conflict"
				case o.Assisted:
					v.Judgement = "assisted"
				case r.Topic == "axes" && r.Seed == 1:
					v.Judgement = "demonstration"
				case o.Result == "correct":
					v.Judgement = "unaided"
				default:
					v.Judgement = o.Result
				}
			}
			attempted = true
		default:
			return View{}, errors.New("无法还原练习")
		}
		helped = true // feedback itself can disclose the deciding step
		v.Steps = append(v.Steps, o)
	}
	v.Next = Next([]View{v}, r.Created)
	return v, nil
}

func (v View) Submitted() bool {
	return slices.ContainsFunc(v.Steps, func(s Observation) bool { return s.Kind == "submit" })
}

func (v View) Latest() time.Time {
	for i := len(v.Steps) - 1; i >= 0; i-- {
		if v.Steps[i].Kind == "submit" {
			return v.Steps[i].At
		}
	}
	return time.Time{}
}

func (v View) firstSubmission() time.Time {
	for _, step := range v.Steps {
		if step.Kind == "submit" {
			return step.At
		}
	}
	return time.Time{}
}

type Decision struct {
	pairedSeed *int
	Topic      string     `json:"topic,omitempty"`
	Strategy   string     `json:"strategy"`
	Reason     string     `json:"reason"`
	Basis      string     `json:"basis,omitempty"`
	ReviewAt   *time.Time `json:"reviewAt,omitempty"`
}

func Goal(topic string) string {
	switch topic {
	case "cause", "control":
		return "research"
	case "layout":
		return "layout"
	default:
		return "shape"
	}
}

func TopicsForGoal(goal string) []string {
	topicsForGoal := []string{}
	for _, topic := range topics {
		if Goal(topic.ID) == goal {
			topicsForGoal = append(topicsForGoal, topic.ID)
		}
	}
	return topicsForGoal
}

// Next is scoped to one goal. Views are ordered by actual practice time,
// newest first. Staying silent is a valid outcome, including after success.
func Next(history []View, now time.Time) Decision {
	if len(history) == 0 {
		return Decision{Topic: "axes", Strategy: "start", Reason: "试着按接口约定填入数量。"}
	}
	last := history[0]
	id, topic := last.Task.ID, last.Task.Topic
	choose := func(next, strategy, reason string) Decision {
		return Decision{Topic: next, Strategy: strategy, Reason: reason, Basis: id}
	}
	rotate := func(reason string) Decision {
		d := choose("axes", "rotate", reason)
		seed := last.seed
		if seed > 1 {
			seed ^= 1
		}
		d.pairedSeed = &seed
		return d
	}
	if !last.Submitted() && len(last.Steps) > 0 {
		return choose(topic, "retry", "已经看过帮助。还可以试一个新例子。")
	}
	if !last.Submitted() {
		return choose(topic, "start", "先自己试，随时可以看提示。")
	}
	for index := len(last.Steps) - 1; index >= 0; index-- {
		step := last.Steps[index]
		if step.Kind != "submit" {
			continue
		}
		if (last.Judgement == "unaided" || last.Judgement == "recognition" || last.Judgement == "demonstration") && step.Result == "conflict" {
			return choose(topic, "retry", "首次作答正确，后一次作答与条件不符。可以用新例子核对差异。")
		}
		break
	}
	if topic == "layout" && last.Judgement == "ambiguous" {
		d := choose("layout", "contrast", "保持通道数不变，只换文件写入顺序。")
		seed := last.seed - 1
		d.pairedSeed = &seed
		return d
	}
	if topic == "axes" && last.seed == 0 && (last.Judgement == "ambiguous" || last.Repeat) {
		return choose("axes", "contrast", "前两项恰好相等。只改设备数，看看哪一项跟着变。")
	}
	if topic == "axes" && last.Judgement == "demonstration" {
		if last.Task.Strategy != "rotate" {
			return rotate("这是固定示范，不能确认是否已见过。换排列再看一次。")
		}
		return choose("axes", "retry", "再用一组新数据，看看能否独立判断。")
	}
	if last.Judgement == "recognition" {
		if topic == "cause" {
			return choose("control", "transfer", "刚才辨认了另一种解释。这次看看怎样区分它们。")
		}
		return choose("", "stop", "已辨认出验证方法。是否能自己设计实验，还需要新的证据。")
	}
	if last.Judgement != "unaided" {
		if len(last.Steps) == 1 && !last.Steps[0].Assisted {
			switch last.Steps[0].Focus {
			case "axes":
				return choose("axes", "retry", "数量都出现了。先单独核对每个位置代表哪个轴。")
			case "fields":
				return choose("fields", "retry", "只有通道数不同。先数一次采样要填的栏位。")
			}
		}
		if last.Task.Format == "choice" && last.Repeat {
			return choose("", "stop", "这是练过的例子。可以先到这里，或向当前 Agent 询问新情境。")
		}
		repeatedConflict := last.Judgement == "conflict" && len(history) > 1 &&
			history[1].Task.Topic == topic && history[1].Judgement == "conflict"
		if topic == "axes" && last.seed > 0 && last.Task.Strategy != "rotate" && repeatedConflict {
			return rotate("两次首次作答都与约定不符。换个排列，先找出每一位的含义。")
		}
		return choose(topic, "retry", "换一个条件再试，保留题目约定，先收起提示。")
	}
	switch topic {
	case "fields":
		return choose("axes", "combine", "这次首次作答数对了栏位。接下来把数量放到约定的位置。")
	case "axes":
		if last.Task.Strategy != "rotate" {
			return rotate("这次排列填对了。换一个接口，看看位置怎么变。")
		}
		return choose("compose", "combine", "已在新排列中填对。接下来自己判断需求改变了什么。")
	case "compose":
		return choose("boundary", "contrast", "试一个相似的变更，看看同一方法是否适用。")
	case "boundary":
		return choose("transfer", "transfer", "换一个真实场景，自己找出分组和顺序。")
	case "transfer", "layout":
		first := last.firstSubmission()
		review := first.Add(7 * 24 * time.Hour)
		if !now.Before(review) {
			return choose(topic, "review", fmt.Sprintf("距离这次首次答对已过 %d 天，可以再试一个新例子。", int(now.Sub(first).Hours()/24)))
		}
		d := choose("", "stop", "这次首次作答正确，可以先到这里。想复习的话，建议一周后再试。")
		d.ReviewAt = &review
		return d
	}
	return choose("", "stop", "这次首次作答正确，可以先到这里。")
}

// Select freezes an instance before any submission. The host supplies entropy.
func Select(id string, d Decision, seed int, now time.Time) (Record, error) {
	if d.pairedSeed != nil {
		seed = *d.pairedSeed
	}
	if d.Strategy == "start" && d.Topic == "layout" {
		seed |= 1
	}
	if d.Strategy == "start" && d.Topic == "axes" {
		seed = 0
	}
	if d.Strategy == "contrast" && d.Topic == "axes" {
		seed = 1
	}
	r := Record{TeacherVersion: feedbackVersion(d.Topic), ID: id, Topic: d.Topic, Version: rubric, Seed: seed, Strategy: d.Strategy, Created: now}
	_, err := r.Exercise()
	return r, err
}
