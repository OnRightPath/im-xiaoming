package transport

import (
	"encoding/json"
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
