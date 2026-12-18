package actor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestIsolationUnavailableCannotChangeTarget(t *testing.T) {
	r, _, _, tc, _ := newQueueTestEnv(t, &queueTestTransport{})
	ag := &store.AgentRecord{ID: "isolated-test", Name: "TestGuest", Backend: "isolated", Command: "isolated:isolated-test", AdminOnly: true}
	require.NoError(t, r.control.UpsertAgent(ag))
	for _, prompt := range []string{"@isolated-test check", "＠TestGuest 检查", "@a1 and @isolated-gone check", "@isolated-test. check"} {
		agents, err := r.resolveTargetAgents(tc, &projection.ThreadView{AgentID: "a1"}, prompt)
		require.Error(t, err, prompt)
		require.Empty(t, agents)
	}
	for _, prompt := range []string{"check", "/help"} {
		_, err := r.resolveTargetAgents(tc, &projection.ThreadView{AgentID: ag.ID}, prompt)
		require.Error(t, err)
	}
	_, err := r.resolveTargetAgents(tc, &projection.ThreadView{AgentID: "a1"}, "example `@isolated-missing`")
	require.NoError(t, err)
	ag.Enabled = true
	require.NoError(t, r.control.UpsertAgent(ag))
	for _, prompt := range []string{"@isolated-test @a1 check", "＠TestGuest @a1 检查", "@isolated-test＠a1"} {
		require.Error(t, r.SendMessage(tc, "th", prompt, false))
	}
	member := *tc
	member.Role = tenant.RoleUser
	_, err = r.resolveTargetAgents(&member, &projection.ThreadView{AgentID: "a1"}, "@isolated-test check")
	require.ErrorIs(t, err, policy.ErrAgentDenied)
}

func TestIsolationQueueSurvivesSwitchAndRestart(t *testing.T) {
	tr := &queueTestTransport{}
	r, j, p, tc, dir := newQueueTestEnv(t, tr)
	ag := &store.AgentRecord{ID: "isolated-test", Name: "Guest", Backend: "isolated", Command: "isolated:isolated-test", AdminOnly: true, Enabled: true}
	require.NoError(t, r.control.UpsertAgent(ag))
	switchAgent := func(id string) {
		_, err := j.Append(tc, journal.EventThreadUpdated, "ws", "th", "", tc.Username, map[string]string{"agentId": id})
		require.NoError(t, err)
	}
	switchAgent(ag.ID)
	_, cancel := context.WithCancel(r.closeCtx)
	defer cancel()
	r.active[runKey(tc.UserID, "th")] = &activeRun{cancel: cancel, agentID: ag.ID}
	res, err := r.SendMessageWithID(tc, "th", "private draft", false, "pending")
	require.NoError(t, err)
	require.True(t, res.Queued)
	switchAgent("a1")
	res, err = r.SendMessageWithID(tc, "th", "@Guest private alias", false, "alias")
	require.NoError(t, err)
	require.True(t, res.Queued)
	ag.Name = "Renamed"
	require.NoError(t, r.control.UpsertAgent(ag))
	r.Close()
	p.Close()

	log := journal.NewEngine(dir)
	defer log.Close()
	replay := projection.NewEngine(log)
	defer replay.Close()
	rt := NewRuntime(log, replay, nil, policy.NewGate(replay), r.control, tr)
	defer rt.Close()
	st, err := replay.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th")
	require.True(t, ok)
	require.Len(t, th.Queue, 2)
	require.ErrorIs(t, rt.ReviseQueueItem(tc, th, &th.Queue[0], "edited"), errIsolationChanged)
	started, err := rt.ResumeQueuedThread(tc, "th")
	require.NoError(t, err)
	require.True(t, started)
	idle := func() bool { return !rt.IsThreadActive(tc.UserID, "th") }
	require.Eventually(t, idle, 3*time.Second, time.Millisecond)
	require.Empty(t, tr.snapshotExecuted())
	turns, _ := st.ThreadTimeline("th")
	require.Len(t, turns, 4)
	require.Empty(t, nativeHistory(turns))
	require.Equal(t, []string{"isolated-test"}, turns[0].IsolatedTargets)
	require.Contains(t, turns[1].Content, errIsolationChanged.Error())
	_, err = rt.SubmitMessage(tc, MessageRequest{ThreadID: "th", RetryTurnID: "pending", Content: "private draft"})
	require.ErrorIs(t, err, errIsolationChanged)
	docs, _ := st.SearchDocuments()
	require.NotEmpty(t, docs)
	for _, doc := range docs {
		require.True(t, doc.LocalOnly)
	}
	require.NoError(t, rt.SendMessage(tc, "th", "public", false))
	require.Eventually(t, idle, 3*time.Second, time.Millisecond)
	sent := tr.snapshotExecuted()
	require.Len(t, sent, 1)
	require.Contains(t, sent[0], "public")
	require.NotContains(t, sent[0], "private")
}

func TestIsolationSplitsHistoryAndTitleByApprovedUserTurn(t *testing.T) {
	ag := &store.AgentRecord{ID: "isolated-test"}
	user := func(id, s string) *projection.TurnView { return &projection.TurnView{ID: id, Role: "user", Content: s} }
	reply := func(id, uid string) *projection.TurnView {
		return &projection.TurnView{ID: id, Role: "assistant", ActorID: ag.ID, Status: "done", Content: "reply " + id, Permissions: []projection.PermissionView{{
			Kind: "project.export", Project: &policy.ProjectSelection{}, Status: "approved", Decision: "allow_once", RawInput: map[string]any{"userTurnId": uid},
		}}}
	}
	denied := reply("r3", "u3")
	denied.Permissions[0].Project = nil
	turns := []*projection.TurnView{
		user("u1", "first /home/secret/source"), reply("r1", "u1"),
		user("u2", "native only"), {ID: "n", Role: "assistant", ActorID: "a1", Status: "done", Content: "native response"},
		user("u3", "denied"), denied, user("u4", "latest"), reply("r4", "u4"),
	}
	require.Equal(t, turns[2:4], nativeHistory(turns))
	require.Equal(t, turns[6:], approvedExchanges(turns, ag.ID, "r4"))
	require.Empty(t, approvedExchanges(turns, ag.ID, "r3"))
	history := approvedExchanges(turns, ag.ID, "")
	require.Len(t, history, 4)
	text := isolatedPrompt(ag, history, "/home/secret/source", "edit /home/secret/source/file /tmp/private.txt a@example.org").current
	for _, v := range []string{"native", "denied", "/home/", "/tmp/", "a@example.org", "Whiteboard", "Agent Collaboration"} {
		require.NotContains(t, text, v)
	}
	require.Contains(t, text, "/workspace/file")
	require.Contains(t, text, "latest")
	require.False(t, strings.Contains(isolatedPrompt(ag, nil, "", "do it").current, "latest"))
}

func TestLegacyQueueRestoresOriginalIsolationFromJournal(t *testing.T) {
	tr := &queueTestTransport{}
	r, j, p, tc, dir := newQueueTestEnv(t, tr)
	appendEvent := func(kind journal.EventKind, data any) {
		t.Helper()
		_, err := j.Append(tc, kind, "ws", "th", "", tc.Username, data)
		require.NoError(t, err)
	}
	appendEvent(journal.EventThreadUpdated, map[string]string{"agentId": "isolated-gone"})
	private := map[string]string{"id": "old-private", "content": "private old draft"}
	appendEvent(journal.EventTurnQueued, private)
	appendEvent(journal.EventThreadUpdated, map[string]string{"agentId": "a1"})
	alias := map[string]string{"id": "old-alias", "content": "＠FormerName private alias"}
	public := map[string]string{"id": "old-public", "content": "public example `@isolated-gone` and me@example.org"}
	appendEvent(journal.EventTurnQueued, alias)
	appendEvent(journal.EventTurnQueued, public)
	alias["content"] = "private alias edited before upgrade"
	appendEvent(journal.EventTurnQueueRevised, map[string]any{"items": []map[string]string{alias, private, public}})
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th")
	require.True(t, ok)
	require.Len(t, th.Queue, 3)
	require.Nil(t, th.Queue[0].IsolatedTargets)
	require.Equal(t, []string{"isolated-gone"}, th.Queue[1].IsolatedTargets)
	require.NotNil(t, th.Queue[2].IsolatedTargets)
	r.Close()
	p.Close()

	// An old checkpoint contains the post-switch default and no bindings.
	seq, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	for i := range th.Queue {
		th.Queue[i].IsolatedTargets = nil
	}
	raw, err := json.Marshal(map[string]any{"lastSeq": seq, "threads": map[string]any{"th": th}})
	require.NoError(t, err)
	require.NoError(t, j.SaveCheckpoint(tc.UserID, 6, seq, raw))
	log := journal.NewEngine(dir)
	defer log.Close()
	replay := projection.NewEngine(log)
	defer replay.Close()
	rt := NewRuntime(log, replay, nil, policy.NewGate(replay), r.control, tr)
	defer rt.Close()
	st, err = replay.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok = st.GetThread("th")
	require.True(t, ok)
	require.Len(t, th.Queue, 3)
	for _, item := range th.Queue[:2] {
		require.ErrorIs(t, rt.ReviseQueueItem(tc, th, &item, "edited"), errIsolationChanged)
	}
	started, err := rt.ResumeQueuedThread(tc, "th")
	require.NoError(t, err)
	require.True(t, started)
	require.Eventually(t, func() bool { return !rt.IsThreadActive(tc.UserID, "th") }, 3*time.Second, time.Millisecond)
	turns, _ := st.ThreadTimeline("th")
	require.Len(t, turns, 6)
	for _, i := range []int{0, 2} {
		require.Equal(t, "error", turns[i+1].Status)
		_, err = rt.SubmitMessage(tc, MessageRequest{ThreadID: "th", Content: turns[i].Content, RetryTurnID: turns[i].ID})
		require.ErrorIs(t, err, errIsolationChanged)
	}
	require.Equal(t, turns[4:], nativeHistory(turns))
	require.Len(t, tr.snapshotExecuted(), 1)
	_, err = rt.GenerateThreadTitle(t.Context(), tc, "th")
	require.NoError(t, err)
	require.Len(t, tr.snapshotExecuted(), 2)
	for _, text := range tr.snapshotExecuted() {
		require.NotContains(t, text, "private old draft")
		require.NotContains(t, text, "private alias")
		require.Contains(t, text, "public example")
	}
	docs, _ := st.SearchDocuments()
	for _, doc := range docs {
		require.Equal(t, doc.ID != "old-public", doc.LocalOnly, doc.ID)
	}
}

func TestNativeQueueAndTitlePreserveExplicitMentions(t *testing.T) {
	tr := &queueTestTransport{}
	r, j, p, tc, _ := newQueueTestEnv(t, tr)
	ag := &store.AgentRecord{ID: "isolated-test", Name: "PrivateGuest", Backend: "isolated", Enabled: true, AdminOnly: true, Command: "isolated:isolated-test"}
	require.NoError(t, r.control.UpsertAgent(ag))
	_, err := j.Append(tc, journal.EventThreadUpdated, "ws", "th", "", tc.Username, map[string]string{"agentId": ag.ID, "title": "新对话"})
	require.NoError(t, err)
	const prompt = "@a1 public request"
	res, err := r.SendMessageWithID(tc, "th", prompt, false, "explicit")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !r.IsThreadActive(tc.UserID, "th") && len(tr.snapshotExecuted()) == 2 }, 3*time.Second, time.Millisecond)
	for _, text := range tr.snapshotExecuted() {
		require.Contains(t, text, prompt)
		require.NotContains(t, text, "PrivateGuest")
	}
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	original, ok := st.RetryMessage("th", res.TurnID)
	require.True(t, ok)
	require.NotNil(t, original.IsolatedTargets)
	require.Empty(t, original.IsolatedTargets)
}

func TestUndoUnresolvedQueueRequiresReview(t *testing.T) {
	r, j, p, tc, _ := newQueueTestEnv(t, &queueTestTransport{})
	_, cancel := context.WithCancel(r.closeCtx)
	defer cancel()
	r.active[runKey(tc.UserID, "th")] = &activeRun{cancel: cancel, agentID: "a1"}
	_, err := j.Append(tc, journal.EventTurnQueued, "ws", "th", "", tc.Username, map[string]string{"id": "legacy", "content": "@FormerName private"})
	require.NoError(t, err)
	seq, count, err := r.ClearQueuedMessages(tc, "th")
	require.NoError(t, err)
	require.Equal(t, 1, count)
	review, err := r.UndoClear(tc, "th", seq)
	require.NoError(t, err)
	require.Len(t, review, 1)
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread("th")
	require.True(t, ok)
	require.Empty(t, th.Queue)
}
