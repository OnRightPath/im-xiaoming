package learning

import "slices"

var teachingPrompts = map[string]string{
	"solve":   "直接给出结论和成立条件，不出题，讲清就停。",
	"guide":   "保留定义和已知条件，留出下一步让我自己推。只问一个具体问题，先不要给答案。",
	"clarify": "先核对原文、版本与刚才的解释。资料有误就纠正，缺条件时只问一个澄清问题。",
	"probe":   "只改变一个会让不同思路得出不同结果的条件，让我预测，先不揭晓答案。",
	"explore": "找出两种可能解释，指出什么证据能区分它们。把未证实的解释标为猜想。",
}

func TeachingPrompt(action string) string { return teachingPrompts[action] }

// Changing just the spelling of an axis does not show transfer.
func differentAxisTask(a, b AxisChange) bool {
	if len(a.Order) != len(b.Order) {
		return false
	}
	for _, label := range a.Order {
		if !slices.Contains(b.Order, label) {
			return false
		}
	}
	return a.Axis != b.Axis || !slices.Equal(a.Order, b.Order)
}

// Compare the earliest observed follow-up per parent, including misses.
// These are observational counts, not an estimate of treatment effect.
func EpisodeComparisons(topic string, recent []Episode) []Comparison {
	children := firstLinkedEdits(recent)
	counts := map[string]Comparison{}
	for _, a := range recent {
		b, ok := children[a.ID]
		if !ok || a.Topic != topic || a.Method == "" || !delayedVariant(a, b) ||
			a.First.Uncertain || a.First.Result != "match" || b.Created.Sub(a.First.At) > followUpWindow ||
			a.Report != "self" && a.Method != "solve" {
			continue
		}
		result := b.Attribution()
		if result != "unaided" && result != "conflict" {
			continue
		}
		c := counts[a.Method]
		c.Method = a.Method
		c.Trials++
		if result == "unaided" {
			c.Independent++
		}
		counts[a.Method] = c
	}
	var list []Comparison
	for _, method := range []string{"explain", "guide", "solve", "probe", "clarify", "explore"} {
		if entry, ok := counts[method]; ok {
			list = append(list, entry)
		}
	}
	return list
}
