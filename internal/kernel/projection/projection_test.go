package projection_test

import (
	"compress/gzip"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/pkg/askquestion"
)

func TestProjection_CrashRecoveryClearsOrphanedRunningTurn(t *testing.T) {
	dir := t.TempDir()
	j1 := journal.NewEngine(dir)
	_, err := j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-1", "", "u", projection.ThreadView{
		ID: "th-1", WorkspaceID: "ws-1", Title: "T", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)
	_, err = j1.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-1", "turn-orphan", "a1", map[string]string{"actorName": "A1"})
	require.NoError(t, err)
	require.NoError(t, j1.Close())

	// Simulate server restart with a brand new journal + projection engine.
	j2 := journal.NewEngine(dir)
	defer j2.Close()
	p2 := projection.NewEngine(j2)
	defer p2.Close()

	st, err := p2.StateFor(1)
	require.NoError(t, err)

	th, ok := st.GetThread("th-1")
	require.True(t, ok)
	require.False(t, th.Running, "crash recovery must clear stuck running=true thread")

	turns, _ := st.ThreadTimeline("th-1")
	require.Len(t, turns, 1)
	require.Equal(t, "cancelled", turns[0].Status)
	require.Contains(t, turns[0].Content, "interrupted by server restart")
}

func TestProjection_UnknownLegacyCostsAndTokenUsage(t *testing.T) {
	engine := journal.NewEngine(t.TempDir())
	defer engine.Close()
	projector := projection.NewEngine(engine)
	defer projector.Close()

	appendUsage := func(payload map[string]any) {
		t.Helper()
		_, err := engine.AppendForUser(1, journal.EventUsageRecorded, "ws", "thread", "", "agent", payload)
		require.NoError(t, err)
	}
	appendUsage(map[string]any{"costUsd": 25.0, "inputTokens": 11, "outputTokens": 3})
	appendUsage(map[string]any{"costUsd": 10.0, "costSource": projection.CostUnavailable})
	appendUsage(map[string]any{"costUsd": 0.25, "costSource": projection.CostEstimated, "inputTokens": 10, "outputTokens": 4, "tokensReported": true})

	state, err := projector.StateFor(1)
	require.NoError(t, err)
	usage := state.Bootstrap().Usage
	require.InDelta(t, 0.25, usage.CostTotalUSD, 1e-10)
	require.EqualValues(t, 28, usage.TokensTotal)
	require.EqualValues(t, 1, usage.UnknownTokenTurns)
	require.EqualValues(t, 2, usage.UnpricedTurns)
	recent := state.Bootstrap().RecentUsage
	require.Equal(t, projection.CostUnavailable, recent[0].CostSource)
	require.Zero(t, recent[0].CostUSD)
	require.Equal(t, projection.CostUnavailable, recent[1].CostSource)
	require.False(t, recent[1].TokensReported)
}

func TestRecoveryCanRetryAfterJournalWriteFailure(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	_, err := j.AppendForUser(1, journal.EventTurnStarted, "ws", "th", "orphan", "agent", nil)
	require.NoError(t, err)
	db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER block_recovery BEFORE INSERT ON events
 BEGIN SELECT RAISE(ABORT,'journal unavailable'); END`)
	require.NoError(t, err)
	p := projection.NewEngine(j)
	defer p.Close()
	_, err = p.StateFor(1)
	require.ErrorContains(t, err, "journal unavailable")
	_, err = db.Exec("DROP TRIGGER block_recovery")
	require.NoError(t, err)
	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th")
	require.Len(t, turns, 1)
	require.Equal(t, "cancelled", turns[0].Status)
}

func TestProjection_GroupPerAgentSessionsAndCheckpointing(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	p := projection.NewEngine(j)

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "grp-1", "", "u", projection.ThreadView{
		ID: "grp-1", WorkspaceID: "ws-1", Title: "Group", Kind: "group", GroupMode: "host",
		GroupHostID: "a1", GroupMembers: []string{"a1", "a2"},
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "grp-1", "", "a1", map[string]any{
		"acpSessions": map[string]string{"a1": "sid-a1"},
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "grp-1", "", "a2", map[string]any{
		"acpSessions": map[string]string{"a2": "sid-a2"},
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("grp-1")
	require.True(t, ok)
	require.Equal(t, "sid-a1", th.SessionIDFor("a1"))
	require.Equal(t, "sid-a2", th.SessionIDFor("a2"))

	// Trigger checkpoint interval (100+ events).
	for i := 0; i < 110; i++ {
		_, err = j.AppendForUser(1, journal.EventTurnQueued, "ws-1", "grp-1", "", "u", map[string]string{"id": "q", "content": "hi"})
		require.NoError(t, err)
	}
	p.Close()

	cpSeq, _, found, err := j.LoadCheckpoint(1, 10)
	require.NoError(t, err)
	require.True(t, found)
	require.GreaterOrEqual(t, cpSeq, uint64(100))
	require.NoError(t, j.Close())
}

func TestProjection_DerivesAskCardsFromNativeToolAndSkipsResumedDuplicate(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-ask", "", "u", projection.ThreadView{
		ID: "th-ask", WorkspaceID: "ws-1", Title: "Ask", Kind: "direct", AgentID: "antigravity",
	})
	require.NoError(t, err)

	rawInput := map[string]any{
		"questions": []any{
			map[string]any{
				"question":        "发完语音后，你最希望手表怎么接收 Agent 的回复？",
				"is_multi_select": false,
				"options":         []any{"(Recommended) 发射即睡", "平衡快返"},
			},
			map[string]any{
				"question":        "通信链路保留哪一条？",
				"is_multi_select": true,
				"options":         []any{"BLE 走手机中继", "纯 Wi-Fi"},
			},
		},
	}

	// Turn 1: Antigravity emits Run ask_question (in_progress -> pending) and finishes with askCards=nil.
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-ask", "turn-1", "antigravity", map[string]string{"actorName": "Antigravity"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "turn-1", "antigravity", map[string]any{
		"toolCallId": "call_ask_1", "title": "Run ask_question", "kind": "other", "status": "in_progress", "rawInput": rawInput,
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "turn-1", "antigravity", map[string]any{
		"toolCallId": "call_ask_1", "title": "Run ask_question", "kind": "other", "status": "pending", "rawInput": rawInput,
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-ask", "turn-1", "antigravity", map[string]any{"status": "done"})
	require.NoError(t, err)

	// User answers, then Turn 2 receives the completion echo of call_ask_1.
	_, err = j.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-ask", "turn-u", "u", map[string]string{"content": "1 1"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-ask", "turn-2", "antigravity", map[string]string{"actorName": "Antigravity"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "turn-2", "antigravity", map[string]any{
		"toolCallId": "call_ask_1", "title": "Run ask_question", "kind": "other", "status": "completed", "rawInput": rawInput,
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-ask", "turn-2", "antigravity", map[string]any{"status": "done"})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th-ask")
	require.Len(t, turns, 3)

	items, ok := turns[0].AskCards.([]askquestion.Item)
	require.True(t, ok, "turn 1 should derive AskCards from Run ask_question tool")
	require.Len(t, items, 2)
	require.False(t, items[0].MultiSelect)
	require.True(t, items[1].MultiSelect)
	require.Len(t, items[0].Options, 2)

	require.Nil(t, turns[2].AskCards, "follow-up turn re-emitting completed ask_question toolCallId must not duplicate AskCards")
}

func TestProjection_SwitchDirectAgentResetsACPSession(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-1", "", "u", projection.ThreadView{
		ID: "th-1", WorkspaceID: "ws-1", Title: "Direct", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-1", "", "codex", map[string]any{
		"acpSessionId": "sid-codex",
	})
	require.NoError(t, err)

	// Changing model or title without changing agentId preserves ACPSessionID.
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-1", "", "u", map[string]any{
		"model": "gpt-5", "title": "Renamed",
	})
	require.NoError(t, err)
	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-1")
	require.True(t, ok)
	require.Equal(t, "sid-codex", th.ACPSessionID)

	// Switching agentId to antigravity clears active ACPSessionID while preserving codex's session.
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-1", "", "u", map[string]any{
		"agentId": "antigravity",
	})
	require.NoError(t, err)
	th, ok = st.GetThread("th-1")
	require.True(t, ok)
	require.Equal(t, "antigravity", th.AgentID)
	require.Equal(t, "", th.ACPSessionID)
	require.Equal(t, "sid-codex", th.SessionIDFor("codex"))

	// Switching back to codex restores sid-codex; switching workspaceId clears all sessions.
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-1", "", "u", map[string]any{
		"agentId": "codex",
	})
	require.NoError(t, err)
	th, _ = st.GetThread("th-1")
	require.Equal(t, "sid-codex", th.ACPSessionID)

	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-1", "", "u", map[string]any{
		"workspaceId": "ws-2",
	})
	require.NoError(t, err)
	th, _ = st.GetThread("th-1")
	require.Equal(t, "", th.ACPSessionID)
	require.Equal(t, "", th.SessionIDFor("codex"))
}

func TestProjection_ContextSurvivesCancellation(t *testing.T) {
	engine := journal.NewEngine(t.TempDir())
	defer engine.Close()
	appendEvent := func(kind journal.EventKind, payload any) {
		_, err := engine.AppendForUser(1, kind, "ws", "thread", "reply", "agent", payload)
		require.NoError(t, err)
	}
	appendEvent(journal.EventThreadCreated, projection.ThreadView{ID: "thread", WorkspaceID: "ws", AgentID: "agent"})
	appendEvent(journal.EventTurnStarted, map[string]string{"actorName": "Agent"})
	appendEvent(journal.EventTurnContextUpdated, map[string]int{"contextSize": 10000, "contextUsed": 3500})
	appendEvent(journal.EventTurnCompleted, map[string]string{"status": "cancelled"})
	projector := projection.NewEngine(engine)
	defer projector.Close()
	state, err := projector.StateFor(1)
	require.NoError(t, err)
	turns, _ := state.ThreadTimelineSlim("thread")
	require.Len(t, turns, 1)
	require.Equal(t, "cancelled", turns[0].Status)
	require.EqualValues(t, 10000, turns[0].ContextSize)
	require.EqualValues(t, 3500, turns[0].ContextUsed)
}

func TestProjection_RecordsLastCompletedMetadataOnTurnCompleted(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-2", "th-bg", "", "u", projection.ThreadView{
		ID: "th-bg", WorkspaceID: "ws-2", Title: "BG Task", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-2", "th-bg", "turn-1", "codex", map[string]string{"actorName": "Codex"})
	require.NoError(t, err)
	evDone, err := j.AppendForUser(1, journal.EventTurnCompleted, "ws-2", "th-bg", "turn-1", "codex", map[string]any{"status": "done"})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-bg")
	require.True(t, ok)
	require.False(t, th.Running)
	require.Equal(t, evDone.Seq, th.LastCompletedSeq)
	require.NotNil(t, th.LastCompletedAt)
	require.Equal(t, "done", th.LastCompletedStatus)
}

func TestProjection_ReviewedSeqAndQueuePrioritize(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-q", "", "u", projection.ThreadView{
		ID: "th-q", WorkspaceID: "ws-1", Title: "Queue & Review", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)

	_, err = j.AppendForUser(1, journal.EventTurnQueued, "ws-1", "th-q", "", "u", map[string]string{"id": "q1", "content": "first"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnQueued, "ws-1", "th-q", "", "u", map[string]string{"id": "q2", "content": "second"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnQueued, "ws-1", "th-q", "", "u", map[string]string{"id": "q3", "content": "third"})
	require.NoError(t, err)

	// Prioritize q3 to front of queue
	_, err = j.AppendForUser(1, journal.EventTurnQueuePrioritized, "ws-1", "th-q", "", "u", map[string]string{"id": "q3"})
	require.NoError(t, err)

	// Record monotonic reviewedSeq preserving updatedAt
	st0, err := p.StateFor(1)
	require.NoError(t, err)
	th0, ok := st0.GetThread("th-q")
	require.True(t, ok)
	origUpdated := th0.UpdatedAt

	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-q", "", "u", map[string]any{
		"reviewedSeq":       uint64(42),
		"preserveUpdatedAt": true,
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws-1", "th-q", "", "u", map[string]any{
		"reviewedSeq":       uint64(10),
		"preserveUpdatedAt": true,
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-q")
	require.True(t, ok)
	require.Len(t, th.Queue, 3)
	require.Equal(t, "q3", th.Queue[0].ID)
	require.Equal(t, "q1", th.Queue[1].ID)
	require.Equal(t, "q2", th.Queue[2].ID)
	require.Equal(t, uint64(42), th.ReviewedSeq)
	require.True(t, th.UpdatedAt.Equal(origUpdated))
}

func TestProjection_AnchorSelectorIntentAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventAnchorCreated, "ws-1", "", "", "u", map[string]any{
		"id":         "anc-v4",
		"artifactId": "file:demo.html",
		"kind":       "annotation",
		"status":     "open",
		"intent":     "delete",
		"quote":      "Old CTA",
		"selector":   map[string]any{"kind": "dom", "file": "demo.html", "css": "main > button.cta"},
	})
	require.NoError(t, err)

	_, err = j.AppendForUser(1, journal.EventAnchorUpdated, "ws-1", "", "", "u", map[string]any{
		"id":         "anc-v4",
		"status":     "resolved",
		"snapshotId": "snap-99",
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	anc, ok := st.GetAnchor("anc-v4")
	require.True(t, ok)
	require.Equal(t, "resolved", anc.Status)
	require.Equal(t, "delete", anc.Intent)
	require.Equal(t, "snap-99", anc.SnapshotID)
	require.JSONEq(t, `{"kind":"dom","file":"demo.html","css":"main > button.cta"}`, string(anc.Selector))
}

func TestProjection_ScratchLifecycle(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventScratchCreated, "ws-1", "", "", "u", map[string]any{
		"id":          "sc-1",
		"workspaceId": "ws-1",
		"title":       "灵感一",
		"content":     "把审批自动滑出做成 1.B 动效",
		"sourceKind":  "thread",
		"sourceRef":   "th-1",
	})
	require.NoError(t, err)

	_, err = j.AppendForUser(1, journal.EventScratchUpdated, "ws-1", "", "", "u", map[string]any{
		"id":     "sc-1",
		"status": "promoted",
		"tags":   []string{"v4", "ui"},
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	boot := st.Bootstrap()
	require.Len(t, boot.Scratches, 1)
	require.Equal(t, "promoted", boot.Scratches[0].Status)
	require.Equal(t, []string{"v4", "ui"}, boot.Scratches[0].Tags)

	_, err = j.AppendForUser(1, journal.EventScratchDeleted, "ws-1", "", "", "u", map[string]any{"id": "sc-1"})
	require.NoError(t, err)
	boot = st.Bootstrap()
	require.Empty(t, boot.Scratches)
}

func TestProjection_SlimTimelineAndDetailLookups(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-slim", "", "u", map[string]any{
		"id": "th-slim", "workspaceId": "ws-1", "title": "Slim Test", "kind": "direct",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-slim", "turn-1", "ag", map[string]any{})
	require.NoError(t, err)

	bigThinking := strings.Repeat("深入思考内容", 900)
	_, err = j.AppendForUser(1, journal.EventTurnThoughtDelta, "ws-1", "th-slim", "turn-1", "ag", map[string]any{"text": bigThinking})
	require.NoError(t, err)

	longTitle := "python3 - <<'PY'\n" + strings.Repeat("print('hello world')\n", 30)
	bigOutput := strings.Repeat("line of output\n", 1000)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-slim", "turn-1", "ag", map[string]any{
		"toolCallId": "tc-exec",
		"title":      longTitle,
		"kind":       "execute",
		"status":     "completed",
		"rawInput":   map[string]any{"cmd": longTitle},
		"rawOutput":  bigOutput,
	})
	require.NoError(t, err)

	askInput := map[string]any{"questions": []any{map[string]any{"question": "继续吗？", "options": []any{"是", "否"}}}}
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-slim", "turn-1", "ag", map[string]any{
		"toolCallId": "tc-ask",
		"title":      "ask_question",
		"kind":       "other",
		"status":     "completed",
		"rawInput":   askInput,
		"rawOutput":  "answered",
	})
	require.NoError(t, err)

	manyFiles := make([]string, 35)
	for i := range manyFiles {
		manyFiles[i] = fmt.Sprintf("dir/file_%02d.go", i)
	}
	_, err = j.AppendForUser(1, journal.EventSnapshotCreated, "ws-1", "th-slim", "turn-1", "ag", map[string]any{
		"id": "snap-1", "workspaceId": "ws-1", "threadId": "th-slim", "turnId": "turn-1",
		"beforeOid": "aaa", "afterOid": "bbb", "changedFiles": manyFiles, "label": "big snap",
	})
	require.NoError(t, err)

	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-slim", "turn-1", "ag", map[string]any{"status": "done"})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)

	slimTurns, _ := st.ThreadTimelineSlim("th-slim")
	require.Len(t, slimTurns, 1)
	st1 := slimTurns[0]
	require.True(t, st1.HasThinking)
	require.True(t, st1.ThinkingOmitted)
	require.Empty(t, st1.Thinking)
	require.Len(t, st1.Tools, 2)

	// The read model keeps only bounded context; full tool I/O is fetched from the journal.
	require.Equal(t, "tc-exec", st1.Tools[0].ToolCallID)
	require.True(t, st1.Tools[0].HasDetails)
	require.LessOrEqual(t, len([]rune(st1.Tools[0].Title)), 241)
	require.NotNil(t, st1.Tools[0].ActionContext)
	require.LessOrEqual(t, len(st1.Tools[0].ActionContext.Command), 512)

	// Ask-question cards remain in the projection while raw tool I/O stays in the journal.
	require.Equal(t, "tc-ask", st1.Tools[1].ToolCallID)
	require.True(t, st1.Tools[1].HasDetails)
	items, ok := st1.AskCards.([]askquestion.Item)
	require.True(t, ok)
	require.Len(t, items, 1)
	require.Equal(t, "继续吗？", items[0].Question)

	// Snapshot changedFiles capped on wire while preserving exact total count
	require.NotNil(t, st1.Snapshot)
	require.Equal(t, 35, st1.Snapshot.ChangedFileCount)
	require.Len(t, st1.Snapshot.ChangedFiles, 20)

	boot := st.Bootstrap()
	require.Len(t, boot.Snapshots, 1)
	require.Equal(t, 35, boot.Snapshots[0].ChangedFileCount)
	require.Len(t, boot.Snapshots[0].ChangedFiles, 20)

	// The journal reconstructs detail from ordered updates only when requested.
	payloads, err := j.ToolEvents(1, "th-slim", "turn-1", "tc-exec")
	require.NoError(t, err)
	detail, ok := projection.MergeToolDetails(payloads, "tc-exec")
	require.True(t, ok)
	require.Equal(t, longTitle, detail.Title)
	require.Equal(t, bigOutput, detail.RawOutput)
	require.NotNil(t, detail.RawInput)

	fullThinking, ok := st.GetTurnThinking("th-slim", "turn-1")
	require.True(t, ok)
	require.Equal(t, bigThinking, fullThinking)
}

func TestProjection_ChronologicalTurnBlocksAndPhaseSeparators(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-phases", "", "u", map[string]any{
		"id": "th-phases", "workspaceId": "ws-1", "title": "Phases", "kind": "direct",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"actorName": "Claude"})
	require.NoError(t, err)

	bigThought1 := strings.Repeat("第一轮推理。", 500)
	bigThought2 := strings.Repeat("第二轮推理。", 500)
	_, err = j.AppendForUser(1, journal.EventTurnThoughtDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": bigThought1})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnTextDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": "我先查一下配置文件。"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-1", "title": "read_file config.go", "kind": "read", "status": "in_progress",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-1", "status": "completed",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnThoughtDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": bigThought2})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnTextDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": "发现两处问题，再并行检查日志。"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-2", "title": "grep error.log", "kind": "search", "status": "in_progress",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-3", "title": "read_file reducer.go", "kind": "read", "status": "in_progress",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-2", "status": "completed",
	})
	require.NoError(t, err)
	// Final heading arrives without leading newline; late completion of tc-3 must not split it.
	_, err = j.AppendForUser(1, journal.EventTurnTextDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": "### 结论\n"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{
		"toolCallId": "tc-3", "status": "completed",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnTextDelta, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"text": "问题已定位。"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-phases", "turn-p1", "claude", map[string]any{"status": "done"})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)

	fullTurns, _ := st.ThreadTimeline("th-phases")
	require.Len(t, fullTurns, 1)
	turn := fullTurns[0]
	require.Equal(t, "我先查一下配置文件。\n\n发现两处问题，再并行检查日志。\n\n### 结论\n问题已定位。", turn.Content)
	require.Equal(t, bigThought1+"\n\n"+bigThought2, turn.Thinking)
	require.Len(t, turn.Blocks, 7)
	require.Equal(t, "thought", turn.Blocks[0].Kind)
	require.Equal(t, bigThought1, turn.Blocks[0].Text)
	require.Equal(t, "text", turn.Blocks[1].Kind)
	require.Equal(t, "我先查一下配置文件。", turn.Blocks[1].Text)
	require.Equal(t, "tool_group", turn.Blocks[2].Kind)
	require.Equal(t, []string{"tc-1"}, turn.Blocks[2].ToolCallIDs)
	require.Equal(t, "thought", turn.Blocks[3].Kind)
	require.Equal(t, bigThought2, turn.Blocks[3].Text)
	require.Equal(t, "text", turn.Blocks[4].Kind)
	require.Equal(t, "发现两处问题，再并行检查日志。", turn.Blocks[4].Text)
	require.Equal(t, "tool_group", turn.Blocks[5].Kind)
	require.Equal(t, []string{"tc-2", "tc-3"}, turn.Blocks[5].ToolCallIDs)
	require.Equal(t, "text", turn.Blocks[6].Kind)
	require.Equal(t, "### 结论\n问题已定位。", turn.Blocks[6].Text)

	// Slim timeline omits large thought texts inside blocks too while preserving structure.
	slimTurns, _ := st.ThreadTimelineSlim("th-phases")
	require.Len(t, slimTurns, 1)
	require.True(t, slimTurns[0].ThinkingOmitted)
	require.Empty(t, slimTurns[0].Blocks[0].Text)
	require.True(t, slimTurns[0].Blocks[0].Omitted)
	require.Empty(t, slimTurns[0].Blocks[3].Text)
	require.True(t, slimTurns[0].Blocks[3].Omitted)

	combined, thoughtBlocks, ok := st.GetTurnThinkingDetail("th-phases", "turn-p1")
	require.True(t, ok)
	require.Equal(t, bigThought1+"\n\n"+bigThought2, combined)
	require.Equal(t, []string{bigThought1, bigThought2}, thoughtBlocks)
}

func TestProjection_StreamingAskCardDedupScopedPerActor(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-ask", "", "u", map[string]any{
		"id": "th-ask", "workspaceId": "ws-1", "title": "Ask", "kind": "direct",
	})
	require.NoError(t, err)

	askPayload := map[string]any{
		"toolCallId": "q1",
		"title":      "ask_question",
		"kind":       "ask",
		"status":     "completed",
		"rawInput": map[string]any{
			"questions": []any{map[string]any{"question": "Proceed?", "options": []any{"Yes", "No"}}},
		},
	}

	// Agent A emits ask_question with toolCallId "q1".
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-ask", "t-a1", "agent-a", map[string]any{"actorName": "A"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "t-a1", "agent-a", askPayload)
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-ask", "t-a1", "agent-a", map[string]any{"status": "done"})
	require.NoError(t, err)

	// Agent A re-emits its own prior "q1" in a follow-up turn -> must stay suppressed.
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-ask", "t-a2", "agent-a", map[string]any{"actorName": "A"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "t-a2", "agent-a", askPayload)
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-ask", "t-a2", "agent-a", map[string]any{"status": "done"})
	require.NoError(t, err)

	// Agent B emits a brand-new ask_question that happens to share toolCallId "q1" -> MUST derive live AskCards.
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-ask", "t-b1", "agent-b", map[string]any{"actorName": "B"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-ask", "t-b1", "agent-b", askPayload)
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th-ask")
	require.Len(t, turns, 3)
	require.NotNil(t, turns[0].AskCards)
	require.Nil(t, turns[1].AskCards, "same actor re-emitting prior toolCallId must stay deduplicated")
	require.NotNil(t, turns[2].AskCards, "different actor reusing toolCallId must still derive streaming AskCards")
}

func writeSidecarForTest(t *testing.T, dir string, userID int64, ver uint32, hdrSeq uint64, jsonBody []byte) string {
	t.Helper()
	p := filepath.Join(dir, "tenants", fmt.Sprintf("u%d", userID), "checkpoint.bin")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	f, err := os.Create(p)
	require.NoError(t, err)
	var hdr [16]byte
	copy(hdr[0:4], "CBCP")
	binary.BigEndian.PutUint32(hdr[4:8], ver)
	binary.BigEndian.PutUint64(hdr[8:16], hdrSeq)
	_, err = f.Write(hdr[:])
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	_, err = gz.Write(jsonBody)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
	return p
}

func TestProjection_RejectsMismatchedAndAheadCheckpointsWithoutSkippingOrSuppressing(t *testing.T) {
	t.Run("mismatched header and body seq replays missing events", func(t *testing.T) {
		dir := t.TempDir()
		j1 := journal.NewEngine(dir)
		_, err := j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-1", "", "u", projection.ThreadView{
			ID: "th-1", WorkspaceID: "ws-1", Title: "Init", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)
		for i := 1; i <= 5; i++ {
			_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-1", fmt.Sprintf("u-%d", i), "u", map[string]string{
				"content": fmt.Sprintf("msg-%d", i),
			})
			require.NoError(t, err)
		}
		require.NoError(t, j1.Close())

		// Write a sidecar claiming header seq=6 while JSON body only reflects seq=2 (missing u-2..u-5).
		badPath := writeSidecarForTest(t, dir, 1, 10, 6, []byte(`{"lastSeq":2,"threads":{"th-1":{"id":"th-1","workspaceId":"ws-1","title":"Stale"}}}`))

		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)
		defer p2.Close()

		st, err := p2.StateFor(1)
		require.NoError(t, err)
		turns, lastSeq := st.ThreadTimeline("th-1")
		require.Equal(t, uint64(6), lastSeq)
		require.Len(t, turns, 5, "must replay all 5 messages rather than skipping events 3..6")
		_, statErr := os.Stat(badPath)
		require.True(t, os.IsNotExist(statErr), "invalid sidecar should be quarantined")
	})

	t.Run("ahead-of-journal checkpoint is quarantined and does not suppress live updates", func(t *testing.T) {
		dir := t.TempDir()
		j1 := journal.NewEngine(dir)
		_, err := j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-1", "", "u", projection.ThreadView{
			ID: "th-1", WorkspaceID: "ws-1", Title: "Real", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-1", "u-1", "u", map[string]string{"content": "one"})
		require.NoError(t, err)
		require.NoError(t, j1.Close())

		// Sidecar from a newer snapshot (seq 20) survives next to an older restored DB (max seq 2).
		aheadPath := writeSidecarForTest(t, dir, 1, 10, 20, []byte(`{"lastSeq":20,"threads":{"th-1":{"id":"th-1","workspaceId":"ws-1","title":"Ghost"}}}`))

		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)

		st, err := p2.StateFor(1)
		require.NoError(t, err)
		th, ok := st.GetThread("th-1")
		require.True(t, ok)
		require.Equal(t, "Real", th.Title, "must discard ahead-of-journal ghost state and replay real DB")

		// Live event at seq 3 MUST be applied rather than suppressed by stale LastSeq=20.
		evLive, err := j2.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-1", "u-2", "u", map[string]string{"content": "two"})
		require.NoError(t, err)
		require.Equal(t, uint64(3), evLive.Seq)

		turns, seq := st.ThreadTimeline("th-1")
		require.Equal(t, uint64(3), seq)
		require.Len(t, turns, 2)
		require.Equal(t, "two", turns[1].Content)

		// Closing projection must successfully persist a valid replacement checkpoint at seq 3.
		p2.Close()
		cpSeq, _, found, err := j2.LoadCheckpoint(1, 10)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, uint64(3), cpSeq)
		_, err = os.Stat(aheadPath)
		require.NoError(t, err, "new valid checkpoint should now exist at canonical path")
	})
}

func TestProjection_PendingPermissionsCancelledOnRecoveryAndNonDoneCompletion(t *testing.T) {
	dir := t.TempDir()
	j1 := journal.NewEngine(dir)
	_, err := j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-perm", "", "u", projection.ThreadView{
		ID: "th-perm", WorkspaceID: "ws-1", Title: "Perm", Kind: "direct", AgentID: "a1",
	})
	require.NoError(t, err)
	// Orphan turn with one approved permission and one still-pending permission.
	_, err = j1.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-perm", "turn-orphan", "a1", map[string]string{"actorName": "A1"})
	require.NoError(t, err)
	_, err = j1.AppendForUser(1, journal.EventTurnPermissionAsked, "ws-1", "th-perm", "turn-orphan", "a1", map[string]any{
		"requestId": "req-approved", "title": "Read file",
	})
	require.NoError(t, err)
	_, err = j1.AppendForUser(1, journal.EventTurnPermissionDecided, "ws-1", "th-perm", "turn-orphan", "u", map[string]any{
		"requestId": "req-approved", "optionId": "allow_once",
	})
	require.NoError(t, err)
	_, err = j1.AppendForUser(1, journal.EventTurnPermissionAsked, "ws-1", "th-perm", "turn-orphan", "a1", map[string]any{
		"requestId": "req-pending", "title": "Run shell",
	})
	require.NoError(t, err)
	require.NoError(t, j1.Close())

	// Simulate restart: orphan recovery emits cancelled turn.completed, which must cancel req-pending.
	j2 := journal.NewEngine(dir)
	defer j2.Close()
	p2 := projection.NewEngine(j2)
	defer p2.Close()

	st, err := p2.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th-perm")
	require.Len(t, turns, 1)
	require.Equal(t, "cancelled", turns[0].Status)
	require.Len(t, turns[0].Permissions, 2)
	require.Equal(t, "approved", turns[0].Permissions[0].Status)
	require.Equal(t, "cancelled", turns[0].Permissions[1].Status)

	// Live turn ending via EventTurnInterrupted must also cancel pending permissions.
	_, err = j2.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-perm", "turn-err", "a1", map[string]string{"actorName": "A1"})
	require.NoError(t, err)
	_, err = j2.AppendForUser(1, journal.EventTurnPermissionAsked, "ws-1", "th-perm", "turn-err", "a1", map[string]any{
		"requestId": "req-err", "title": "Delete file",
	})
	require.NoError(t, err)
	_, err = j2.AppendForUser(1, journal.EventTurnInterrupted, "ws-1", "th-perm", "turn-err", "a1", map[string]any{
		"status": "error", "error": "persistence error",
	})
	require.NoError(t, err)

	turns, _ = st.ThreadTimeline("th-perm")
	require.Len(t, turns, 2)
	require.Equal(t, "error", turns[1].Status)
	require.Len(t, turns[1].Permissions, 1)
	require.Equal(t, "cancelled", turns[1].Permissions[0].Status)
}

func TestProjection_ToolUpdateMergesKindAndDerivesAskCardsFromMergedTool(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-tool", "", "u", projection.ThreadView{
		ID: "th-tool", WorkspaceID: "ws-1", Title: "Tools", Kind: "direct", AgentID: "codex",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-tool", "turn-1", "codex", map[string]string{"actorName": "Codex"})
	require.NoError(t, err)

	// Initial tool starts as kind="other", later updates to kind="edit" with neutral title.
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-tool", "turn-1", "codex", map[string]any{
		"toolCallId": "tc-1", "title": "Update main.go", "kind": "other", "status": "in_progress",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-tool", "turn-1", "codex", map[string]any{
		"toolCallId": "tc-1", "kind": "edit", "status": "completed",
	})
	require.NoError(t, err)

	// Ask question starts with title="ask_question" and nil rawInput, then receives rawInput in update without title/kind.
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-tool", "turn-1", "codex", map[string]any{
		"toolCallId": "tc-ask", "title": "ask_question", "kind": "other", "status": "in_progress",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws-1", "th-tool", "turn-1", "codex", map[string]any{
		"toolCallId": "tc-ask",
		"status":     "pending",
		"rawInput": map[string]any{
			"questions": []any{map[string]any{"question": "Ship it?", "options": []any{"Yes", "No"}}},
		},
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)

	payloads, err := j.ToolEvents(1, "th-tool", "turn-1", "tc-1")
	require.NoError(t, err)
	detail, ok := projection.MergeToolDetails(payloads, "tc-1")
	require.True(t, ok)
	require.Equal(t, "edit", detail.Kind)
	require.Equal(t, "completed", detail.Status)
	require.Equal(t, "Update main.go", detail.Title)

	turns, _ := st.ThreadTimeline("th-tool")
	require.Len(t, turns, 1)
	items, ok := turns[0].AskCards.([]askquestion.Item)
	require.True(t, ok, "ask cards should be derived from merged tool title+rawInput")
	require.Len(t, items, 1)
	require.Equal(t, "Ship it?", items[0].Question)
}

func TestProjection_StoresToolActionSummaryAndLoadsDetailsOnDemand(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "u", projection.ThreadView{ID: "th", WorkspaceID: "ws"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws", "th", "turn", "agent", map[string]string{"actorName": "Agent"})
	require.NoError(t, err)
	largeOutput := strings.Repeat("tool output ", 1<<17)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws", "th", "turn", "agent", map[string]any{
		"toolCallId": "tool-1", "title": "run_command", "kind": "execute", "status": "completed",
		"rawInput":  map[string]any{"cmd": "go test ./internal/kernel", "cwd": "/repo", "file_path": "internal/kernel/main.go"},
		"rawOutput": largeOutput,
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws", "th", "turn", "agent", map[string]any{"toolCallId": "tool-1", "status": "completed"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnCompleted, "ws", "th", "turn", "agent", map[string]string{"status": "done"})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th")
	require.Len(t, turns, 1)
	tool := turns[0].Tools[0]
	require.True(t, tool.HasDetails)
	require.NotNil(t, tool.ActionContext)
	require.Equal(t, "go test ./internal/kernel", tool.ActionContext.Command)
	require.Equal(t, "/repo", tool.ActionContext.Workdir)
	require.Contains(t, tool.ActionContext.Paths, projection.ToolActionPath{Path: "internal/kernel/main.go", Explicit: true})
	turns[0].Tools[0].ActionContext.Paths[0].Path = "caller mutation"
	unmodified, _ := st.ThreadTimeline("th")
	require.Equal(t, "internal/kernel/main.go", unmodified[0].Tools[0].ActionContext.Paths[0].Path, "timeline copies must not alias projection state")

	p.Close()
	_, checkpoint, found, err := j.LoadCheckpoint(1, 10)
	require.NoError(t, err)
	require.True(t, found)
	require.NotContains(t, string(checkpoint), largeOutput[:1024])
	require.Contains(t, string(checkpoint), "go test ./internal/kernel")

	p2 := projection.NewEngine(j)
	defer p2.Close()
	st2, err := p2.StateFor(1)
	require.NoError(t, err)
	turns, _ = st2.ThreadTimeline("th")
	require.Equal(t, "go test ./internal/kernel", turns[0].Tools[0].ActionContext.Command)
	payloads, err := j.ToolEvents(1, "th", "turn", "tool-1")
	require.NoError(t, err)
	detail, ok := projection.MergeToolDetails(payloads, "tool-1")
	require.True(t, ok)
	require.Equal(t, largeOutput, detail.RawOutput)
}

// [K-06]: Restart recovery must materialize a durable interrupted assistant turn for
// accepted-but-unstarted user messages (awaitingStart: true) across both replay and
// checkpoint reload, with zero false positives on completed, historical, streaming,
// or deleted turns.
func TestProjection_RecoversUnstartedAwaitingUserTurnsAcrossRestartAndCheckpoint(t *testing.T) {
	t.Run("replay_recovers_unstarted_without_false_positives", func(t *testing.T) {
		dir := t.TempDir()
		j1 := journal.NewEngine(dir)

		mkThread := func(id string) {
			_, err := j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", id, "", "u", projection.ThreadView{
				ID: id, WorkspaceID: "ws-1", Title: id, Kind: "direct", AgentID: "codex",
			})
			require.NoError(t, err)
		}
		mkThread("th-unstarted")
		mkThread("th-completed")
		mkThread("th-historical")
		mkThread("th-streaming")
		mkThread("th-deleted-turn")
		mkThread("th-deleted-thread")

		// 1. Accepted live user message that crashed before turn.started.
		_, err := j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-unstarted", "u-stuck", "u", map[string]any{
			"content": "please run", "awaitingStart": true,
		})
		require.NoError(t, err)

		// Late completion from an older, already removed turn.
		_, err = j1.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-unstarted", "old", "codex", nil)
		require.NoError(t, err)

		// 2. Normal completed exchange.
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-completed", "u-ok", "u", map[string]any{
			"content": "hi", "awaitingStart": true,
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-completed", "a-ok", "codex", map[string]string{"actorName": "Codex"})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnCompleted, "ws-1", "th-completed", "a-ok", "codex", map[string]string{"status": "done"})
		require.NoError(t, err)

		// 3. Historical/forked user message without awaitingStart marker.
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-historical", "u-old", "u", map[string]string{
			"content": "legacy turn",
		})
		require.NoError(t, err)

		// 4. Already-started streaming turn (orphan recovery should handle it alone without double recovery).
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-streaming", "u-run", "u", map[string]any{
			"content": "running", "awaitingStart": true,
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnStarted, "ws-1", "th-streaming", "a-run", "codex", map[string]string{"actorName": "Codex"})
		require.NoError(t, err)

		// 5. Unstarted user turn that was subsequently deleted.
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-deleted-turn", "u-del", "u", map[string]any{
			"content": "delete me", "awaitingStart": true,
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnDeleted, "ws-1", "th-deleted-turn", "", "u", map[string]any{
			"turnIds": []string{"u-del"},
		})
		require.NoError(t, err)

		// 6. Unstarted user turn on a deleted thread.
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-deleted-thread", "u-tdel", "u", map[string]any{
			"content": "thread gone", "awaitingStart": true,
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventThreadDeleted, "ws-1", "th-deleted-thread", "", "u", map[string]string{"threadId": "th-deleted-thread"})
		require.NoError(t, err)

		require.NoError(t, j1.Close())

		// Restart #1
		j2 := journal.NewEngine(dir)
		p2 := projection.NewEngine(j2)
		st2, err := p2.StateFor(1)
		require.NoError(t, err)

		unstartedTurns, _ := st2.ThreadTimeline("th-unstarted")
		require.Len(t, unstartedTurns, 2)
		require.Equal(t, "user", unstartedTurns[0].Role)
		require.Equal(t, "assistant", unstartedTurns[1].Role)
		require.Equal(t, "codex", unstartedTurns[1].ActorID)
		require.Equal(t, "interrupted", unstartedTurns[1].Status)
		require.Contains(t, unstartedTurns[1].Content, "服务重启前该消息尚未启动代理执行")
		thUnstarted, ok := st2.GetThread("th-unstarted")
		require.True(t, ok)
		require.False(t, thUnstarted.Running)
		require.Equal(t, "interrupted", thUnstarted.LastCompletedStatus)

		completedTurns, _ := st2.ThreadTimeline("th-completed")
		require.Len(t, completedTurns, 2)
		require.Equal(t, "done", completedTurns[1].Status)

		histTurns, _ := st2.ThreadTimeline("th-historical")
		require.Len(t, histTurns, 1, "historical user turn without awaitingStart must not get false recovery")

		streamTurns, _ := st2.ThreadTimeline("th-streaming")
		require.Len(t, streamTurns, 2, "streaming turn must only receive orphan cancellation, not double recovery")
		require.Equal(t, "cancelled", streamTurns[1].Status)

		delTurns, _ := st2.ThreadTimeline("th-deleted-turn")
		require.Empty(t, delTurns)

		_, existsDelTh := st2.GetThread("th-deleted-thread")
		require.False(t, existsDelTh)

		p2.Close()
		require.NoError(t, j2.Close())

		// Restart #2 must be completely idempotent (no duplicate recovery turns).
		j3 := journal.NewEngine(dir)
		defer j3.Close()
		p3 := projection.NewEngine(j3)
		defer p3.Close()
		st3, err := p3.StateFor(1)
		require.NoError(t, err)
		unstartedTurns3, _ := st3.ThreadTimeline("th-unstarted")
		require.Len(t, unstartedTurns3, 2)
		require.Equal(t, unstartedTurns[1].ID, unstartedTurns3[1].ID)
		require.Equal(t, "u-stuck", unstartedTurns3[1].RecoveryForTurnID)
		slim, _ := st3.ThreadTimelineSlim("th-unstarted")
		require.Equal(t, "u-stuck", slim[1].RecoveryForTurnID)
	})

	t.Run("survives_checkpoint_save_and_reload", func(t *testing.T) {
		dir := t.TempDir()
		j1 := journal.NewEngine(dir)
		p1 := projection.NewEngine(j1)

		// Load tenant state first so live events apply to p1 and get checkpointed on p1.Close().
		_, err := p1.StateFor(1)
		require.NoError(t, err)

		_, err = j1.AppendForUser(1, journal.EventThreadCreated, "ws-1", "th-cp", "", "u", projection.ThreadView{
			ID: "th-cp", WorkspaceID: "ws-1", Title: "Checkpoint", Kind: "direct", AgentID: "codex",
		})
		require.NoError(t, err)
		_, err = j1.AppendForUser(1, journal.EventTurnUserMessage, "ws-1", "th-cp", "u-cp", "u", map[string]any{
			"content": "checkpointed before start", "awaitingStart": true,
		})
		require.NoError(t, err)

		// Closing p1 writes a checkpoint containing awaitingStart at seq=2.
		p1.Close()
		cpSeq, _, found, err := j1.LoadCheckpoint(1, 10)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, uint64(2), cpSeq)
		require.NoError(t, j1.Close())

		// Restart from checkpoint: must still recover the unstarted user message.
		j2 := journal.NewEngine(dir)
		defer j2.Close()
		p2 := projection.NewEngine(j2)
		defer p2.Close()

		st2, err := p2.StateFor(1)
		require.NoError(t, err)
		turns, _ := st2.ThreadTimeline("th-cp")
		require.Len(t, turns, 2)
		require.Equal(t, "u-cp", turns[0].ID)
		require.Equal(t, "interrupted", turns[1].Status)
		require.Contains(t, turns[1].Content, "服务重启前该消息尚未启动代理执行")
	})
}

func TestProjectionReplaysStructurallyInvalidCheckpoint(t *testing.T) {
	for name, raw := range map[string]string{
		"null thread":       `{"lastSeq":1,"threads":{"th":null}}`,
		"null turn":         `{"lastSeq":1,"turns":{"th":[null]}}`,
		"missing user turn": `{"lastSeq":1,"awaitingStart":{"th":"lost"}}`,
		"duplicate turn":    `{"lastSeq":1,"turns":{"th":[{"id":"a","threadId":"th"},{"id":"a","threadId":"th"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			j := journal.NewEngine(dir)
			defer j.Close()
			_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "u", projection.ThreadView{ID: "th", Title: "real"})
			require.NoError(t, err)
			writeSidecarForTest(t, dir, 1, 9, 1, []byte(raw))
			p := projection.NewEngine(j)
			defer p.Close()
			st, err := p.StateFor(1)
			require.NoError(t, err)
			th, ok := st.GetThread("th")
			require.True(t, ok)
			require.Equal(t, "real", th.Title)
		})
	}
}

func TestProjection_GetArtifactReturnsClone(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	_, err := j.AppendForUser(1, journal.EventArtifactUpserted, "ws-1", "", "", "u", projection.ArtifactView{
		ID:              "art-1",
		WorkspaceID:     "ws-1",
		Kind:            "file",
		Title:           "paper.md",
		SourcePath:      "paper.md",
		BaselineContent: "v1",
		CurrentContent:  "v2",
	})
	require.NoError(t, err)

	st, err := p.StateFor(1)
	require.NoError(t, err)

	_, ok := st.GetArtifact("missing")
	require.False(t, ok)

	art, ok := st.GetArtifact("art-1")
	require.True(t, ok)
	require.Equal(t, "paper.md", art.Title)
	require.Equal(t, "v2", art.CurrentContent)

	// Mutating the returned clone must not affect internal projection state.
	art.Title = "mutated"
	art.CurrentContent = "mutated"
	art2, ok := st.GetArtifact("art-1")
	require.True(t, ok)
	require.Equal(t, "paper.md", art2.Title)
	require.Equal(t, "v2", art2.CurrentContent)
}
