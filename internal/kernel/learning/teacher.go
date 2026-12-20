package learning

import (
	"fmt"
	"slices"
	"time"
)

const teacherVersion = "feedback-v1"
const shapeFeedback = "shape-feedback-v2"

// Keep the original feedback on replay and compare like interventions only.
func feedbackVersion(topic string) string {
	if topic == "compose" {
		return shapeFeedback
	}
	return teacherVersion
}

func exampleFor(topic string) string {
	switch topic {
	case "fields":
		return "一张表分别记早温和晚温。都填 12，仍要留早、晚两个位置。试着把题里的栏名也列出来。"
	case "axes":
		return "两家店各有七件货。按「店、货」写 [2,7]，改按「货、店」就写 [7,2]。先比对接口里的名字。"
	case "compose", "boundary":
		return "每车记里程和油量，占两栏。公里改成米仍占两栏，另记车速才变三栏。对照这次需求，哪一项变了？"
	case "transfer":
		return "每班每周填到课、缺席两项，再填请假就共三项。接口若要求「班、周、项目」，这个数量就放在末位。题里接口如何排？"
	case "layout":
		return "甲乙各有两次读数。按人写是甲甲乙乙，按轮写是甲乙甲乙。用题里的顺序给位置编号。"
	case "cause":
		return "雨天带伞和堵车常一起出现，降雨能同时影响两者。还有什么因素能同时改变题里的两件事？"
	case "control":
		return "要区分熟悉路线和学会看地图，可以换一条陌生路线，保留同一张地图。两种解释会预测什么？"
	}
	return ""
}

type Comparison struct {
	Method      string `json:"method"`
	Trials      int    `json:"trials"`
	Independent int    `json:"independent"`
	Steps       int    `json:"steps"`
}
type Coaching struct {
	Method      string       `json:"method"`
	Reason      string       `json:"reason"`
	Comparisons []Comparison `json:"comparisons"`
}

// Only compare the same observable starting point: a first, unsupported
// mismatch. A planned action or an unobserved outcome contributes nothing.
func comparable(v View) bool {
	return v.teacherVersion == feedbackVersion(v.Task.Topic) && v.Task.Version == rubric && !v.Repeat &&
		v.Task.Format != "choice" && !(v.Task.Topic == "axes" && v.seed <= 1) &&
		!(v.Task.Topic == "layout" && v.seed%2 == 1) &&
		len(v.Steps) > 0 && v.Steps[0].Kind == "submit" && !v.Steps[0].Assisted
}

func intervention(v View) (string, int) {
	method := "feedback"
	cost := 0
	for _, step := range v.Steps[1:] {
		if step.Kind == "submit" {
			continue
		}
		if step.Kind != "hint" && step.Kind != "example" || method != "feedback" && method != step.Kind {
			return "", 0
		}
		method = step.Kind
		cost++
	}
	return method, cost
}

// Link before showing the new task. Later withdrawal invalidates the pair
// instead of silently attributing the result to an older intervention.
func (r *Record) Link(previous View) {
	if previous.Saved && previous.Task.Topic == r.Topic && previous.Submitted() && !r.Created.Before(previous.Steps[len(previous.Steps)-1].At) {
		r.Previous = previous.Task.ID
	}
}

func Coach(current View, history []View) *Coaching {
	if !comparable(current) || current.Judgement != "conflict" || len(current.Steps) != 1 || current.Saved {
		return nil
	}
	result := &Coaching{Method: "hint", Reason: "先试一条提示。还没有足够的同类隔日记录来比较教法。", Comparisons: []Comparison{{Method: "feedback"}, {Method: "hint"}, {Method: "example"}}}
	// Evaluate only adjacent saved experiences ordered by real task creation,
	// never UI pagination, save time or a later retry.
	rows := make([]View, 0, len(history))
	for _, v := range history {
		if v.Saved && v.Task.Topic == current.Task.Topic && v.Task.ID != current.Task.ID {
			rows = append(rows, v)
		}
	}
	slices.SortStableFunc(rows, func(a, b View) int { return a.created.Compare(b.created) })
	for i := 1; i < len(rows); i++ {
		a, b := rows[i-1], rows[i]
		if b.previous != a.Task.ID || !comparable(a) || !comparable(b) || a.Judgement != "conflict" ||
			b.Judgement != "unaided" && b.Judgement != "conflict" || a.Task.Fingerprint() == b.Task.Fingerprint() ||
			b.created.Sub(a.Steps[len(a.Steps)-1].At) < 24*time.Hour || b.created.Sub(a.Steps[len(a.Steps)-1].At) > 30*24*time.Hour ||
			b.firstSubmission().Before(b.created) || b.firstSubmission().After(current.created) {
			continue
		}
		method, cost := intervention(a)
		for j := range result.Comparisons {
			stat := &result.Comparisons[j]
			if stat.Method != method {
				continue
			}
			stat.Trials++
			stat.Steps += cost
			if b.Judgement == "unaided" {
				stat.Independent++
			}
		}
	}
	// Personal suggestions only. Require repeated observations of at least
	// two alternatives, break equal observed rates in favour of less help.
	var best *Comparison
	count := 0
	for i := range result.Comparisons {
		v := &result.Comparisons[i]
		if v.Trials < 2 {
			continue
		}
		count++
		if best == nil || v.Independent*best.Trials > best.Independent*v.Trials ||
			v.Independent*best.Trials == best.Independent*v.Trials && v.Steps*best.Trials < best.Steps*v.Trials {
			best = v
		}
	}
	if count >= 2 && best.Independent > 0 {
		result.Method = best.Method
		result.Reason = fmt.Sprintf("你的同类记录中，%d 次里有 %d 次在隔天的新题上首次答对，未记录到帮助。可优先试试，不能断定是教法的作用。", best.Trials, best.Independent)
	}
	return result
}
