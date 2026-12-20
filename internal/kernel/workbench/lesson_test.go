package workbench

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/learning"
)

func TestLessonConsentCorrectionWithdrawalAndReplay(t *testing.T) {
	s, tc := teachingService(t)
	count := 0
	practice := func(action, id, step, value string) map[string]any {
		count++
		r := practiceRequest{Workspace: "ws", Operation: fmt.Sprint("op", count), Action: action, ID: id, LastStep: step, Value: value}
		if action == "start" {
			r.Topic = "fields"
		}
		raw, _ := json.Marshal(r)
		response, err := s.practiceCommand(tc, raw)
		require.NoError(t, err)
		return response
	}
	graph := func(r graphRequest, fail bool) map[string]any {
		if r.Workspace == "" {
			r.Workspace = "ws"
		}
		r.Domain = true
		r.Focus = "base:compose"
		raw, _ := json.Marshal(r)
		out, err := s.graphCommand(tc, raw)
		if fail {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		return out
	}
	plan := func(m map[string]any) *learning.LessonPlan { return m["lesson"].(*learning.LessonPlan) }
	empty := graph(graphRequest{}, false)
	start := practice("start", "", "", "")["practice"].(learning.View)
	id := start.Task.ID
	answer := fmt.Sprint(strings.Count(start.Task.Context, "，") + 1)
	solved := practice("submit", id, "", answer)["practice"].(learning.View)
	step := solved.Steps[0].ID
	local := practice("lesson", id, step, "")
	require.Equal(t, "vary", plan(local).Action)
	require.Equal(t, empty["seq"], local["seq"])
	require.Equal(t, plan(empty), plan(graph(graphRequest{}, false)))
	practice("save", id, step, "")
	review := graph(graphRequest{PracticeRef: id}, false)
	require.Equal(t, id, review["candidate"].(*graphSource).Ref)
	require.Equal(t, plan(empty), plan(review))
	graph(graphRequest{Workspace: "elsewhere", PracticeRef: id}, true)
	link := &learning.KnowledgeChange{ID: "link", Action: "note", Note: &learning.KnowledgeNote{ID: "link", Point: "base:fields", Kind: "practice", Ref: id, Reuse: true, Explain: true}}
	graph(graphRequest{Confirmed: true, Change: link}, true)
	link.Note.Explain = false
	linked := graph(graphRequest{Confirmed: true, Change: link}, false)
	require.Equal(t, plan(empty), plan(linked))
	allow := true
	grant := &learning.KnowledgeChange{ID: "link", Action: "explain", Allow: &allow}
	graph(graphRequest{Confirmed: true, Change: grant, Revision: linked["revision"].(uint64)}, true)
	permitted := graph(graphRequest{Confirmed: true, Change: grant, Revision: linked["revision"].(uint64), ReviewedAt: linked["seq"].(uint64)}, false)
	require.Equal(t, "expand", plan(permitted).Action)
	require.Equal(t, "axes", plan(permitted).Focus)
	require.Equal(t, plan(permitted), plan(graph(graphRequest{}, false)))
	require.Equal(t, plan(empty), plan(graph(graphRequest{Workspace: "elsewhere"}, false)))
	seq := permitted["revision"].(uint64)
	allow = false
	off := graph(graphRequest{Confirmed: true, Change: grant, Revision: seq}, false)
	require.Equal(t, plan(empty), plan(off))
	require.True(t, off["graph"].(*learning.KnowledgeGraph).Notes["link"].Reuse)
	allow = true
	stale := graphRequest{Confirmed: true, Change: grant, Revision: off["revision"].(uint64), ReviewedAt: off["seq"].(uint64)}
	practice("correct", id, "", "")
	graph(stale, true)
	stale.ReviewedAt = graph(graphRequest{}, false)["seq"].(uint64)
	corrected := graph(stale, false)
	require.Equal(t, "assisted", plan(corrected).Steps[0].State)
	require.Equal(t, "probe", plan(practice("lesson", id, step, "")).Action)
	restore := graphRequest{Restore: &seq, Revision: corrected["revision"].(uint64), Preview: true}
	require.Equal(t, plan(empty), plan(graph(restore, false)))
	restore.Preview = false
	restore.Confirmed = true
	restored := graph(restore, false)
	require.Equal(t, plan(empty), plan(restored))
	require.False(t, restored["graph"].(*learning.KnowledgeGraph).Notes["link"].Explain)
	regrant := graph(graphRequest{Confirmed: true, Change: grant, Revision: restored["revision"].(uint64), ReviewedAt: restored["seq"].(uint64)}, false)
	require.Equal(t, plan(corrected), plan(regrant))
	practice("withdraw", id, "", "")
	after := graph(graphRequest{}, false)
	require.Equal(t, plan(empty), plan(after))
	require.Empty(t, after["graph"].(*learning.KnowledgeGraph).Notes)
	require.Equal(t, after["seq"], graph(graphRequest{}, false)["seq"])
	graph(graphRequest{PracticeRef: id}, true)
}
