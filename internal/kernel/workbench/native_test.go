package workbench_test

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
	"testing"
)

func TestNativeToolsWorkspace(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.CreateUser(&store.UserRecord{Username: "admin", PasswordHash: "hash", DisplayName: "Admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}))
	ag := &store.AgentRecord{ID: "a", Name: "Agent", Enabled: true, Command: "/bin/true"}
	require.NoError(t, ctrl.UpsertAgent(ag))
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, nil, nil)
	sched := scheduler.NewService(dir, ctrl, j, p, nil, ws, gate, sb)
	defer sched.Close()
	svc.SetScheduler(sched)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, Username: "admin", WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventThreadCreated, "", "th", "", "admin", projection.ThreadView{ID: "th", AgentID: ag.ID})
	require.NoError(t, err)
	r := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th", Profile: actor.ProfileChat}
	ctx := t.Context()
	lookup := native.Call{Name: "knowledge_lookup", Arguments: json.RawMessage(`{"query":"反向传播"}`)}
	tool, args, err := lookup.Parse()
	require.NoError(t, err)
	require.False(t, tool.Write)
	result, err := svc.NativeTool(ctx, r, tool.Name, args)
	require.NoError(t, err)
	course := result.(learning.CourseLookup)
	require.NotNil(t, course.Board)
	body, err := json.Marshal(course.Board)
	require.NoError(t, err)
	rendered, err := actor.BoardText(course.Board.Title, course.Board.Kind, string(body))
	require.NoError(t, err)
	require.Contains(t, rendered, "链式法则")
	for _, input := range []string{`{}`, `{"query":"x","workspaceId":"other"}`, `{"query":"x","confirmed":true}`, `{"query":"x","restore":"0"}`} {
		lookup.Arguments = json.RawMessage(input)
		_, _, err = lookup.Parse()
		require.Error(t, err)
	}
	for _, name := range []string{"learn.graph", "knowledge_update", "knowledge_history"} {
		_, err = svc.NativeTool(ctx, r, name, nil)
		require.Error(t, err)
	}
	bg := r
	bg.Background = true
	_, err = svc.NativeTool(ctx, bg, tool.Name, args)
	require.Error(t, err)

	_, err = svc.Dispatch(ctx, tc, "thread.update", json.RawMessage(`{"threadId":"th","permissionProfile":"bad"}`))
	require.Error(t, err)
	_, err = svc.Dispatch(ctx, tc, "thread.update", json.RawMessage(`{"threadId":"th","permissionProfile":"trusted","autoApprove":true}`))
	require.NoError(t, err)
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, _ := st.GetThread("th")
	require.Equal(t, "trusted", th.PermissionProfile)
	require.False(t, th.AutoApprove)
	_, err = svc.NativeTool(ctx, r, "scratch_create", map[string]string{"content": "hello"})
	require.NoError(t, err)
	notes, err := svc.NativeTool(ctx, r, "scratch_list", nil)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	a := map[string]string{"name": "test", "prompt": "check", "cron": "0 17 * * *", "timezone": "Asia/Shanghai"}
	job, err := svc.NativeTool(ctx, r, "schedule_create", a)
	require.NoError(t, err)
	rec := job.(*store.ScheduledJobRecord)
	require.NotNil(t, rec.NextRunAt)
	require.Equal(t, store.ExecutorKindAgentTurn, rec.ExecutorKind)
	a["jobId"] = rec.ID
	a["cron"] = "0 18 * * *"
	_, err = svc.NativeTool(ctx, r, "schedule_update", a)
	require.NoError(t, err)
	other := r
	other.WorkspaceID = "elsewhere"
	_, err = svc.NativeTool(ctx, other, "schedule_delete", a)
	require.Error(t, err)
	jobs, err := svc.NativeTool(ctx, r, "schedule_list", nil)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	_, err = svc.NativeTool(ctx, r, "schedule_delete", a)
	require.NoError(t, err)
}
