package transport_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/store"
)

func TestTransportAgentAuthRequiresOwnerAndExactAgent(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-login-only"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.PrivacyEnabled = false
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	member := &store.UserRecord{Username: "member", PasswordHash: "unused", Role: "user"}
	require.NoError(t, c.Control.CreateUser(member))
	require.NoError(t, c.Control.SaveToken("admin-token", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-token", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{ID: "team-1", Name: "Team 1", Backend: "codex", Enabled: true, AdminOnly: true, Command: "/usr/bin/false"}))

	send := func(method, path, token, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "imx_session", Value: token})
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		return res
	}
	require.Equal(t, 401, send("GET", "/api/agent-auth/team-1", "", "", "").Code)
	require.Equal(t, 404, send("GET", "/api/agent-auth/team-1", "member-token", "", "").Code)
	require.Equal(t, 404, send("GET", "/api/agent-auth/missing", "admin-token", "", "").Code)
	require.Equal(t, 403, send("POST", "/api/agent-auth/team-1/start", "admin-token", "https://untrusted.example", `{"methodId":"apiKey"}`).Code)

	status := send("GET", "/api/agent-auth/team-1", "admin-token", "", "")
	require.Equal(t, 200, status.Code)
	require.Equal(t, "no-store", status.Header().Get("Cache-Control"))
	require.NotContains(t, status.Body.String(), "/usr/bin/false")
	require.Equal(t, 404, send("POST", "/api/agent-auth/team-1/flows/fake/respond", "admin-token", "", `{"interactionId":"bad"}`).Code)

	// Disabled agent remains hidden (404) for members, while admins can pre-authenticate before enabling.
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{ID: "staging-agent", Name: "Staging", Backend: "codex", Enabled: false, AdminOnly: false, Command: "/usr/bin/false"}))
	require.Equal(t, 404, send("GET", "/api/agent-auth/staging-agent", "member-token", "", "").Code)
	require.Equal(t, 200, send("GET", "/api/agent-auth/staging-agent", "admin-token", "", "").Code)
}
