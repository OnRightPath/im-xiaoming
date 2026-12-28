package transport_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/store"
)

func seedQuotaAccount(t *testing.T, cfg config.Config, id, access string) string {
	t.Helper()
	dir := filepath.Join(cfg.DataDir, "agent-auth", "codex", id)
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "auth.json"),
		[]byte(fmt.Sprintf(`{"tokens":{"access_token":%q,"refresh_token":"host-only"}}`, access)), 0600))
	return dir
}

func TestTransportQuotaResetCardConsumeAuthorization(t *testing.T) {
	root := t.TempDir()
	consumeMarker := filepath.Join(root, "consume-called.log")
	codexHomeMarker := filepath.Join(root, "codex-home.log")
	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' "$CODEX_HOME" >> "` + codexHomeMarker + `"
      if [ -f "$CODEX_HOME/auth.json" ] && grep -q 'host-only' "$CODEX_HOME/auth.json"; then
        exit 2
      fi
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
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	require.NoError(t, os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.NonAdminAuthPolicy = "shared-ro"
	cfg.BootstrapPass = "test-admin-quota"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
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
	projectedHomes, err := os.ReadFile(codexHomeMarker)
	require.NoError(t, err)
	require.NotContains(t, string(projectedHomes), filepath.Join(hostHome, ".codex"))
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

func TestTransportQuotaIsolatedModeNeverWritesHostCredsToMemberRuntimeRoot(t *testing.T) {
	root := t.TempDir()
	codexHomeLog := filepath.Join(root, "codex-home.log")
	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
if [ -n "${OPENAI_API_KEY:-}" ] || [ -n "${IM_XIAOMING_HOST_CODEX_HOME:-}" ] || [ -n "${IM_XIAOMING_CODEX_PROJECTED:-}" ]; then
  exit 3
fi
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' "$CODEX_HOME" >> "` + codexHomeLog + `"
      if [ -f "$CODEX_HOME/auth.json" ] && grep -q 'host-only' "$CODEX_HOME/auth.json"; then
        exit 2
      fi
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":30,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)
	t.Setenv("OPENAI_API_KEY", "ambient-test-key")
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "config.toml"), []byte("model = \"gpt-5\"\n"), 0o600))

	cfg := config.Default()
	require.Equal(t, "isolated", cfg.NonAdminAuthPolicy)
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-iso"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	member := &store.UserRecord{Username: "member-iso", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(member))
	seedQuotaAccount(t, cfg, fmt.Sprintf("user-%d", member.ID), "member-access")
	require.NoError(t, c.Control.SaveToken("member-iso-tok", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-shared", Name: "Codex Shared", Backend: "codex", Enabled: true, Command: fakeCodex,
	}))

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	require.NoError(t, c.Control.SaveToken("admin-iso-tok", admin.ID, time.Now().Add(time.Hour)))
	for _, tok := range []string{"admin-iso-tok", "member-iso-tok", "member-iso-tok"} {
		req := httptest.NewRequest(http.MethodGet, "/api/query/account-quota?provider=codex&agentId=codex-shared", nil)
		req.AddCookie(&http.Cookie{Name: "imx_session", Value: tok})
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		require.Equal(t, 200, res.Code)
		if tok == "member-iso-tok" {
			require.NotContains(t, res.Body.String(), "resetCards")
		}
	}

	// Verify Codex ran against a server-private projected directory, NEVER host ~/.codex or member.RuntimeRoot.
	loggedHomes, err := os.ReadFile(codexHomeLog)
	require.NoError(t, err)
	homes := strings.Fields(string(loggedHomes))
	require.Len(t, homes, 2, "one probe per account, subsequent reads use that account's cache")
	require.NotEqual(t, homes[0], homes[1])
	for i, access := range []string{"admin-access", "member-access"} {
		raw, err := os.ReadFile(filepath.Join(homes[i], "auth.json"))
		require.NoError(t, err)
		require.Contains(t, string(raw), access)
		require.NotContains(t, string(raw), "host-only")
	}
	usedCodexHome := homes[1]
	require.NotEmpty(t, usedCodexHome)
	require.NotEqual(t, hostCodex, usedCodexHome)

	memberRuntimeRoot := filepath.Join(cfg.DataDir, "runtime", member.Username)
	require.False(t, strings.HasPrefix(filepath.Clean(usedCodexHome)+string(os.PathSeparator), filepath.Clean(memberRuntimeRoot)+string(os.PathSeparator)),
		"projected CODEX_HOME %q must not be under member runtime root %q", usedCodexHome, memberRuntimeRoot)

	// Walk member.RuntimeRoot (if it exists) and verify NO host auth.json or config.toml was written there.
	if _, statErr := os.Stat(memberRuntimeRoot); statErr == nil {
		err = filepath.WalkDir(memberRuntimeRoot, func(path string, d fs.DirEntry, walkErr error) error {
			require.NoError(t, walkErr)
			base := filepath.Base(path)
			require.NotEqual(t, "auth.json", base, "host auth.json leaked into member runtime root: %s", path)
			require.NotEqual(t, "config.toml", base, "host config.toml leaked into member runtime root: %s", path)
			return nil
		})
		require.NoError(t, err)
	}
}

func TestTransportQuotaAuthorizationEmptyAgentIDAndBypassPrevention(t *testing.T) {
	root := t.TempDir()
	probeLog := filepath.Join(root, "probe.log")
	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
printf '%s\n' "$CODEX_HOME" >> "` + probeLog + `"
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":15,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-acl"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	memberAll := &store.UserRecord{Username: "member-all", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(memberAll))
	memberNoCodex := &store.UserRecord{Username: "member-no-codex", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"agy-1"}}
	require.NoError(t, c.Control.CreateUser(memberNoCodex))
	require.NoError(t, c.Control.SaveToken("admin-acl-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-all-tok", memberAll.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-nocodex-tok", memberNoCodex.ID, time.Now().Add(time.Hour)))

	// Ensure no seeded default "codex" agent interferes before our explicit sub-cases.
	_ = c.Control.DeleteAgent("codex")
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "agy-1", Name: "Antigravity", Backend: "antigravity", Enabled: true, Command: "/usr/local/bin/agy",
	}))
	managedDir := filepath.Join(cfg.DataDir, "agent-homes", "codex-managed")
	require.NoError(t, os.MkdirAll(managedDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(managedDir, "auth.json"), []byte(`{"tokens":{"access_token":"managed-access","refresh_token":"host-only"}}`), 0o600))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-managed", Name: "Codex Managed", Backend: "codex", Enabled: true, AdminOnly: false,
		Command: fakeCodex, Env: map[string]string{"CODEX_HOME": managedDir},
	}))

	getQuota := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: "imx_session", Value: token})
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		return res
	}

	// 1. Default "codex" not registered: non-admin with empty agentId is rejected (403/404).
	require.Equal(t, 403, getQuota("/api/query/account-quota?provider=codex", "member-nocodex-tok").Code)
	require.Equal(t, 404, getQuota("/api/query/account-quota?provider=codex", "member-all-tok").Code)
	// Non-admin with nonexistent agentId is rejected (404).
	require.Equal(t, 404, getQuota("/api/query/account-quota?provider=codex&agentId=does-not-exist", "member-all-tok").Code)
	// Non-admin cannot pivot an allowed non-Codex agent (agy-1) into reading host Codex quota.
	require.Equal(t, 400, getQuota("/api/query/account-quota?provider=codex&agentId=agy-1", "member-nocodex-tok").Code)

	// 2. Default "codex" registered as AdminOnly: non-admin rejected (403).
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Enabled: true, AdminOnly: true, Command: fakeCodex,
	}))
	require.Equal(t, 403, getQuota("/api/query/account-quota?provider=codex", "member-all-tok").Code)
	require.Equal(t, 403, getQuota("/api/query/account-quota?provider=codex&agentId=codex", "member-all-tok").Code)

	// 3. Default "codex" registered as Disabled: non-admin rejected (404).
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Enabled: false, AdminOnly: false, Command: fakeCodex,
	}))
	require.Equal(t, 404, getQuota("/api/query/account-quota?provider=codex", "member-all-tok").Code)

	// 4. Default "codex" enabled & non-admin-only, but excluded from member's AllowedAgents: rejected (403).
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex", Name: "Codex", Backend: "codex", Enabled: true, AdminOnly: false, Command: fakeCodex,
	}))
	require.Equal(t, 403, getQuota("/api/query/account-quota?provider=codex", "member-nocodex-tok").Code)

	// None of the rejected requests touched host credentials or spawned Codex.
	_, statErr := os.Stat(probeLog)
	require.ErrorIs(t, statErr, os.ErrNotExist)
	_, lockErr := os.Stat(filepath.Join(hostCodex, ".im-xiaoming-account.lock"))
	require.ErrorIs(t, lockErr, os.ErrNotExist)

	// 5. Managed/isolated-home Codex agent: admin populates cache, non-admin is STILL rejected (403).
	require.Equal(t, 200, getQuota("/api/query/account-quota?provider=codex&agentId=codex-managed", "admin-acl-tok").Code)
	require.Equal(t, 403, getQuota("/api/query/account-quota?provider=codex&agentId=codex-managed", "member-all-tok").Code)

	// 6. Authorized non-admin querying enabled non-admin-only default "codex" succeeds (without resetCards).
	okRes := getQuota("/api/query/account-quota?provider=codex", "member-all-tok")
	require.Equal(t, 200, okRes.Code)
	require.NotContains(t, okRes.Body.String(), "resetCards")
}

func TestTransportQuotaCacheHitSkipsQuotaEnvAndHostLock(t *testing.T) {
	root := t.TempDir()
	probeLog := filepath.Join(root, "probe.log")
	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
printf 'hit\n' >> "` + probeLog + `"
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":25,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.NonAdminAuthPolicy = "shared-ro"
	cfg.BootstrapPass = "test-admin-cache"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	member := &store.UserRecord{Username: "member-cache", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(member))
	require.NoError(t, c.Control.SaveToken("admin-cache-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-cache-tok", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-shared", Name: "Codex Shared", Backend: "codex", Enabled: true, Command: fakeCodex,
	}))

	sendCtx := func(ctx context.Context, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		req.AddCookie(&http.Cookie{Name: "imx_session", Value: token})
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		return res
	}
	probeCount := func() int {
		raw, err := os.ReadFile(probeLog)
		if err != nil {
			return 0
		}
		return len(strings.Fields(string(raw)))
	}

	// Warm the 45s cache.
	require.Equal(t, 200, sendCtx(context.Background(), "/api/query/account-quota?provider=codex&agentId=codex-shared", "admin-cache-tok").Code)
	require.Equal(t, 1, probeCount())

	// Hold host account.Lock so any call to QuotaEnv / flock would block.
	unlock, err := account.Lock(context.Background(), "codex", map[string]string{"CODEX_HOME": filepath.Join(cfg.DataDir, "agent-auth", "codex", "default")})
	require.NoError(t, err)
	unlocked := false
	defer func() {
		if !unlocked {
			unlock()
		}
	}()

	// Cache hits for both admin and member return 200 immediately without calling QuotaEnv or taking flock.
	for _, tok := range []string{"admin-cache-tok", "member-cache-tok"} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		res := sendCtx(ctx, "/api/query/account-quota?provider=codex&agentId=codex-shared", tok)
		cancel()
		require.Equal(t, 200, res.Code)
	}
	require.Equal(t, 1, probeCount())

	// Forced refresh DOES invoke QuotaEnv and blocks on the held host account.Lock until request timeout.
	ctxTimeout, cancelTimeout := context.WithTimeout(context.Background(), 120*time.Millisecond)
	resBlocked := sendCtx(ctxTimeout, "/api/query/account-quota?provider=codex&agentId=codex-shared&refresh=1", "admin-cache-tok")
	cancelTimeout()
	require.Equal(t, 503, resBlocked.Code)

	// Releasing host account.Lock unblocks the in-flight refresh; joining it via a normal read
	// guarantees the background probe goroutine and subprocess have fully finished before cleanup.
	unlock()
	unlocked = true
	require.Equal(t, 200, sendCtx(context.Background(), "/api/query/account-quota?provider=codex&agentId=codex-shared", "admin-cache-tok").Code)
	require.Equal(t, 2, probeCount())
}

func TestTransportQuotaProjectedCodexRPCDoesNotHoldHostLock(t *testing.T) {
	root := t.TempDir()
	rpcStarted := filepath.Join(root, "rpc-started")
	rpcRelease := filepath.Join(root, "rpc-release")
	fakeCodex := filepath.Join(root, "fake-codex-slow.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      touch "` + rpcStarted + `"
      i=0
      while [ ! -f "` + rpcRelease + `" ] && [ "$i" -lt 200 ]; do
        sleep 0.02
        i=$((i + 1))
      done
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":10,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-rpc"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	require.NoError(t, c.Control.SaveToken("admin-rpc-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-slow", Name: "Codex Slow", Backend: "codex", Enabled: true, Command: fakeCodex,
	}))

	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/query/account-quota?provider=codex&agentId=codex-slow", nil)
		req.AddCookie(&http.Cookie{Name: "imx_session", Value: "admin-rpc-tok"})
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		done <- res.Code
	}()

	// Wait until codex app-server is mid-RPC.
	require.Eventually(t, func() bool {
		_, err := os.Stat(rpcStarted)
		return err == nil
	}, 3*time.Second, 10*time.Millisecond)

	// Host account.Lock MUST be immediately acquirable while projected codex app-server RPC is in flight.
	ctxLock, cancelLock := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelLock()
	unlock, err := account.Lock(ctxLock, "codex", map[string]string{"CODEX_HOME": filepath.Join(cfg.DataDir, "agent-auth", "codex", "default")})
	require.NoError(t, err, "host account.Lock must not be held during projected codex app-server RPC")
	unlock()

	// Release the slow RPC and confirm HTTP 200.
	require.NoError(t, os.WriteFile(rpcRelease, []byte("go"), 0o600))
	select {
	case code := <-done:
		require.Equal(t, 200, code)
	case <-time.After(5 * time.Second):
		t.Fatal("quota request did not complete after releasing RPC")
	}
}

func TestTransportQuotaCustomACPNpxCodexProjectedWithoutHostLock(t *testing.T) {
	root := t.TempDir()
	codexHomeLog := filepath.Join(root, "codex-home.log")
	rpcStarted := filepath.Join(root, "rpc-started")
	rpcRelease := filepath.Join(root, "rpc-release")
	fakeCodex := filepath.Join(root, "fake-codex-npx.sh")
	script := `#!/bin/sh
if [ -n "${IM_XIAOMING_HOST_CODEX_HOME:-}" ] || [ -n "${IM_XIAOMING_CODEX_PROJECTED:-}" ]; then
  exit 3
fi
if [ -f "$CODEX_HOME/auth.json" ] && grep -q 'host-only' "$CODEX_HOME/auth.json"; then
  exit 2
fi
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' "$CODEX_HOME" >> "` + codexHomeLog + `"
      touch "` + rpcStarted + `"
      i=0
      while [ ! -f "` + rpcRelease + `" ] && [ "$i" -lt 200 ]; do
        sleep 0.02
        i=$((i + 1))
      done
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":18,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
    *"account/rateLimitResetCredit/consume"*)
      printf '%s\n' "$CODEX_HOME" >> "` + codexHomeLog + `"
      printf '%s\n' '{"id":2,"result":{"outcome":"reset"}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)
	hostHome := filepath.Join(root, "host-home")
	t.Setenv("HOME", hostHome)
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(`{"tokens":{"access_token":"quota-access","refresh_token":"host-only"}}`), 0o600))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.NonAdminAuthPolicy = "shared-ro"
	cfg.BootstrapPass = "test-admin-npx"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	seedQuotaAccount(t, cfg, "default", "admin-access")
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	member := &store.UserRecord{Username: "member-npx", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}}
	require.NoError(t, c.Control.CreateUser(member))
	require.NoError(t, c.Control.SaveToken("admin-npx-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-npx-tok", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID:      "codex-npx-custom",
		Name:    "Codex via npx",
		Backend: "custom-acp",
		Command: "npx",
		Args:    []string{"-y", "@agentclientprotocol/codex-acp@latest"},
		Enabled: true,
	}))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/query/account-quota?provider=custom-acp&agentId=codex-npx-custom", nil)
		req.AddCookie(&http.Cookie{Name: "imx_session", Value: "member-npx-tok"})
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		done <- res
	}()

	require.Eventually(t, func() bool {
		_, err := os.Stat(rpcStarted)
		return err == nil
	}, 3*time.Second, 10*time.Millisecond)

	// Host account.Lock must NOT be held during the projected custom-acp npx Codex RPC.
	ctxLock, cancelLock := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelLock()
	unlock, err := account.Lock(ctxLock, "codex", map[string]string{"CODEX_HOME": filepath.Join(cfg.DataDir, "agent-auth", "codex", "default")})
	require.NoError(t, err, "host account.Lock must not be held during custom-acp npx Codex quota RPC")
	unlock()

	require.NoError(t, os.WriteFile(rpcRelease, []byte("go"), 0o600))
	var memberRes *httptest.ResponseRecorder
	select {
	case memberRes = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("custom-acp npx Codex quota query timed out")
	}
	require.Equal(t, 200, memberRes.Code)
	require.NotContains(t, memberRes.Body.String(), "resetCards")

	// Also verify HandleConsumeAccountQuotaResetCard projects the custom-acp npx Codex agent.
	consumeReq := httptest.NewRequest(http.MethodPost, "/api/account-quota/reset-card/consume", strings.NewReader(`{"provider":"custom-acp","agentId":"codex-npx-custom","cardId":"card-1"}`))
	consumeReq.AddCookie(&http.Cookie{Name: "imx_session", Value: "admin-npx-tok"})
	consumeRes := httptest.NewRecorder()
	c.Handler().ServeHTTP(consumeRes, consumeReq)
	require.Equal(t, 200, consumeRes.Code)

	rawHomes, err := os.ReadFile(codexHomeLog)
	require.NoError(t, err)
	homes := strings.Fields(string(rawHomes))
	require.GreaterOrEqual(t, len(homes), 2)
	memberRuntimeRoot := filepath.Join(cfg.DataDir, "runtime", member.Username)
	for _, h := range homes {
		require.NotEqual(t, hostCodex, h)
		require.False(t, strings.HasPrefix(filepath.Clean(h)+string(os.PathSeparator), filepath.Clean(memberRuntimeRoot)+string(os.PathSeparator)))
		authBytes, readErr := os.ReadFile(filepath.Join(h, "auth.json"))
		require.NoError(t, readErr)
		require.NotContains(t, string(authBytes), "host-only")
	}
}
