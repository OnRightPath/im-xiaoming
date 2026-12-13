package actor_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type titleMockTransport struct{}

func (t *titleMockTransport) RunTurn(_ context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	if req.OnEvent != nil {
		if req.Profile == actor.ProfileReview && strings.Contains(req.Prompt, "chat session title generator") {
			req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "「修复登录超时问题」\n"}})
		} else {
			req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "已定位超时原因并修复。"}})
		}
	}
	return &actor.RunResult{ACPSessionID: "s1", StopReason: "end_turn"}, nil
}
func (t *titleMockTransport) CancelThread(int64, string, string) {}
func (t *titleMockTransport) ResetThread(int64, string)          {}
func (t *titleMockTransport) CloseAll()                          {}

func TestRuntime_AutoGeneratesTitleForPlaceholderThread(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
	}))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &titleMockTransport{})
	defer rt.Close()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-auto", "", "sys", projection.ThreadView{
		ID: "th-auto", WorkspaceID: "ws1", Title: "新对话", Kind: "direct", AgentID: "a1", Model: "m-pro",
	})

	require.NoError(t, rt.SendMessage(tc, "th-auto", "帮我看看为什么用户登录接口总是超过 30 秒超时，排查一下原因", false))

	st, err := p.StateFor(1)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		th, ok := st.GetThread("th-auto")
		return ok && th.Title == "修复登录超时问题"
	}, 3*time.Second, 20*time.Millisecond)
}
