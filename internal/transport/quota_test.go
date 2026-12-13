package transport_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/store"
)

func TestTransportQuotaResetCardConsumeAuthorization(t *testing.T) {
	root := t.TempDir()
	consumeMarker := filepath.Join(root, "consume-called.log")
	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":25,"resetsAt":1764900000,"windowDurationMins":300},"secondary":{"usedPercent":40,"resetsAt":1765500000,"windowDurationMins":10080}},"rateLimitResetCredits":{"availableCount":2,"credits":[{"id":"card-1","resetType":"codexRateLimits","status":"available","grantedAt":1764800000,"expiresAt":1766000000,"title":"Full reset (Weekly + 5 hr)"},{"id":"card-2","resetType":"codexRateLimits","status":"available","grantedAt":1764700000,"expiresAt":1766500000,"title":"Full reset (Weekly + 5 hr)"}]}}}'
      exit 0
      ;;
    *"account/rateLimitResetCredit/consume"*)
      printf '%s\n' "$line" >> "` + consumeMarker + `"
      printf '%s\n' '{"id":2,"result":{"outcome":"reset"}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-quota"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.PrivacyEnabled = false
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	member := &store.UserRecord{Username: "member-q", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(member))
	demoted := &store.UserRecord{Username: "demoted-q", PasswordHash: "unused", Role: "admin", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(demoted))
	require.NoError(t, c.Control.SaveToken("admin-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-tok", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("demoted-tok", demoted.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-shared", Name: "Codex Shared", Backend: "codex", Enabled: true, Command: fakeCodex,
	}))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-shared-2", Name: "Codex Shared 2", Backend: "codex", Enabled: true, Command: fakeCodex,
	}))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "mm-disabled", Name: "MiniMax Disabled", Backend: "custom-acp", Enabled: false, Command: "/usr/local/bin/mcode",
	}))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "agy-1", Name: "Antigravity", Backend: "antigravity", Enabled: true, Command: "/usr/local/bin/agy",
	}))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "mm-no-auth", Name: "MiniMax Code", Backend: "custom-acp", Enabled: true, Command: "/usr/local/bin/mcode",
		Env: map[string]string{"MINIMAX_HOME": filepath.Join(root, "empty-minimax")},
	}))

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

	sendBearer := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		return res
	}

	// Unauthenticated rejected.
	require.Equal(t, 401, send("POST", "/api/account-quota/reset-card/consume", "", "", `{"provider":"codex"}`).Code)
	// GET rejected.
	require.Equal(t, 405, send("GET", "/api/account-quota/reset-card/consume", "admin-tok", "", "").Code)
	// Non-admin rejected from consuming reset cards via cookie or Bearer token across providers.
	memberCodex := send("POST", "/api/account-quota/reset-card/consume", "member-tok", "", `{"provider":"codex","agentId":"codex-shared","cardId":"card-1"}`)
	require.Equal(t, 403, memberCodex.Code)
	require.Equal(t, "no-store", memberCodex.Header().Get("Cache-Control"))
	require.Equal(t, 403, send("POST", "/api/account-quota/reset-card/consume", "member-tok", "", `{"provider":"minimax","agentId":"mm-no-auth"}`).Code)
	require.Equal(t, 403, sendBearer("POST", "/api/account-quota/reset-card/consume", "member-tok", `{"provider":"codex","agentId":"codex-shared","cardId":"card-1"}`).Code)
	// Cross-origin POST rejected.
	require.Equal(t, 403, send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "https://evil.example", `{"provider":"codex"}`).Code)
	// Disabled or missing agent rejected with 404.
	require.Equal(t, 404, send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "", `{"provider":"minimax","agentId":"mm-disabled"}`).Code)
	require.Equal(t, 404, send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "", `{"provider":"codex","agentId":"nonexistent"}`).Code)
	// Unsupported provider rejected with 400.
	require.Equal(t, 400, send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "", `{"provider":"antigravity","agentId":"agy-1"}`).Code)
	// Unknown fields rejected with 400.
	require.Equal(t, 400, send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "", `{"provider":"codex","extra":1}`).Code)
	// MiniMax without OAuth returns 400 (not 401) and no-store cache control.
	noAuth := send("POST", "/api/account-quota/reset-card/consume", "admin-tok", "", `{"provider":"custom-acp","agentId":"mm-no-auth"}`)
	require.Equal(t, 400, noAuth.Code)
	require.Equal(t, "no-store", noAuth.Header().Get("Cache-Control"))

	// Query isolation: admin populates cache -> admin gets resetCards with canConsume=true;
	// non-admin reading the same cached entry gets quota groups only and NO resetCards.
	adminQuota := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared", "admin-tok", "", "")
	require.Equal(t, 200, adminQuota.Code)
	var adminBody map[string]any
	require.NoError(t, json.Unmarshal(adminQuota.Body.Bytes(), &adminBody))
	require.NotEmpty(t, adminBody["groups"])
	rcAdmin, ok := adminBody["resetCards"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, rcAdmin["canConsume"])
	require.Equal(t, float64(2), rcAdmin["availableCount"])

	memberQuota := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared", "member-tok", "", "")
	require.Equal(t, 200, memberQuota.Code)
	var memberBody map[string]any
	require.NoError(t, json.Unmarshal(memberQuota.Body.Bytes(), &memberBody))
	require.NotEmpty(t, memberBody["groups"])
	_, hasResetCards := memberBody["resetCards"]
	require.False(t, hasResetCards)
	require.NotContains(t, memberQuota.Body.String(), "card-1")
	require.NotContains(t, memberQuota.Body.String(), "canConsume")

	// Reverse order: non-admin populates cache first -> gets no resetCards;
	// admin reading the same cached entry still receives resetCards with canConsume=true.
	memberFirst := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared-2", "member-tok", "", "")
	require.Equal(t, 200, memberFirst.Code)
	require.NotContains(t, memberFirst.Body.String(), "resetCards")

	adminSecond := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared-2", "admin-tok", "", "")
	require.Equal(t, 200, adminSecond.Code)
	var adminSecondBody map[string]any
	require.NoError(t, json.Unmarshal(adminSecond.Body.Bytes(), &adminSecondBody))
	rcAdmin2, ok := adminSecondBody["resetCards"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, rcAdmin2["canConsume"])

	// Demoted admin loses reset card visibility and consume access immediately on existing token.
	demotedBefore := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared", "demoted-tok", "", "")
	require.Equal(t, 200, demotedBefore.Code)
	require.Contains(t, demotedBefore.Body.String(), `"canConsume":true`)

	demoted.Role = "user"
	require.NoError(t, c.Control.UpdateUser(demoted))

	demotedAfterQuery := send("GET", "/api/query/account-quota?provider=codex&agentId=codex-shared", "demoted-tok", "", "")
	require.Equal(t, 200, demotedAfterQuery.Code)
	require.NotContains(t, demotedAfterQuery.Body.String(), "resetCards")

	demotedAfterConsume := send("POST", "/api/account-quota/reset-card/consume", "demoted-tok", "", `{"provider":"codex","agentId":"codex-shared","cardId":"card-1"}`)
	require.Equal(t, 403, demotedAfterConsume.Code)

	// Confirm none of the rejected non-admin requests ever reached the underlying consume command.
	_, statErr := os.Stat(consumeMarker)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}
