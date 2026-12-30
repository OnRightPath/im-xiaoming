package actor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

type titleMockTransport struct {
	mu      sync.Mutex
	calls   []actor.RunRequest
	handler func(req actor.RunRequest) (string, error)
}

func (t *titleMockTransport) RunTurn(_ context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	t.mu.Lock()
	t.calls = append(t.calls, req)
	fn := t.handler
	t.mu.Unlock()

	if fn != nil {
		txt, err := fn(req)
		if err != nil {
			return nil, err
		}
		if req.OnEvent != nil && txt != "" {
			req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": txt}})
		}
		return &actor.RunResult{ACPSessionID: "s1", StopReason: "end_turn"}, nil
	}
	if req.OnEvent != nil {
		if req.Profile == actor.ProfileTitle && strings.Contains(req.Prompt, "chat session title generator") {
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

func (t *titleMockTransport) titleCalls() []actor.RunRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []actor.RunRequest
	for _, c := range t.calls {
		if c.Profile == actor.ProfileTitle {
			out = append(out, c)
		}
	}
	return out
}

func newTitleTestRuntime(t *testing.T, tr actor.Transport, agents ...*store.AgentRecord) (*actor.Runtime, *store.ControlStore, *journal.Engine, *projection.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })
	for _, ag := range agents {
		require.NoError(t, ctrl.UpsertAgent(ag))
	}
	j := journal.NewEngine(dir)
	t.Cleanup(func() { _ = j.Close() })
	p := projection.NewEngine(j)
	t.Cleanup(p.Close)
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	rt.SetDataDir(dir)
	t.Cleanup(rt.Close)
	return rt, ctrl, j, p, dir
}

func TestRuntime_AutoGeneratesTitleForPlaceholderThread(t *testing.T) {
	tr := &titleMockTransport{}
	rt, _, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
	})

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
		return ok && th.Title == "修复登录超时问题" && th.TitleSource == projection.TitleSourceAuto
	}, 3*time.Second, 20*time.Millisecond)

	// Native ProfileTitle must run in ephemeral-ro instead of the project workspace CWD.
	calls := tr.titleCalls()
	require.Len(t, calls, 1)
	require.True(t, calls[0].Tenant.ScopedWorkspaceReadOnly)
	require.Contains(t, calls[0].CWD, "ephemeral-ro")
	require.Equal(t, "m-pro", calls[0].Model)
}

func TestRuntime_AutoTitle_RecoversAfterFailedOrCancelledFirstTurn(t *testing.T) {
	var chatCalls atomic.Int32
	tr := &titleMockTransport{
		handler: func(req actor.RunRequest) (string, error) {
			if req.Profile == actor.ProfileTitle {
				// Excerpt must include the substantive completed turn, not only failed probe turns.
				if strings.Contains(req.Prompt, "排查支付回调超时") {
					return "排查支付回调超时问题", nil
				}
				return "错误摘要", nil
			}
			n := chatCalls.Add(1)
			if n == 1 {
				return "", errors.New("upstream auth error")
			}
			return "已定位支付回调超时根因", nil
		},
	}
	rt, _, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
	})

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-recover", "", "sys", projection.ThreadView{
		ID: "th-recover", WorkspaceID: "ws1", Title: "新对话", Kind: "direct", AgentID: "a1", Model: "m-pro",
	})

	// Turn 1: probe message fails, leaving provisional fallback title "123".
	require.NoError(t, rt.SendMessage(tc, "th-recover", "123", false))
	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th-recover")
	}, 3*time.Second, 20*time.Millisecond)

	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-recover")
	require.True(t, ok)
	require.Equal(t, "123", th.Title)
	require.Equal(t, projection.TitleSourceFallback, th.TitleSource)
	require.Empty(t, tr.titleCalls())

	// Turn 2: real message succeeds; durable fallback provenance triggers AI auto-naming.
	require.NoError(t, rt.SendMessage(tc, "th-recover", "帮我排查支付回调超时的问题", false))
	require.Eventually(t, func() bool {
		th, ok := st.GetThread("th-recover")
		return ok && th.Title == "排查支付回调超时问题" && th.TitleSource == projection.TitleSourceAuto
	}, 3*time.Second, 20*time.Millisecond)

	// Turn 3: once TitleSource is auto, subsequent turns must NOT re-trigger auto-title.
	before := len(tr.titleCalls())
	require.NoError(t, rt.SendMessage(tc, "th-recover", "再帮我补一下单测", false))
	require.Eventually(t, func() bool {
		return !rt.IsThreadActive(tc.UserID, "th-recover") && chatCalls.Load() == 3
	}, 3*time.Second, 20*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	require.Equal(t, before, len(tr.titleCalls()))
}

func TestRuntime_AutoTitle_RetriesAfterTitleFailureAndFallsBackToPeer(t *testing.T) {
	t.Run("single_agent_retries_on_next_completed_turn", func(t *testing.T) {
		var titleAttempts atomic.Int32
		tr := &titleMockTransport{
			handler: func(req actor.RunRequest) (string, error) {
				if req.Profile == actor.ProfileTitle {
					if titleAttempts.Add(1) == 1 {
						return "", context.DeadlineExceeded
					}
					return "数据库索引优化方案", nil
				}
				return "已给出索引优化建议", nil
			},
		}
		rt, _, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
			ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m-pro", Enabled: true,
		})
		tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
		_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-retry", "", "sys", projection.ThreadView{
			ID: "th-retry", WorkspaceID: "ws1", Title: "新对话", Kind: "direct", AgentID: "a1", Model: "m-pro",
		})

		require.NoError(t, rt.SendMessage(tc, "th-retry", "请分析订单表的慢查询索引", false))
		require.Eventually(t, func() bool {
			return titleAttempts.Load() == 1 && !rt.IsThreadActive(tc.UserID, "th-retry")
		}, 3*time.Second, 20*time.Millisecond)

		st, err := p.StateFor(1)
		require.NoError(t, err)
		th, _ := st.GetThread("th-retry")
		require.Equal(t, projection.TitleSourceFallback, th.TitleSource)

		// Next completed turn retries auto-title and succeeds.
		require.NoError(t, rt.SendMessage(tc, "th-retry", "帮我生成建索引 SQL", false))
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("th-retry")
			return ok && th.Title == "数据库索引优化方案" && th.TitleSource == projection.TitleSourceAuto
		}, 3*time.Second, 20*time.Millisecond)
	})

	t.Run("falls_back_to_peer_agent_when_primary_title_fails", func(t *testing.T) {
		tr := &titleMockTransport{
			handler: func(req actor.RunRequest) (string, error) {
				if req.Profile == actor.ProfileTitle {
					if req.Agent.ID == "primary" {
						return "", errors.New("primary busy")
					}
					return "备用代理生成标题", nil
				}
				return "主回复内容", nil
			},
		}
		rt, _, j, p, dir := newTitleTestRuntime(t, tr,
			&store.AgentRecord{ID: "primary", Name: "Primary", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true, SortOrder: 1},
			&store.AgentRecord{ID: "backup", Name: "Backup", Backend: "acp", Command: "/bin/true", DefaultModel: "m2", Enabled: true, SortOrder: 2},
		)
		tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
		_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-fb", "", "sys", projection.ThreadView{
			ID: "th-fb", WorkspaceID: "ws1", Title: "新对话", Kind: "direct", AgentID: "primary", Model: "m1",
		})

		require.NoError(t, rt.SendMessage(tc, "th-fb", "帮我梳理系统监控告警方案", false))
		st, err := p.StateFor(1)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			th, ok := st.GetThread("th-fb")
			return ok && th.Title == "备用代理生成标题" && th.TitleSource == projection.TitleSourceAuto
		}, 3*time.Second, 20*time.Millisecond)
	})
}

func TestRuntime_AutoTitle_UsesResolvedAllowedModelNotStaleDefault(t *testing.T) {
	tr := &titleMockTransport{
		handler: func(req actor.RunRequest) (string, error) {
			if req.Profile == actor.ProfileTitle {
				if req.Model != "allowed-fast" {
					return "", errors.New("acp set model rejected: " + req.Model)
				}
				return "修复非管理员模型标题", nil
			}
			return "已完成分析", nil
		},
	}
	rt, ctrl, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
		ID: "minimax", Name: "MiniMax", Backend: "custom-acp", Command: "/bin/true",
		DefaultModel: "m:minimax:legacy-stale:v:thinking", Enabled: true,
	})
	userWS := filepath.Join(dir, "u-member")
	require.NoError(t, os.MkdirAll(userWS, 0o755))
	u := &store.UserRecord{
		Username: "member", PasswordHash: "x", DisplayName: "Member", Role: tenant.RoleUser,
		WorkspaceRoot: userWS, SkillsRoot: filepath.Join(dir, "skills"),
		AllowedAgents: []string{"minimax"}, AllowedModels: []string{"allowed-fast"},
	}
	require.NoError(t, ctrl.CreateUser(u))
	tc := &tenant.Context{
		UserID: u.ID, Username: u.Username, Role: u.Role,
		WorkspaceRoot: u.WorkspaceRoot, SkillsRoot: u.SkillsRoot, RuntimeRoot: filepath.Join(dir, "rt-member"),
		AllowedAgents: u.AllowedAgents, AllowedModels: u.AllowedModels,
	}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": userWS})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-model", "", "sys", projection.ThreadView{
		ID: "th-model", WorkspaceID: "ws1", Title: "New conversation", Kind: "direct", AgentID: "minimax", Model: "allowed-fast",
	})

	require.NoError(t, rt.SendMessage(tc, "th-model", "Help me fix the MiniMax title model", false))
	st, err := p.StateFor(u.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		th, ok := st.GetThread("th-model")
		return ok && th.Title == "修复非管理员模型标题" && th.TitleSource == projection.TitleSourceAuto
	}, 3*time.Second, 20*time.Millisecond)
}

func TestRuntime_AutoTitle_RecognizesLocalizedGroupAndUploadPlaceholders(t *testing.T) {
	tr := &titleMockTransport{
		handler: func(req actor.RunRequest) (string, error) {
			if req.Profile == actor.ProfileTitle {
				return "自动识别占位标题", nil
			}
			return "ok", nil
		},
	}
	rt, _, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	})
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})

	placeholders := []string{
		"New conversation",
		"Agent collaboration group",
		"架构评审与实现协作组",
		"Architecture review & implementation",
		"[已上传文件]",
	}
	st, err := p.StateFor(1)
	require.NoError(t, err)
	for i, initTitle := range placeholders {
		tid := "th-ph-" + string(rune('a'+i))
		_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", tid, "", "sys", projection.ThreadView{
			ID: tid, WorkspaceID: "ws1", Title: initTitle, Kind: "direct", AgentID: "a1", Model: "m1",
		})
		require.NoError(t, rt.SendMessage(tc, tid, "帮我分析这套系统设计方案", false))
		require.Eventually(t, func() bool {
			th, ok := st.GetThread(tid)
			return ok && th.Title == "自动识别占位标题" && th.TitleSource == projection.TitleSourceAuto
		}, 3*time.Second, 20*time.Millisecond, "placeholder %q must auto-title", initTitle)
	}
}

func TestRuntime_AutoTitle_ManualRenameNotOverwritten(t *testing.T) {
	releaseTitle := make(chan struct{})
	titleStarted := make(chan struct{})
	tr := &titleMockTransport{
		handler: func(req actor.RunRequest) (string, error) {
			if req.Profile == actor.ProfileTitle {
				close(titleStarted)
				<-releaseTitle
				return "AI 迟到标题", nil
			}
			return "done", nil
		},
	}
	rt, _, j, p, dir := newTitleTestRuntime(t, tr, &store.AgentRecord{
		ID: "a1", Name: "Agent 1", Backend: "acp", Command: "/bin/true", DefaultModel: "m1", Enabled: true,
	})
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, _ = j.Append(tc, journal.EventWorkspaceRegistered, "ws1", "", "", "sys", map[string]string{"id": "ws1", "name": "W", "path": dir})
	_, _ = j.Append(tc, journal.EventThreadCreated, "ws1", "th-manual", "", "sys", projection.ThreadView{
		ID: "th-manual", WorkspaceID: "ws1", Title: "新对话", Kind: "direct", AgentID: "a1", Model: "m1",
	})

	require.NoError(t, rt.SendMessage(tc, "th-manual", "排查内存泄漏原因", false))
	select {
	case <-titleStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-title start")
	}

	// User manually renames while async auto-title is still in-flight.
	_, err := j.Append(tc, journal.EventThreadUpdated, "ws1", "th-manual", "", tc.Username, map[string]any{
		"title":       "我的手动命名",
		"titleSource": projection.TitleSourceManual,
	})
	require.NoError(t, err)
	close(releaseTitle)

	time.Sleep(100 * time.Millisecond)
	st, err := p.StateFor(1)
	require.NoError(t, err)
	th, ok := st.GetThread("th-manual")
	require.True(t, ok)
	require.Equal(t, "我的手动命名", th.Title)
	require.Equal(t, projection.TitleSourceManual, th.TitleSource)
}
