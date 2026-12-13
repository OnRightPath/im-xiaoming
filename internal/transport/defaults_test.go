package transport_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/store"
)

func TestTransport_BootstrapAppliesPerUserAgentDefaults(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "test-admin-pass-123"
	cfg.SandboxMode = "disabled"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "ag1", Name: "Agent One", Backend: "acp", Command: "/bin/true",
		DefaultModel: "model-a", DefaultEffort: "medium", Enabled: true,
	}))

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	login := func(username, password string) string {
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out struct {
			Token string `json:"token"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out.Token
	}

	doCmd := func(token, cmdType string, payload any) map[string]any {
		body, _ := json.Marshal(map[string]any{"type": cmdType, "payload": payload})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}

	fetchAgent := func(token, agentID string) map[string]any {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/query/bootstrap", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out struct {
			Agents []map[string]any `json:"agents"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		for _, a := range out.Agents {
			if a["id"] == agentID {
				return a
			}
		}
		t.Fatalf("agent %q not found in bootstrap", agentID)
		return nil
	}

	adminTok := login(cfg.BootstrapAdmin, cfg.BootstrapPass)
	doCmd(adminTok, "admin.user.create", map[string]any{
		"username": "member1", "displayName": "Member 1", "password": "member-pass-123", "role": "user",
	})
	memberTok := login("member1", "member-pass-123")

	// Admin stars model-b and xhigh.
	setRes := doCmd(adminTok, "user.agent_defaults.set", map[string]any{
		"agentId": "ag1", "defaultModel": "model-b", "defaultEffort": "xhigh",
	})
	require.Equal(t, "model-b", setRes["defaultModel"])
	require.Equal(t, "xhigh", setRes["defaultEffort"])

	// Bootstrap reflects admin's starred defaults for admin, while member1 still sees system defaults.
	adminAg := fetchAgent(adminTok, "ag1")
	require.Equal(t, "model-b", adminAg["defaultModel"])
	require.Equal(t, "xhigh", adminAg["defaultEffort"])

	memberAg := fetchAgent(memberTok, "ag1")
	require.Equal(t, "model-a", memberAg["defaultModel"])
	require.Equal(t, "medium", memberAg["defaultEffort"])

	// Member1 stars their own default effort independently.
	doCmd(memberTok, "user.agent_defaults.set", map[string]any{
		"agentId": "ag1", "defaultEffort": "low",
	})
	memberAg = fetchAgent(memberTok, "ag1")
	require.Equal(t, "model-a", memberAg["defaultModel"])
	require.Equal(t, "low", memberAg["defaultEffort"])
}
