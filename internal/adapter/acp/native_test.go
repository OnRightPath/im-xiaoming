package acp

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacyexec"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
	"path/filepath"
	"testing"
)

type automaticNativeService struct{}

func (automaticNativeService) NativeTool(context.Context, actor.RunRequest, string, map[string]string) (any, error) {
	return "ok", nil
}

func TestNativeChatBoundary(t *testing.T) {
	tc := &tenant.Context{UserID: 123}
	ag := &store.AgentRecord{ID: "a"}
	gate := policy.NewGate(nil)
	c := &connClient{tc: tc, threadID: "th", agent: ag, adapter: &Adapter{policy: gate, native: automaticNativeService{}}}
	call := native.Call{Name: "schedule_create", Arguments: json.RawMessage(`{"name":"x","prompt":"x","timezone":"UTC","cron":"0 17 * * *"}`)}
	_, err := c.nativeCall(t.Context(), call)
	require.Error(t, err)
	var text string
	var approvals int
	c.beginTurn(actor.RunRequest{Profile: actor.ProfileChat, ThreadID: c.threadID, Tenant: tc, Agent: ag, OnEvent: func(ev actor.StreamEvent) {
		switch ev.Type {
		case "text_delta":
			text += ev.Data.(map[string]string)["text"]
		case "permission_request":
			approvals++
			id := ev.Data.(map[string]any)["requestId"].(string)
			require.True(t, gate.DecideApproval(tc.UserID, id, "reject_once"))
		}
	}})
	defer c.endTurn()
	_, err = c.nativeCall(t.Context(), call)
	require.NoError(t, err)
	require.Zero(t, approvals)
	call.Arguments = json.RawMessage(`{"userId":"other"}`)
	_, err = c.nativeCall(t.Context(), call)
	require.Error(t, err)
	require.Zero(t, approvals)
	board := native.Call{Name: "whiteboard_render", Arguments: json.RawMessage(`{"title":"Example","kind":"draw","body":"{\"kind\":\"draw\",\"svg\":\"<svg/>\"}"}`)}
	_, err = c.nativeCall(t.Context(), board)
	require.NoError(t, err)
	require.Contains(t, text, "<im-xiaoming-whiteboard")
	require.Contains(t, text, "</im-xiaoming-whiteboard>")
}

func TestPlatformRegistrationIndependentOfPrivacy(t *testing.T) {
	broker, err := privacyexec.NewBroker(filepath.Join(t.TempDir(), "n.sock"), nil, nil)
	require.NoError(t, err)
	defer broker.Close()
	client := &connClient{agent: &store.AgentRecord{ID: "a"}, adapter: &Adapter{privacyExec: broker}, nativeToken: "session"}
	found := false
	for _, server := range client.sessionMCPServers() {
		if server.Stdio == nil {
			continue
		}
		require.NotEqual(t, "privacy-exec", server.Stdio.Name)
		if server.Stdio.Name == "im-xiaoming" {
			found = true
			require.Equal(t, []string{"native-mcp"}, server.Stdio.Args)
			require.Equal(t, "session", server.Stdio.Env[1].Value)
		}
	}
	require.True(t, found)
	client.titleOnly = true
	require.Empty(t, client.sessionMCPServers())
	client.titleOnly = false
	client.agent.Backend = "isolated"
	require.Empty(t, client.sessionMCPServers())
}
