package transport_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/store"
)

func TestTransportAdminUsageAuthorizationAndAggregation(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "workspaces")
	cfg.BootstrapPass = "test-admin-usage"
	cfg.StudioAgentBin = filepath.Join(root, "unused-studio")
	cfg.PrivacyEnabled = false
	cfg.AdminProjectsDir = ""
	cfg.ManagedCodexAccountsDir = ""
	c, err := app.Build(cfg)
	require.NoError(t, err)
	t.Cleanup(c.Close)

	admin, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	member := &store.UserRecord{Username: "member-u", PasswordHash: "unused", Role: "user", AllowedAgents: []string{"*"}, QuotaLimitDay: 5}
	require.NoError(t, c.Control.CreateUser(member))
	require.NoError(t, c.Control.SaveToken("admin-tok", admin.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.SaveToken("member-tok", member.ID, time.Now().Add(time.Hour)))
	require.NoError(t, c.Control.UpsertAgent(&store.AgentRecord{
		ID: "codex-shared", Name: "Codex Shared", Backend: "codex", Enabled: true, Command: "/usr/bin/true",
	}))

	now := time.Now().UTC()
	usageEvent := func(ts time.Time, model string, cost float64, in, out int64) journal.BatchEvent {
		return journal.BatchEvent{
			Kind:        journal.EventUsageRecorded,
			WorkspaceID: "ws",
			ThreadID:    "th",
			ActorID:     "codex-shared",
			Timestamp:   ts,
			Payload: map[string]any{
				"model":          model,
				"costUsd":        cost,
				"costSource":     journal.UsageCostReported,
				"inputTokens":    in,
				"outputTokens":   out,
				"tokensReported": true,
			},
		}
	}
	_, err = c.Journal.AppendBatchForUser(member.ID, []journal.BatchEvent{
		usageEvent(now.Add(-2*time.Hour), "gpt-5", 1.25, 100, 20),
		usageEvent(now.Add(-3*24*time.Hour), "gpt-5", 4.0, 400, 80),
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendBatchForUser(admin.ID, []journal.BatchEvent{
		usageEvent(now.Add(-time.Hour), "claude-sonnet", 0.5, 10, 5),
	})
	require.NoError(t, err)

	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader(""))
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "imx_session", Value: token})
		}
		res := httptest.NewRecorder()
		c.Handler().ServeHTTP(res, req)
		return res
	}

	// Only authenticated administrators may read cross-tenant usage.
	require.Equal(t, 401, get("/api/query/admin/usage", "").Code)
	require.Equal(t, 403, get("/api/query/admin/usage", "member-tok").Code)
	require.Equal(t, 400, get("/api/query/admin/usage?range=90d", "admin-tok").Code)

	res := get("/api/query/admin/usage", "admin-tok")
	require.Equal(t, 200, res.Code)
	require.Equal(t, "no-store", res.Header().Get("Cache-Control"))

	// The aggregate must never carry journal payloads, prompts or message content.
	body := res.Body.String()
	for _, forbidden := range []string{"payload", "prompt", "text", "threadId", "workspaceRoot", "passwordHash"} {
		require.NotContains(t, strings.ToLower(body), strings.ToLower(forbidden))
	}

	var rep struct {
		Range  string `json:"range"`
		Totals struct {
			CostUSD float64 `json:"costUsd"`
			Turns   int64   `json:"turns"`
		} `json:"totals"`
		Users []struct {
			Username string `json:"username"`
			Totals   struct {
				CostUSD      float64 `json:"costUsd"`
				InputTokens  int64   `json:"inputTokens"`
				OutputTokens int64   `json:"outputTokens"`
				Turns        int64   `json:"turns"`
			} `json:"totals"`
			ByAgent []struct {
				Key  string `json:"key"`
				Name string `json:"name"`
			} `json:"byAgent"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &rep))
	require.Equal(t, "24h", rep.Range)
	require.Len(t, rep.Users, 2)
	require.InDelta(t, 1.75, rep.Totals.CostUSD, 1e-9, "the 3-day-old turn stays outside the 24h window")
	require.Equal(t, int64(2), rep.Totals.Turns)

	// Users are ranked by cost; agent names are resolved from the control store.
	require.Equal(t, "member-u", rep.Users[0].Username)
	require.InDelta(t, 1.25, rep.Users[0].Totals.CostUSD, 1e-9)
	require.Equal(t, int64(120), rep.Users[0].Totals.InputTokens+rep.Users[0].Totals.OutputTokens)
	require.Len(t, rep.Users[0].ByAgent, 1)
	require.Equal(t, "codex-shared", rep.Users[0].ByAgent[0].Key)
	require.Equal(t, "Codex Shared", rep.Users[0].ByAgent[0].Name)
	require.Equal(t, cfg.BootstrapAdmin, rep.Users[1].Username)

	// A wider window picks up the older turn without re-reading anything else.
	week := get("/api/query/admin/usage?range=7d", "admin-tok")
	require.Equal(t, 200, week.Code)
	var weekRep struct {
		Range  string `json:"range"`
		Totals struct {
			CostUSD float64 `json:"costUsd"`
			Turns   int64   `json:"turns"`
		} `json:"totals"`
	}
	require.NoError(t, json.Unmarshal(week.Body.Bytes(), &weekRep))
	require.Equal(t, "7d", weekRep.Range)
	require.InDelta(t, 5.75, weekRep.Totals.CostUSD, 1e-9)
	require.Equal(t, int64(3), weekRep.Totals.Turns)
}
