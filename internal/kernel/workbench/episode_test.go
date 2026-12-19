package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
)

func TestEpisodeRealEditAndDelayedReplay(t *testing.T) {
	s, tc := teachingService(t)
	s.workspace = workspace.NewManager(s.policy, nil)
	now := time.Now().UTC()
	s.practiceClock = func() time.Time { return now }
	for _, id := range []string{"source", "board"} {
		_, err := s.journal.Append(tc, journal.EventThreadCreated, "ws", id, "", "", map[string]string{"kind": "direct", "agentId": "tutor"})
		require.NoError(t, err)
	}
	request := func(p episodeRequest) (map[string]any, error) {
		if p.Workspace == "" {
			p.Workspace = "ws"
		}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		return s.Dispatch(t.Context(), tc, "learn.episode", raw)
	}
	call := func(p episodeRequest) map[string]any {
		res, err := request(p)
		require.NoError(t, err)
		return res
	}
	history := func() []learning.EpisodeView {
		return call(episodeRequest{Action: "history"})["history"].([]learning.EpisodeView)
	}
	metrics := func() learning.EpisodeMetrics {
		return call(episodeRequest{Action: "metrics"})["metrics"].(learning.EpisodeMetrics)
	}
	const path = "model.py"
	const topic = "张量轴序"
	const initial = "shape = (4, 4, 5)\n"
	require.NoError(t, os.WriteFile(filepath.Join(tc.WorkspaceRoot, path), []byte(initial), 0600))
	ver := tenant.FileVersion([]byte(initial))
	start := call(episodeRequest{Action: "start", Origin: learning.TaskAnchor{ThreadID: "source", Path: "paper.pdf", Line: 6}, Board: "board"})
	e := start["episode"].(learning.EpisodeView)
	exchange := func(id, content string) {
		for _, turn := range []struct {
			kind      journal.EventKind
			id, actor string
			data      any
		}{
			{journal.EventTurnUserMessage, "user-" + id, "user", map[string]string{"content": content}},
			{journal.EventTurnStarted, id, "tutor", map[string]string{}},
			{journal.EventTurnTextDelta, id, "tutor", journal.TextDelta{Text: "请指出设备数的位置。"}},
			{journal.EventTurnCompleted, id, "tutor", map[string]string{"status": "done"}},
		} {
			_, err := s.journal.Append(tc, turn.kind, "ws", "board", turn.id, turn.actor, turn.data)
			require.NoError(t, err)
		}
	}
	exchange("first", "# 白板教学回答格式（严格遵守）\n当前选段")
	step := call(episodeRequest{Action: "propose", ID: e.ID, Revision: e.Revision, Intent: "derive"})
	require.Equal(t, "guide", step["decision"].(learning.Guidance).Action)
	require.Contains(t, step["prompt"], "先不要给答案")
	exchange("second", "【学习者继续追问】\n"+step["prompt"].(string)+"\n\n严格只输出 NDJSON 行。")
	e = step["episode"].(learning.EpisodeView)
	_, err := request(episodeRequest{Action: "resume", Workspace: "elsewhere", ID: e.ID, Revision: e.Revision})
	require.ErrorIs(t, err, policy.ErrNotFound)
	e = call(episodeRequest{Action: "resume", ID: e.ID, Revision: e.Revision, Topic: topic, Reply: "second"})["episode"].(learning.EpisodeView)
	require.Equal(t, "guide", e.Method)
	bind := func(axis string, size int) {
		e = call(episodeRequest{Action: "bind", ID: e.ID, Revision: e.Revision,
			Target: learning.TaskAnchor{Path: path, Version: ver, Line: 1},
			Rule:   &learning.AxisChange{Order: []string{"channels", "devices", "samples"}, Axis: axis, Size: size}})["episode"].(learning.EpisodeView)
	}
	edit := func(next string) {
		raw, _ := json.Marshal(map[string]string{"workspaceId": "ws", "path": path, "content": next, "version": ver, "episodeId": e.ID})
		res, err := s.Dispatch(t.Context(), tc, "workspace.file.write", raw)
		require.NoError(t, err)
		ver = res["version"].(string)
		e = *res["episode"].(*learning.EpisodeView)
	}
	save := func() {
		p := episodeRequest{Action: "save", ID: e.ID, Revision: e.Revision, Report: "self", Topic: topic}
		require.Equal(t, call(p)["seq"], call(p)["seq"])
	}
	bind("devices", 6)
	edit("shape = (4, 6, 5)\n")
	require.Equal(t, "match", e.First.Result)
	require.Empty(t, history())
	require.Zero(t, metrics())
	_, err = request(episodeRequest{Action: "save", ID: e.ID, Revision: e.Revision - 1, Report: "self", Topic: topic})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	save()
	parent := e.ID
	now = now.Add(25 * time.Hour)
	s.episodes = [32]episodeBucket{}
	require.Equal(t, "unaided", history()[0].Attribution)
	next := episodeRequest{Action: "start", Previous: parent, Origin: learning.TaskAnchor{ThreadID: "source"}}
	result := call(next)
	require.Equal(t, "review", result["decision"].(learning.Guidance).Action)
	e = result["episode"].(learning.EpisodeView)
	bind("samples", 9)
	edit("shape = (4, 6, 9)\n")
	save()
	require.True(t, history()[0].DelayedChange)
	graph := func(r graphRequest) map[string]any {
		r.Workspace = "ws"
		raw, err := json.Marshal(r)
		require.NoError(t, err)
		result, err := s.graphCommand(tc, raw)
		require.NoError(t, err)
		return result
	}
	require.Empty(t, graph(graphRequest{})["graph"].(*learning.KnowledgeGraph).Notes)
	require.Len(t, graph(graphRequest{Materials: true})["materials"], 2)
	episodeLink := func(id, ref string) learning.KnowledgeChange {
		return learning.KnowledgeChange{Action: "note", ID: id, Note: &learning.KnowledgeNote{ID: id, Ref: ref, Point: "base:axes", Kind: "episode"}}
	}
	graph(graphRequest{Confirmed: true, Changes: []learning.KnowledgeChange{episodeLink("firstTask", parent), episodeLink("secondTask", e.ID)}})
	notes := func() map[string]learning.KnowledgeNote {
		return graph(graphRequest{})["graph"].(*learning.KnowledgeGraph).Notes
	}
	require.Equal(t, "unaided", notes()["secondTask"].Result)
	want := learning.EpisodeMetrics{
		Saved: 2, First: learning.EditCounts{Total: 2, Unaided: 2},
		Delayed: learning.EditCounts{Total: 1, Unaided: 1}, Pending: 1,
	}
	require.Equal(t, want, metrics())
	require.Zero(t, call(episodeRequest{Action: "metrics", Workspace: "elsewhere"})["metrics"])
	other := &tenant.Context{UserID: 2, Role: tenant.RoleAdmin, WorkspaceRoot: tc.WorkspaceRoot}
	_, err = s.journal.Append(other, journal.EventWorkspaceRegistered, "ws", "", "", "", map[string]string{"id": "ws", "path": tc.WorkspaceRoot})
	require.NoError(t, err)
	raw := json.RawMessage(`{"workspaceId":"ws","action":"metrics"}`)
	separate, err := s.Dispatch(t.Context(), other, "learn.episode", raw)
	require.NoError(t, err)
	require.Zero(t, separate["metrics"])
	s.episodes = [32]episodeBucket{}
	require.Equal(t, want, metrics())
	compare := episodeRequest{Action: "compare", ID: parent}
	require.Equal(t, []learning.Comparison{{Method: "guide", Trials: 1, Independent: 1}}, call(compare)["comparisons"])
	item := agenda.Item{ID: "review", Source: &agenda.Source{Kind: "learn", WorkspaceID: "ws", Ref: "episode/v1/" + parent}}
	_, err = s.journal.Append(tc, journal.EventAgendaItemSaved, "", "", "", "", agenda.Fact{Item: &item})
	require.NoError(t, err)
	review := episodeRequest{Action: "review", SourceID: parent, AgendaID: item.ID}
	require.Equal(t, "none", call(review)["history"].([]learning.EpisodeView)[0].Next.Action)
	call(episodeRequest{Action: "correct", ID: e.ID})
	require.False(t, history()[0].DelayedChange)
	require.Equal(t, learning.EditCounts{Total: 1, Assisted: 1}, metrics().Delayed)
	require.Empty(t, call(compare)["comparisons"])
	require.Equal(t, "guide", call(review)["history"].([]learning.EpisodeView)[0].Next.Action)
	require.Equal(t, "assisted", history()[0].Attribution)
	require.Equal(t, "assisted", notes()["secondTask"].Result)
	call(episodeRequest{Action: "withdraw", ID: parent})
	require.NotContains(t, notes(), "firstTask")
	require.Len(t, history(), 1)
	require.Empty(t, history()[0].Previous)
	require.Zero(t, metrics().Delayed)
	require.Equal(t, 1, metrics().Saved)
	_, err = request(review)
	require.ErrorIs(t, err, policy.ErrNotFound)
	_, err = request(next)
	require.ErrorIs(t, err, policy.ErrNotFound)
	next.Previous = e.ID
	e = call(next)["episode"].(learning.EpisodeView)
	bind("channels", 8)
	_, err = s.journal.Append(tc, journal.EventTurnTextDelta, "ws", "source", "turn", "agent", journal.TextDelta{Text: "help"})
	require.NoError(t, err)
	edit("shape = (4, 8, 9)\n")
	edit("shape = (8, 6, 9)\n")
	require.Equal(t, "mismatch", e.First.Result)
	save()
	require.Equal(t, "unknown", history()[0].Attribution)
}

func TestEpisodeRetellNeedsVisibleReplyAndSeparateConsent(t *testing.T) {
	s, tc := teachingService(t)
	appendTurn := func(kind journal.EventKind, id string, payload any) {
		_, err := s.journal.Append(tc, kind, "ws", "board", id, "agent", payload)
		require.NoError(t, err)
	}
	appendTurn(journal.EventThreadCreated, "", map[string]string{"kind": "direct", "agentId": "agent"})
	call := func(p episodeRequest) map[string]any {
		p.Workspace = "ws"
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		result, err := s.Dispatch(t.Context(), tc, "learn.episode", raw)
		require.NoError(t, err)
		return result
	}
	for _, test := range []struct {
		id          string
		keep, stale bool
	}{{"one", true, false}, {"two", false, false}, {"three", false, true}} {
		e := call(episodeRequest{Action: "start", Origin: learning.TaskAnchor{Path: "paper.md"}, Board: "board"})["episode"].(learning.EpisodeView)
		appendTurn(journal.EventTurnUserMessage, "q"+test.id, map[string]string{"content": "【学习者凭记忆的复述】我的私有草稿"})
		appendTurn(journal.EventTurnStarted, test.id, map[string]string{})
		appendTurn(journal.EventTurnTextDelta, test.id, journal.TextDelta{Text: `{"t":"text","md":"可能把取值当成了位置。","probe":"两栏填同一个值时呢？","related":"字段数量"}`})
		appendTurn(journal.EventTurnCompleted, test.id, map[string]string{"status": "done"})
		reply := test.id
		if test.stale {
			reply = "one"
		}
		e = call(episodeRequest{Action: "resume", ID: e.ID, Revision: e.Revision, Reply: reply})["episode"].(learning.EpisodeView)
		if test.stale {
			require.Nil(t, e.Hypothesis)
		} else {
			require.NotNil(t, e.Hypothesis)
			require.Equal(t, "q"+test.id, e.Hypothesis.Source)
		}
		call(episodeRequest{Action: "save", ID: e.ID, Revision: e.Revision, Topic: "轴", Report: "self", IncludeHypothesis: test.keep})
		saved := call(episodeRequest{Action: "history"})["history"].([]learning.EpisodeView)[0]
		require.Equal(t, "unknown", saved.Attribution)
		require.Equal(t, test.keep, saved.Hypothesis != nil)
		data, _ := json.Marshal(saved)
		require.NotContains(t, string(data), "我的私有草稿")
	}
}
