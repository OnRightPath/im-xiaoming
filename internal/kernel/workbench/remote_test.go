package workbench_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/remote"
	"im-xiaoming/internal/store"
)

type fakeRemoteTools struct {
	nodes    []remote.NodeInfo
	requests []string
	payloads []any
}

func (f *fakeRemoteTools) List(int64) []remote.NodeInfo { return f.nodes }

func (f *fakeRemoteTools) Request(_ context.Context, _ int64, _ string, method string, payload any, out any) error {
	f.requests = append(f.requests, method)
	f.payloads = append(f.payloads, payload)
	switch method {
	case remote.MethodExecStart:
		*(out.(*remote.TaskSnapshot)) = remote.TaskSnapshot{TaskID: "task-test", Status: "running", Command: payload.(remote.ExecRequest).Command}
	case remote.MethodWrite:
		*(out.(*remote.WriteResult)) = remote.WriteResult{Path: payload.(remote.WriteRequest).Path, Bytes: len(payload.(remote.WriteRequest).Content)}
	}
	return nil
}

func TestNativeRemoteToolsAndSharedBoundary(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.CreateUser(&store.UserRecord{Username: "admin", PasswordHash: "hash", Role: tenant.RoleAdmin, WorkspaceRoot: dir}))
	agent := &store.AgentRecord{ID: "a", Enabled: true, Command: "/bin/true"}
	require.NoError(t, ctrl.UpsertAgent(agent))
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	gate := policy.NewGate(proj)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	svc := workbench.NewService(config.Default(), ctrl, j, proj, ws, gate, nil, nil)
	remoteTools := &fakeRemoteTools{nodes: []remote.NodeInfo{{ID: "node-test", Online: true}}}
	svc.SetRemoteTools(remoteTools)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, Username: "admin", WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventThreadCreated, "", "th", "", "admin", projection.ThreadView{ID: "th", AgentID: agent.ID})
	require.NoError(t, err)
	req := actor.RunRequest{Tenant: tc, Agent: agent, ThreadID: "th", Profile: actor.ProfileChat}

	listed, err := svc.NativeTool(t.Context(), req, "remote_nodes", nil)
	require.NoError(t, err)
	require.Len(t, listed.([]remote.NodeInfo), 1)
	executed, err := svc.NativeTool(t.Context(), req, "remote_exec", map[string]string{"nodeId": "node-test", "command": "uptime", "wait": "0"})
	require.NoError(t, err)
	require.Equal(t, "task-test", executed.(remote.TaskSnapshot).TaskID)
	_, err = svc.NativeTool(t.Context(), req, "remote_write", map[string]string{"nodeId": "node-test", "path": "/tmp/empty", "content": ""})
	require.NoError(t, err)
	require.Equal(t, []string{remote.MethodExecStart, remote.MethodWrite}, remoteTools.requests)
	_, err = svc.NativeTool(t.Context(), req, "remote_exec", map[string]string{"nodeId": "node-test", "command": "uptime", "wait": "61"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	req.SharedThread = true
	_, err = svc.NativeTool(t.Context(), req, "remote_nodes", nil)
	require.ErrorIs(t, err, tenant.ErrForbidden)
	_, err = svc.NativeTool(t.Context(), req, "remote_exec", map[string]string{"nodeId": "node-test", "command": "uptime"})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	require.Len(t, remoteTools.requests, 2)
}
