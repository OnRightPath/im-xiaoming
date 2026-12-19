package learning

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Built-in nodes are points of attachment, never a grading key for user material.
const BasePrefix = "base:"

func CourseGraph() *KnowledgeGraph {
	g := NewKnowledgeGraph()
	for _, topic := range topics {
		id := BasePrefix + topic.ID
		g.Mentions[id] = KnowledgeMention{ID: id, Name: topic.Title, Statement: topic.Statement, Source: "内置练习 · " + rubric}
		for _, pre := range topic.Prerequisites {
			key := id + ":" + pre
			g.Relations[key] = KnowledgeRelation{ID: key, From: id, To: BasePrefix + pre, Kind: "需要先理解", Source: "内置练习 · " + rubric}
		}
	}
	return g
}

type Route struct {
	Focus    string              `json:"focus"`
	Members  []string            `json:"members"`
	Links    []KnowledgeRelation `json:"links"`
	Method   string              `json:"method"`
	Reason   string              `json:"reason"`
	Prompt   string              `json:"prompt"`
	Next     string              `json:"next,omitempty"`
	Practice string              `json:"practice,omitempty"`
}

// Personal keeps course nodes only as endpoints of the learner's own
// active links. Course prerequisites are not part of the personal graph.
func (g *KnowledgeGraph) Personal() *KnowledgeGraph {
	out := NewKnowledgeGraph()
	for k, m := range g.Mentions {
		if !strings.HasPrefix(k, BasePrefix) && g.available(k) {
			out.Mentions[k] = m
		}
	}
	for k, r := range g.Relations {
		if !strings.HasPrefix(k, BasePrefix) && !g.Revoked[k] && g.available(r.From) && g.available(r.To) {
			out.Relations[k] = r
			out.Mentions[r.From] = g.Mentions[r.From]
			out.Mentions[r.To] = g.Mentions[r.To]
		}
	}
	for k, m := range g.Mappings {
		if !g.Revoked[k] && g.available(m.Left) && g.available(m.Right) {
			out.Mappings[k] = m
			out.Mentions[m.Left] = g.Mentions[m.Left]
			out.Mentions[m.Right] = g.Mentions[m.Right]
		}
	}
	return out
}

func (g *KnowledgeGraph) Focus(requested string) string {
	if g.available(requested) {
		return requested
	}
	var personal, linked string
	for id := range g.Mentions {
		if strings.HasPrefix(id, BasePrefix) {
			if linked == "" || id < linked {
				linked = id
			}
		} else if personal == "" || id < personal {
			personal = id
		}
	}
	if personal != "" {
		return personal
	}
	return linked
}

func (g *KnowledgeGraph) disputed(id string) bool {
	for _, link := range g.Related(id) {
		if link.Kind == "反例" || link.Kind == "有分歧" {
			return true
		}
	}
	return false
}

func (g *KnowledgeGraph) describe(id string) string {
	m := g.Mentions[id]
	return fmt.Sprintf("「%s」%s%s（来源 %s）", m.Name, m.Statement, condition(m.Condition), m.Source)
}

func condition(s string) string {
	if s == "" {
		return ""
	}
	return "（仅在 " + s + "）"
}

// Guide chooses one move. Only direct, unconditional prerequisites can
// trigger a local exercise. Aliases never transfer a learner's evidence.
func (g *KnowledgeGraph) Guide(id string, history []View) Route {
	members := g.Equivalents(id)
	if len(members) == 0 {
		return Route{}
	}
	links := g.Related(id)
	route := Route{Focus: id, Members: members, Links: links, Method: "自述", Reason: "先用自己的话解释，再核对原说法。"}
	context := "以下是待核对的资料。\n" + g.describe(id)
	for _, alias := range members {
		if alias != id {
			context += "\n同指的说法 " + g.describe(alias)
		}
	}
	route.Prompt = context + "\n请保留必要条件，先问一个能检验我理解的问题，等我回答。"
	if strings.HasPrefix(id, BasePrefix) {
		route.Practice = strings.TrimPrefix(id, BasePrefix)
	}
	// Prefer an actual counterexample, then a missing premise, then an analogy.
	candidates := slices.Clone(links)
	sort.SliceStable(candidates, func(i, j int) bool {
		return strings.HasPrefix(candidates[j].ID, BasePrefix) && !strings.HasPrefix(candidates[i].ID, BasePrefix)
	})
	for _, kind := range []string{"反例", "有分歧", "需要先理解", "可以类比", "可能相关", "支持", "修订自"} {
		for _, r := range candidates {
			if r.Kind != kind {
				continue
			}
			other := r.To
			if !slices.Contains(members, r.From) {
				if kind == "需要先理解" || kind == "修订自" {
					continue
				}
				other = r.From
			}
			if slices.Contains(members, other) && kind != "反例" && kind != "有分歧" {
				continue
			}
			detail := g.describe(r.From) + "\n" + kind + condition(r.Condition) + "（依据 " + r.Source + "）\n" + g.describe(r.To)
			name := g.Mentions[other].Name
			instruction := ""
			switch kind {
			case "反例", "有分歧":
				route.Method = "辨析"
				route.Practice = ""
				route.Reason = "这里有分歧。先找出两种说法会给出不同预测的条件。"
				instruction = "请先核对各自前提，给出能区分这两种说法的例子。让我先预测，不要预设哪方正确。"
			case "需要先理解":
				if g.disputed(other) {
					route.Method = "核对前提"
					route.Practice = ""
					route.Reason = "前提「" + name + "」有分歧，先打开它核对。"
					instruction = "请先问我这个前提在什么条件下成立，暂缓判断对错。"
					break
				}
				topic := strings.TrimPrefix(other, BasePrefix)
				scope := condition(r.Condition)
				for _, node := range []string{id, r.From, other} {
					if c := g.Mentions[node].Condition; c != "" && !strings.Contains(scope, condition(c)) {
						scope += condition(c)
					}
				}
				if strings.HasPrefix(other, BasePrefix) && scope == "" && r.From == id {
					observed := false
					for _, v := range history {
						if v.Saved && v.Task.Topic == topic {
							observed = v.Judgement == "unaided" && v.Task.Version == rubric &&
								!slices.ContainsFunc(v.Steps, func(o Observation) bool { return o.Result == "conflict" })
							break
						}
					}
					if observed {
						continue
					}
					route.Practice = topic
				} else {
					route.Practice = ""
				}
				route.Method = "核对前提"
				route.Reason = "先试试「" + name + "」" + scope + "，再回到当前问题。"
				instruction = "请先核对这个前提是否适用，只问我关于前提的一个问题，等我回答。"
			case "可以类比":
				route.Method = "类比"
				route.Reason = "从「" + name + "」入手，找一个类比失效的条件。"
				instruction = "请用这条类比讲一个关键关系，留给我指出类比的边界。"
			default:
				route.Method = "核对联系"
				route.Reason = "试着解释和「" + name + "」的联系，以及这条联系适用的条件。"
				instruction = "请把这条联系当作待验证的想法，问我一个能检验它的问题。"
			}
			route.Next = other
			route.Prompt = context + "\n" + detail + "\n" + instruction
			return route
		}
	}
	return route
}
