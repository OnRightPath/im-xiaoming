package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

func TestHandleQueryThreadToolReadsFullDetailFromJournal(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	_, err := j.AppendForUser(1, journal.EventTurnToolEvent, "ws", "th", "turn", "agent", map[string]any{
		"toolCallId": "tool", "title": "run_command", "kind": "execute", "rawInput": map[string]string{"cmd": "go test"},
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnToolEvent, "ws", "th", "turn", "agent", map[string]any{
		"toolCallId": "tool", "status": "completed", "rawOutput": "full output",
	})
	require.NoError(t, err)

	server := &Server{journal: j}
	req := httptest.NewRequest("GET", "/api/query/thread/tool?threadId=th&turnId=turn&toolCallId=tool", nil)
	res := httptest.NewRecorder()
	server.HandleQueryThreadTool(res, req, &tenant.Context{UserID: 1})
	require.Equal(t, 200, res.Code)
	var body struct {
		Tool projection.ToolDetail `json:"tool"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &body))
	require.Equal(t, "run_command", body.Tool.Title)
	require.Equal(t, "completed", body.Tool.Status)
	require.Equal(t, map[string]any{"cmd": "go test"}, body.Tool.RawInput)
	require.Equal(t, "full output", body.Tool.RawOutput)

	wrong := httptest.NewRecorder()
	server.HandleQueryThreadTool(wrong, httptest.NewRequest("GET", "/api/query/thread/tool?threadId=other&turnId=turn&toolCallId=tool", nil), &tenant.Context{UserID: 1})
	require.Equal(t, 404, wrong.Code)
}

func TestThreadPageAndLegacyHistory(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	server := &Server{journal: j, proj: p}
	add := func(kind journal.EventKind, id string, data any) {
		_, err := j.AppendForUser(1, kind, "ws", "th", id, "a", data)
		require.NoError(t, err)
	}
	add(journal.EventThreadCreated, "", projection.ThreadView{ID: "th", WorkspaceID: "ws"})
	add(journal.EventTurnUserMessage, "first", projection.UserMessage{Content: "first"})
	add(journal.EventTurnUserMessage, "question", projection.UserMessage{Content: "question"})
	add(journal.EventTurnStarted, "answer", nil)
	add(journal.EventTurnTextDelta, "answer", map[string]string{"text": "answer"})
	add(journal.EventTurnCompleted, "answer", nil)
	type response struct {
		Turns   []projection.TurnView
		HasMore bool
		Before  string
	}
	get := func(query string, status int) response {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/query/thread?id=th"+query, nil)
		server.HandleQueryThread(w, r, &tenant.Context{UserID: 1})
		require.Equal(t, status, w.Code, w.Body.String())
		var body response
		if status == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return body
	}
	for _, query := range []string{"", "&full=1&limit=1"} {
		full := get(query, 200)
		require.Len(t, full.Turns, 3)
		require.Equal(t, "answer", full.Turns[2].Content)
	}
	page := get("&limit=1", 200)
	require.True(t, page.HasMore)
	require.NotEmpty(t, page.Before)
	require.Len(t, page.Turns, 2)
	require.Equal(t, "question", page.Turns[0].ID)
	older := get("&before="+page.Before, 200)
	require.Len(t, older.Turns, 1)
	require.Equal(t, "first", older.Turns[0].ID)
	require.False(t, older.HasMore)
	get("&before=bad", 400)
	get("&limit=201", 400)
}

func TestHandleQueryThreadThinkingRejectsScheduledThread(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	server := &Server{journal: j, proj: p}

	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws", "th-sched", "", "a", projection.ThreadView{
		ID: "th-sched", WorkspaceID: "ws", ScheduledJobID: "job-1",
	})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnStarted, "ws", "th-sched", "turn-1", "a", nil)
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnThoughtDelta, "ws", "th-sched", "turn-1", "a", map[string]string{"text": "secret thought"})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/query/thread/thinking?threadId=th-sched&turnId=turn-1", nil)
	server.HandleQueryThreadThinking(w, req, &tenant.Context{UserID: 1})
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestLoginLimiterEnforcesHardCap(t *testing.T) {
	l := newLoginLimiter()
	for i := 0; i < maxRateLimitBuckets+500; i++ {
		require.True(t, l.allow(fmt.Sprintf("ip:10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)))
	}
	l.mu.Lock()
	n := len(l.buckets)
	l.mu.Unlock()
	require.LessOrEqual(t, n, maxRateLimitBuckets)
}
