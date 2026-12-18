package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/store"
)

func apiJSONRequest(t *testing.T, h http.Handler, method, path, cookie string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func loginTestCookie(t *testing.T, h http.Handler, username, password string) string {
	t.Helper()
	rec := apiJSONRequest(t, h, http.MethodPost, "/api/auth/login", "", map[string]string{
		"username": username,
		"password": password,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, c := range rec.Result().Cookies() {
		if c.Name == "imx_session" {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("missing session cookie")
	return ""
}

func TestScheduleHTTPIntegration(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.WorkspaceBaseDir = filepath.Join(dir, "workspaces")
	cfg.BootstrapAdmin = "admin"
	cfg.BootstrapPass = "admin-pass-123"
	cfg.PrivacyEnabled = false
	cfg.SandboxMode = "auto"
	cfg.AllowUnsandboxedNonAdmin = true
	cfg.StudioAgentBin = "/bin/true"

	c, err := Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	h := c.Handler()
	adminCookie := loginTestCookie(t, h, "admin", "admin-pass-123")

	// Create a non-admin member to verify command execution and isolation.
	rec := apiJSONRequest(t, h, http.MethodPost, "/api/cmd", adminCookie, map[string]any{
		"type": "admin.user.create",
		"payload": map[string]any{
			"username":    "member1",
			"password":    "member-pass-123",
			"displayName": "Member 1",
			"role":        "user",
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	memberCookie := loginTestCookie(t, h, "member1", "member-pass-123")

	t.Run("personal agenda survives refresh and rejects stale writes", func(t *testing.T) {
		issue := func(kind string, payload any) *httptest.ResponseRecorder {
			return apiJSONRequest(t, h, http.MethodPost, "/api/cmd", memberCookie, map[string]any{"type": kind, "payload": payload})
		}
		input := agenda.Command{RequestID: "create-agenda", Item: agenda.Item{Title: "meeting", Schedule: agenda.Schedule{Timezone: "Asia/Shanghai", Slot: agenda.Slot{Start: "2030-01-02T15:00"}}}}
		created := issue("agenda.save", input)
		require.Equal(t, http.StatusOK, created.Code, created.Body.String())
		var result struct {
			Receipt agenda.Receipt `json:"receipt"`
		}
		require.NoError(t, json.Unmarshal(created.Body.Bytes(), &result))
		require.NotEmpty(t, result.Receipt.ItemID)
		move := agenda.Command{ItemID: result.Receipt.ItemID, Version: result.Receipt.Version, Operation: "move", Slot: agenda.Slot{Start: "2030-01-04T15:00"}, RequestID: "postpone"}
		require.Equal(t, http.StatusOK, issue("agenda.occurrence", move).Code)
		move.RequestID = "stale"
		require.Equal(t, http.StatusConflict, issue("agenda.occurrence", move).Code)
		window := "/api/query/agenda?from=2030-01-01T00:00:00Z&until=2030-01-06T00:00:00Z&snapshot=1"
		own := apiJSONRequest(t, h, http.MethodGet, window, memberCookie, nil)
		require.Equal(t, http.StatusOK, own.Code, own.Body.String())
		require.Contains(t, own.Body.String(), "2030-01-04T07:00:00Z")
		require.NotContains(t, own.Body.String(), "2030-01-02")
		other := apiJSONRequest(t, h, http.MethodGet, window, adminCookie, nil)
		require.Equal(t, http.StatusOK, other.Code)
		require.NotContains(t, other.Body.String(), result.Receipt.ItemID)
	})

	// Preview cron schedule.
	rec = apiJSONRequest(t, h, http.MethodGet, "/api/query/schedule/preview?scheduleKind=cron&cronExpr=30+8+*+*+*&timezone=Asia/Shanghai", memberCookie, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var prevResp struct {
		NextRuns []string `json:"nextRuns"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &prevResp))
	require.Len(t, prevResp.NextRuns, 3)

	// Non-admin creates a command backup job and runs it manually.
	rec = apiJSONRequest(t, h, http.MethodPost, "/api/cmd", memberCookie, map[string]any{
		"type": "schedule.upsert",
		"payload": map[string]any{
			"name":         "工作区测试备份",
			"enabled":      true,
			"scheduleKind": "cron",
			"cronExpr":     "0 2 * * *",
			"timezone":     "Asia/Shanghai",
			"executorKind": "command",
			"payload": map[string]any{
				"mode":    "shell",
				"command": "echo backup-ok",
			},
			// Old clients may still submit a channel. It must be ignored.
			"delivery": map[string]string{"channelId": "legacy", "when": "always"},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var jobResp struct {
		OK  bool                     `json:"ok"`
		Job store.ScheduledJobRecord `json:"job"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &jobResp))
	require.True(t, jobResp.OK)
	require.NotEmpty(t, jobResp.Job.ID)
	require.NotContains(t, rec.Body.String(), `"delivery"`)

	// Trigger manual run and wait for completion.
	rec = apiJSONRequest(t, h, http.MethodPost, "/api/cmd", memberCookie, map[string]any{
		"type":    "schedule.run_now",
		"payload": map[string]any{"jobId": jobResp.Job.ID},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Eventually(t, func() bool {
		q := apiJSONRequest(t, h, http.MethodGet, "/api/query/schedule/runs?jobId="+jobResp.Job.ID, memberCookie, nil)
		if q.Code != http.StatusOK {
			return false
		}
		var out struct {
			Runs []store.ScheduledRunRecord `json:"runs"`
		}
		if err := json.Unmarshal(q.Body.Bytes(), &out); err != nil || len(out.Runs) == 0 {
			return false
		}
		if !c.Sandbox.CanIsolate() {
			return out.Runs[0].Status == store.RunStatusFailed && strings.Contains(out.Runs[0].ErrorText, "sandbox unavailable")
		}
		return out.Runs[0].Status == store.RunStatusSucceeded && out.Runs[0].OutputSummary == "backup-ok"
	}, 5*time.Second, 40*time.Millisecond)

	// The admin's own task list excludes the member's job.
	rec = apiJSONRequest(t, h, http.MethodGet, "/api/query/schedules", adminCookie, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var overview map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &overview))
	require.NotContains(t, overview, "channels")
	require.NotContains(t, overview, "templates")
	require.NotContains(t, overview, "smtpPresets")
	require.JSONEq(t, "[]", string(overview["jobs"]))

	// Admin cannot delete member1's job via tenant endpoint.
	rec = apiJSONRequest(t, h, http.MethodPost, "/api/cmd", adminCookie, map[string]any{
		"type":    "schedule.delete",
		"payload": map[string]any{"jobId": jobResp.Job.ID},
	})
	require.Equal(t, http.StatusNotFound, rec.Code)

	// Member toggles and deletes their own job cleanly.
	rec = apiJSONRequest(t, h, http.MethodPost, "/api/cmd", memberCookie, map[string]any{
		"type":    "schedule.toggle",
		"payload": map[string]any{"jobId": jobResp.Job.ID, "enabled": false},
	})
	require.Equal(t, http.StatusOK, rec.Code)

	rec = apiJSONRequest(t, h, http.MethodPost, "/api/cmd", memberCookie, map[string]any{
		"type":    "schedule.delete",
		"payload": map[string]any{"jobId": jobResp.Job.ID},
	})
	require.Equal(t, http.StatusOK, rec.Code)
}
