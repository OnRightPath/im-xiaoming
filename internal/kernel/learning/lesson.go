package learning

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// LessonPlan is a local read model. Only Instruction is suitable for an
// editable board request. Basis and Reason stay with the learner.
type LessonPlan struct {
	Version     string       `json:"version"`
	Goal        string       `json:"goal"`
	Focus       string       `json:"focus"`
	Action      string       `json:"action"`
	Instruction string       `json:"instruction"`
	Reason      string       `json:"reason"`
	Steps       []LessonStep `json:"steps"`
}

type LessonStep struct {
	Relation string        `json:"relation,omitempty"`
	Topic    string        `json:"topic"`
	Title    string        `json:"title"`
	State    string        `json:"state"`
	Basis    []LessonBasis `json:"basis,omitempty"`
}

type LessonBasis struct {
	ContraryStep string    `json:"contraryStep,omitempty"`
	Task         string    `json:"task"`
	Version      string    `json:"version"`
	Step         string    `json:"step"`
	At           time.Time `json:"at"`
	Result       string    `json:"result"`
	Assisted     bool      `json:"assisted,omitempty"`
	Current      bool      `json:"current,omitempty"`
	Focus        string    `json:"focus,omitempty"`
}

func lessonObservation(v View, current bool) (LessonBasis, bool) {
	if v.Task.Version != rubric || v.Task.ID == "" || (!current && !v.Saved) {
		return LessonBasis{}, false
	}
	var first LessonBasis
	for _, s := range v.Steps {
		if s.Kind != "submit" {
			continue
		}
		if s.ID == "" {
			return LessonBasis{}, false
		}
		if first.Task == "" {
			first = LessonBasis{Task: v.Task.ID, Version: v.Task.Version, Step: s.ID, At: s.At, Result: v.Judgement, Assisted: s.Assisted, Current: current, Focus: s.Focus}
			continue
		}
		// A contradictory retry prevents abbreviation. A successful retry
		// after feedback never turns the first attempt into independent work.
		if s.Result == "conflict" && first.Result == "unaided" {
			first.Result = "mixed"
			first.ContraryStep = s.ID
		}
	}
	return first, first.Task != ""
}

// Keep one witness per outcome, including contrary observations, ordered
// deterministically even when the workspace notes arrive in map order.
func alignStep(topic Topic, history []View, current *View) LessonStep {
	step := LessonStep{Topic: topic.ID, Title: topic.Title, State: "unknown"}
	if current != nil && current.Task.Topic == topic.ID {
		if b, ok := lessonObservation(*current, true); ok {
			step.Basis = append(step.Basis, b)
		}
	}
	for _, v := range history {
		if v.Task.Topic != topic.ID || current != nil && v.Task.ID == current.Task.ID {
			continue
		}
		if b, ok := lessonObservation(v, false); ok {
			step.Basis = append(step.Basis, b)
		}
	}
	slices.SortFunc(step.Basis, func(a, b LessonBasis) int {
		if a.Current != b.Current {
			if a.Current {
				return -1
			}
			return 1
		}
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.Task, a.Task))
	})
	seen := map[string]bool{}
	step.Basis = slices.DeleteFunc(step.Basis, func(b LessonBasis) bool {
		if seen[b.Result] {
			return true
		}
		seen[b.Result] = true
		return false
	})
	if len(step.Basis) > 0 {
		step.State = step.Basis[0].Result
		if seen["mixed"] || seen["conflict"] && seen["unaided"] {
			step.State = "mixed"
		}
	}
	return step
}

// PlanLesson joins an exact task and its direct prerequisites only. The
// host supplies purpose-filtered observations from the same snapshot.
// Graph edges can flag a disputed premise, never extend the grading scope.
func (g *KnowledgeGraph) PlanLesson(point string, history []View, current *View) *LessonPlan {
	if !g.available(point) {
		return nil
	}
	p := &LessonPlan{Version: "lesson-v1", Goal: point}
	goal, graded := TopicByID(exerciseFor(point))
	if current != nil && (!graded || current.Task.Topic != goal.ID || current.Task.Version != rubric) {
		return nil
	}
	if !graded {
		// An ungraded goal can borrow a direct premise as an example, never
		// as its own result. Ignore aliases, cycles and exploratory links.
		if len(history) == 0 || g.disputed(point) {
			return nil
		}
		members := g.Equivalents(point)
		seen := map[string]bool{}
		for _, link := range g.Related(point) {
			id, _ := g.prerequisite(point, link)
			if id == "" || seen[id] || slices.Contains(members, link.To) || g.disputed(link.To) {
				continue
			}
			seen[id] = true
			topic, _ := TopicByID(id)
			step := alignStep(topic, history, nil)
			if len(step.Basis) > 0 {
				step.Relation = link.ID
				p.Steps = append(p.Steps, step)
			}
		}
		if len(p.Steps) == 0 {
			return nil
		}
		p.Steps = append(p.Steps, LessonStep{Topic: "goal/" + point, Title: "当前问题", State: "unknown"})
		p.decide()
		return p
	}
	for _, id := range append(slices.Clone(goal.Prerequisites), goal.ID) {
		topic, ok := TopicByID(id)
		if !ok {
			return nil
		}
		step := alignStep(topic, history, current)
		if g.disputed(BasePrefix + id) {
			step.State = "disputed"
			step.Basis = nil
		}
		p.Steps = append(p.Steps, step)
	}
	p.decide()
	return p
}

func (p *LessonPlan) decide() {
	move := func(topic, action, reason, instruction string) {
		p.Focus, p.Action, p.Reason, p.Instruction = topic, action, reason, instruction
	}
	for _, s := range p.Steps {
		if s.State == "disputed" {
			move(s.Topic, "verify", "相关材料有分歧，先核对适用条件。", "请先核对「"+s.Title+"」的条件和来源，用一个例子比较两种解释，暂缓判定对错。")
			return
		}
	}
	target := p.Steps[len(p.Steps)-1]
	if len(target.Basis) > 0 {
		b := target.Basis[0]
		if b.Result == "conflict" && (b.Current || target.State != "mixed") {
			switch b.Focus {
			case "axes":
				move("axes", "locate", "数量都出现了，但位置不同。先排除笔误。", "用一组数量各不相同的数据，只画轴名和空格。先问我设备数应填在哪一格，等我回答再填数。")
				return
			case "fields":
				move("fields", "locate", "差异只在通道数。先核对需求改变了什么。", "只画一次采样，比较新增一栏和换算单位。先问哪种情况会改变栏数，等我回答。")
				return
			}
		}
	}
	if target.State == "unaided" {
		move(target.Topic, "vary", "同类题有首次答对且未记录帮助的经历。", "沿用原理，只换一个条件，让我先预测变化，等我回答再解释。")
		return
	}
	for _, s := range p.Steps {
		switch s.State {
		case "mixed", "conflict":
			move(s.Topic, "check", "作答和条件有分歧，先核对这一步。", "用一个具体例子对照「"+s.Title+"」的两种可能，先让我指出差别，等我回答。")
			return
		case "ambiguous", "demonstration", "assisted", "recognition":
			move(s.Topic, "probe", "现有记录还不能区分独立完成和借助线索。", "换一个能区分不同解法的例子，只考察「"+s.Title+"」。先收起提示，等我回答再讲。")
			return
		}
	}
	var brief []string
	focus := target
	for _, s := range p.Steps[:len(p.Steps)-1] {
		if s.State == "unaided" {
			brief = append(brief, s.Title)
		} else if focus.Topic == target.Topic {
			focus = s
		}
	}
	if len(brief) > 0 {
		move(focus.Topic, "expand", "已有部分步骤的独立作答，可以缩短铺垫。", "用一个完整例子，一句话带过「"+strings.Join(brief, "、")+"」，重点演示「"+focus.Title+"」怎么做，再回到原问题。")
		return
	}
	move(target.Topic, "example", "没有可直接沿用的记录，从具体例子开始。", "用一个例子从已知条件推到结果，再换一个条件让我试。")
}
