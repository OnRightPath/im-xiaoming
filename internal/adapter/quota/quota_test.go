package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/account"
)

func TestParseCodexRateLimitLine(t *testing.T) {
	line := []byte(`{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":25,"resetsAt":1764900000,"windowDurationMins":300},"secondary":{"usedPercent":40,"resetsAt":1765500000,"windowDurationMins":10080}},"rateLimitResetCredits":{"availableCount":2,"credits":[{"id":"card-later","resetType":"codexRateLimits","status":"available","grantedAt":1764800000,"expiresAt":1766000000,"title":"Full reset (Weekly + 5 hr)","description":"Free reset"},{"id":"card-sooner","resetType":"codexRateLimits","status":"available","grantedAt":1764700000,"expiresAt":1765200000,"title":"Full reset (Weekly + 5 hr)"},{"id":"card-used","resetType":"codexRateLimits","status":"redeemed","grantedAt":1764600000,"expiresAt":1765100000}]}}}`)
	res, matched, err := parseCodexRateLimitLine(line)
	require.NoError(t, err)
	require.True(t, matched)
	require.Len(t, res.Groups, 1)
	require.NotNil(t, res.Groups[0].FiveHour)
	require.InDelta(t, 75.0, res.Groups[0].FiveHour.Remaining, 1e-6)
	require.NotNil(t, res.Groups[0].Week)
	require.InDelta(t, 60.0, res.Groups[0].Week.Remaining, 1e-6)
	require.NotNil(t, res.ResetCards)
	require.Equal(t, "available", res.ResetCards.State)
	require.Equal(t, 2, res.ResetCards.AvailableCount)
	require.Len(t, res.ResetCards.Cards, 2)
	require.Equal(t, "card-sooner", res.ResetCards.Cards[0].ID)
	require.Equal(t, "card-later", res.ResetCards.Cards[1].ID)
	require.True(t, res.ResetCards.Cards[0].Consumable)
	require.NotEmpty(t, res.ResetCards.Cards[0].ExpiresAt)
}

func TestParseCodexRateLimitLineWithoutResetCredits(t *testing.T) {
	line := []byte(`{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":10,"resetsAt":1764900000,"windowDurationMins":300}}}}`)
	res, matched, err := parseCodexRateLimitLine(line)
	require.NoError(t, err)
	require.True(t, matched)
	require.NotNil(t, res.ResetCards)
	require.Equal(t, "available", res.ResetCards.State)
	require.Equal(t, 0, res.ResetCards.AvailableCount)
	require.Empty(t, res.ResetCards.Cards)
}

func TestParseCodexConsumeResetCardLine(t *testing.T) {
	cases := []struct {
		line    string
		outcome string
	}{
		{`{"id":2,"result":{"outcome":"reset"}}`, "reset"},
		{`{"id":2,"result":{"outcome":"nothingToReset"}}`, "nothing_to_reset"},
		{`{"id":2,"result":{"outcome":"noCredit"}}`, "no_credit"},
		{`{"id":2,"result":{"outcome":"alreadyRedeemed"}}`, "already_redeemed"},
	}
	for _, tc := range cases {
		res, matched, err := parseCodexConsumeResetCardLine([]byte(tc.line))
		require.NoError(t, err)
		require.True(t, matched)
		require.Equal(t, tc.outcome, res.Outcome)
		require.NotEmpty(t, res.Message)
	}

	_, matched, err := parseCodexConsumeResetCardLine([]byte(`{"id":2,"error":{"code":-32001,"message":"denied"}}`))
	require.True(t, matched)
	require.EqualError(t, err, "denied")
}

func TestParseAntigravityUsageJSON(t *testing.T) {
	raw := []byte(`{"command":{"data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.82,"reset_time":"2026-12-05T12:00:00Z"},{"window":"weekly","remaining_fraction":0.65}]}]}}}`)
	res, err := parseAntigravityUsageJSON(raw)
	require.NoError(t, err)
	require.Len(t, res.Groups, 1)
	require.Equal(t, "Gemini", res.Groups[0].Name)
	require.InDelta(t, 82.0, res.Groups[0].FiveHour.Remaining, 1e-6)
	require.InDelta(t, 65.0, res.Groups[0].Week.Remaining, 1e-6)
	require.Nil(t, res.ResetCards)
}

func TestParseKimiUsageJSON(t *testing.T) {
	raw := []byte(`{"data":{"kind":"ok","quota":{"usages":{"limit5h":{"usedRatio":0.18,"resetAt":"2026-12-05T12:00:00Z"},"limit7d":{"usedRatio":0.33}}}}}`)
	res, err := parseKimiUsageJSON(raw)
	require.NoError(t, err)
	require.Len(t, res.Groups, 1)
	require.InDelta(t, 82.0, res.Groups[0].FiveHour.Remaining, 1e-6)
	require.InDelta(t, 67.0, res.Groups[0].Week.Remaining, 1e-6)
	require.Nil(t, res.ResetCards)
}

func TestInferProvider(t *testing.T) {
	require.Equal(t, "minimax", InferProvider("custom-acp", "custom-acp-3c43383b", "MiniMax Code", "/home/u/.local/bin/mcode"))
	require.Equal(t, "minimax", InferProvider("", "mcode", "", ""))
	require.Equal(t, "codex", InferProvider("codex", "codex-d4c750f2", "Codex gmail", ""))
	require.Equal(t, "codex", InferProvider("acp", "custom-1", "Custom", "/usr/local/bin/codex-acp"))
	require.Equal(t, "antigravity", InferProvider("", "agy", "", ""))
	require.Equal(t, "kimi", InferProvider("", "kimi", "", ""))
}

func TestParseMiniMaxAPIKeyFromYAML(t *testing.T) {
	yaml := `
logLevel: info
minimax_api:
  apiKey: "sk-cp-secret-123" # comment
minimaxModelSource: minimax_api_key
provider:
  minimax:
    options:
      apiKey: sk-other
`
	require.Equal(t, "sk-cp-secret-123", parseMiniMaxAPIKeyFromYAML(yaml))
}

func TestParseMiniMaxRemainsJSON(t *testing.T) {
	raw := []byte(`{"model_remains":[{"model_name":"video","end_time":1797091200000,"current_interval_remaining_percent":100,"current_weekly_remaining_percent":100},{"model_name":"general","end_time":1797058800000,"weekly_end_time":1797177600000,"current_interval_status":1,"current_interval_remaining_percent":88,"current_weekly_status":1,"current_weekly_remaining_percent":74}],"base_resp":{"status_code":0,"status_msg":"success"}}`)
	g, err := parseMiniMaxRemainsJSON(raw)
	require.NoError(t, err)
	require.NotNil(t, g.FiveHour)
	require.InDelta(t, 88.0, g.FiveHour.Remaining, 1e-6)
	require.Equal(t, time.UnixMilli(1797058800000).UTC().Format(time.RFC3339), g.FiveHour.ResetAt)
	require.NotNil(t, g.Week)
	require.InDelta(t, 74.0, g.Week.Remaining, 1e-6)
	require.Equal(t, time.UnixMilli(1797177600000).UTC().Format(time.RFC3339), g.Week.ResetAt)
}

func TestMiniMaxQuotaReadAndConsume(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	usedPayload := map[string]string{}
	remainingAfterConsume := 55.0
	cardConsumed := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/openplatform/coding_plan/remains":
			require.Equal(t, "Bearer sk-cp-test", r.Header.Get("Authorization"))
			rem := remainingAfterConsume
			if cardConsumed {
				rem = 100
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model_remains": []map[string]any{{
					"model_name":                         "general",
					"end_time":                           now.Add(2 * time.Hour).UnixMilli(),
					"weekly_end_time":                    now.Add(48 * time.Hour).UnixMilli(),
					"current_interval_status":            1,
					"current_interval_remaining_percent": rem,
					"current_weekly_status":              1,
					"current_weekly_remaining_percent":   90,
				}},
				"base_resp": map[string]any{"status_code": 0},
			})
		case "/backend/account/reset_card/list":
			require.Equal(t, "Bearer mmoat_live_token", r.Header.Get("Authorization"))
			cards := []map[string]any{}
			if !cardConsumed {
				cards = append(cards,
					map[string]any{
						"card_id":     "c-expired",
						"expire_time": now.Add(-time.Hour).UnixMilli(),
						"create_time": now.Add(-48 * time.Hour).UnixMilli(),
						"source_type": "mcode_signin",
						"out_biz_no":  "secret-expired",
					},
					map[string]any{
						"card_id":     "c-later",
						"expire_time": now.Add(72 * time.Hour).UnixMilli(),
						"create_time": now.Add(-12 * time.Hour).UnixMilli(),
						"source_type": "mcode_signin",
						"out_biz_no":  "secret-later",
					},
					map[string]any{
						"card_id":     "c-soon",
						"expire_time": now.Add(12 * time.Hour).UnixMilli(),
						"create_time": now.Add(-24 * time.Hour).UnixMilli(),
						"source_type": "mcode_inner_privilege",
						"extra":       "M4发布",
						"out_biz_no":  "secret-biz-no-1",
					},
				)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cards":     cards,
				"total":     len(cards),
				"base_resp": map[string]any{"status_code": 0},
			})
		case "/backend/account/reset_card/use":
			require.Equal(t, "Bearer mmoat_live_token", r.Header.Get("Authorization"))
			require.NoError(t, json.NewDecoder(r.Body).Decode(&usedPayload))
			cardConsumed = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"outcome":   "SUCCESS",
				"base_resp": map[string]any{"status_code": 0},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldClient, oldNow, oldRemains, oldOpen := minimaxHTTPClient, minimaxNow, minimaxRemainsURL, minimaxOpenHost
	t.Cleanup(func() {
		minimaxHTTPClient = oldClient
		minimaxNow = oldNow
		minimaxRemainsURL = oldRemains
		minimaxOpenHost = oldOpen
	})
	minimaxHTTPClient = srv.Client()
	minimaxNow = func() time.Time { return now }
	minimaxRemainsURL = func(string) string { return srv.URL + "/v1/api/openplatform/coding_plan/remains" }
	minimaxOpenHost = func(string) string { return srv.URL }

	// Case 1: API key only -> quota works, resetCards reports auth_required.
	dirOnlyKey := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dirOnlyKey, "config.yaml"), []byte("minimax_api:\n  apiKey: sk-cp-test\n"), 0o600))
	reader := NewReader()
	res1, err := reader.Read(context.Background(), "minimax", "mm-1", map[string]string{"MINIMAX_HOME": dirOnlyKey}, true)
	require.NoError(t, err)
	require.Len(t, res1.Groups, 1)
	require.InDelta(t, 55.0, res1.Groups[0].FiveHour.Remaining, 1e-6)
	require.NotNil(t, res1.ResetCards)
	require.Equal(t, "auth_required", res1.ResetCards.State)
	require.Equal(t, 0, res1.ResetCards.AvailableCount)

	// Case 2: API key + OAuth auth.json -> returns sorted non-expired cards without leaking out_biz_no.
	authDir := filepath.Join(dirOnlyKey, "auth", "prod", "cn", "mcode-public")
	require.NoError(t, os.MkdirAll(authDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(authDir, "auth-state.json"), []byte(`{"status":"authenticated","storeKind":"file","clientId":"mcode-public","generation":3}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(authDir, "auth.json"), []byte(`{"records":{"r1":{"accessToken":"mmoat_live_token","clientId":"mcode-public","generation":3,"expiresAtMs":9999999999999}}}`), 0o600))

	res2, err := reader.Read(context.Background(), "minimax", "mm-1", map[string]string{"MINIMAX_HOME": dirOnlyKey}, true)
	require.NoError(t, err)
	require.NotNil(t, res2.ResetCards)
	require.Equal(t, "available", res2.ResetCards.State)
	require.Equal(t, 2, res2.ResetCards.AvailableCount)
	require.Len(t, res2.ResetCards.Cards, 2)
	require.Equal(t, "c-soon", res2.ResetCards.Cards[0].ID)
	require.Equal(t, "M4发布", res2.ResetCards.Cards[0].Title)
	require.Equal(t, "c-later", res2.ResetCards.Cards[1].ID)
	require.Equal(t, "签到重置卡", res2.ResetCards.Cards[1].Title)

	encoded, err := json.Marshal(res2)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "secret-biz-no-1")
	require.NotContains(t, string(encoded), "mmoat_live_token")

	// Case 3: Consume reset card -> posts exact (source_type, out_biz_no) and refreshes quota to 100%.
	consumed, err := reader.ConsumeResetCard(context.Background(), "minimax", "mm-1", map[string]string{"MINIMAX_HOME": dirOnlyKey}, "c-soon")
	require.NoError(t, err)
	require.Equal(t, "reset", consumed.Outcome)
	require.Equal(t, "mcode_inner_privilege", usedPayload["source_type"])
	require.Equal(t, "secret-biz-no-1", usedPayload["out_biz_no"])
	require.NotNil(t, consumed.Quota)
	require.InDelta(t, 100.0, consumed.Quota.Groups[0].FiveHour.Remaining, 1e-6)
	require.Equal(t, 0, consumed.Quota.ResetCards.AvailableCount)
}

func TestCloneResultIsolatesMutation(t *testing.T) {
	orig := Result{
		Groups: []Group{{FiveHour: &Window{Remaining: 80}}},
		ResetCards: &ResetCards{
			State:          "available",
			AvailableCount: 1,
			CanConsume:     false,
			Cards:          []ResetCard{{ID: "c1", Consumable: true}},
		},
	}
	copied := cloneResult(orig)
	copied.ResetCards.CanConsume = true
	copied.ResetCards.Cards[0].ID = "mutated"
	copied.Groups[0].FiveHour.Remaining = 10

	require.False(t, orig.ResetCards.CanConsume)
	require.Equal(t, "c1", orig.ResetCards.Cards[0].ID)
	require.InDelta(t, 80.0, orig.Groups[0].FiveHour.Remaining, 1e-6)
}

// [T-24] Invalidate and forceRefresh must advance per-key generation so stale in-flight
// probes can never be joined by post-invalidation callers or overwrite fresher cache entries.
func TestReader_InvalidationGenerationPreventsStaleInflightPublish(t *testing.T) {
	r := NewReader()
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32

	r.probeFunc = func(_ context.Context, _ string, _ map[string]string) (Result, error) {
		n := calls.Add(1)
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
			return Result{Groups: []Group{{FiveHour: &Window{Remaining: 20}}}}, nil
		}
		return Result{Groups: []Group{{FiveHour: &Window{Remaining: 100}}}}, nil
	}

	firstDone := make(chan Result, 1)
	go func() {
		res, err := r.Read(context.Background(), "codex", "codex-1", nil, false)
		require.NoError(t, err)
		firstDone <- res
	}()

	<-firstStarted

	// Invalidate while probe 1 is in flight (simulating auth change or reset card consumption).
	r.Invalidate("codex-1")

	// Forced refresh / post-invalidation read must launch probe 2 instead of joining stale probe 1.
	freshRes, err := r.Read(context.Background(), "codex", "codex-1", nil, true)
	require.NoError(t, err)
	require.InDelta(t, 100.0, freshRes.Groups[0].FiveHour.Remaining, 1e-6)

	// Now let stale probe 1 finish; its obsolete generation must NOT overwrite cache!
	close(releaseFirst)
	staleRes := <-firstDone
	require.InDelta(t, 20.0, staleRes.Groups[0].FiveHour.Remaining, 1e-6)

	// Subsequent non-forced cache read must return post-invalidation 100%, not stale 20%.
	cachedRes, err := r.Read(context.Background(), "codex", "codex-1", nil, false)
	require.NoError(t, err)
	require.InDelta(t, 100.0, cachedRes.Groups[0].FiveHour.Remaining, 1e-6)
	require.Equal(t, int32(2), calls.Load(), "cache hit should not invoke a third probe")
}

func TestReader_SingleflightCancelDecoupled(t *testing.T) {
	r := NewReader()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	r.probeFunc = func(ctx context.Context, _ string, _ map[string]string) (Result, error) {
		calls.Add(1)
		close(started)
		select {
		case <-release:
			return Result{Groups: []Group{{FiveHour: &Window{Remaining: 77}}}}, nil
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}

	ctxA, cancelA := context.WithCancel(context.Background())
	errA := make(chan error, 1)
	go func() {
		_, e := r.Read(ctxA, "codex", "codex-shared", nil, false)
		errA <- e
	}()

	<-started

	resB := make(chan Result, 1)
	errB := make(chan error, 1)
	go func() {
		res, e := r.Read(context.Background(), "codex", "codex-shared", nil, false)
		resB <- res
		errB <- e
	}()

	time.Sleep(30 * time.Millisecond)
	cancelA()
	require.ErrorIs(t, <-errA, context.Canceled)

	close(release)
	require.NoError(t, <-errB)
	gotB := <-resB
	require.Len(t, gotB.Groups, 1)
	require.InDelta(t, 77.0, gotB.Groups[0].FiveHour.Remaining, 1e-6)
	require.Equal(t, int32(1), calls.Load())
}

func TestMiniMaxQuotaPaginationTracksRawCount(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/openplatform/coding_plan/remains":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model_remains": []map[string]any{{
					"model_name":                         "general",
					"current_interval_status":            1,
					"current_interval_remaining_percent": 90,
				}},
				"base_resp": map[string]any{"status_code": 0},
			})
		case "/backend/account/reset_card/list":
			page := r.URL.Query().Get("page")
			cards := make([]map[string]any, 0, minimaxResetCardPerPage)
			for i := 0; i < minimaxResetCardPerPage; i++ {
				exp := now.Add(24 * time.Hour).UnixMilli()
				if i == 0 {
					// One expired card per page so filtered len(rawCards) < 100 while seenRaw == 100.
					exp = now.Add(-time.Hour).UnixMilli()
				}
				cards = append(cards, map[string]any{
					"card_id":     fmt.Sprintf("p%s-%d", page, i),
					"expire_time": exp,
					"create_time": now.Add(-2 * time.Hour).UnixMilli(),
					"source_type": "mcode_signin",
					"out_biz_no":  fmt.Sprintf("biz-%s-%d", page, i),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cards":     cards,
				"total":     125,
				"base_resp": map[string]any{"status_code": 0},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldClient, oldNow, oldRemains, oldOpen := minimaxHTTPClient, minimaxNow, minimaxRemainsURL, minimaxOpenHost
	t.Cleanup(func() {
		minimaxHTTPClient = oldClient
		minimaxNow = oldNow
		minimaxRemainsURL = oldRemains
		minimaxOpenHost = oldOpen
	})
	minimaxHTTPClient = srv.Client()
	minimaxNow = func() time.Time { return now }
	minimaxRemainsURL = func(string) string { return srv.URL + "/v1/api/openplatform/coding_plan/remains" }
	minimaxOpenHost = func(string) string { return srv.URL }

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("minimax_api:\n  apiKey: sk-cp-test\n"), 0o600))
	authDir := filepath.Join(dir, "auth", "prod", "cn", "mcode-public")
	require.NoError(t, os.MkdirAll(authDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(authDir, "auth-state.json"), []byte(`{"status":"authenticated","storeKind":"file","clientId":"mcode-public"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(authDir, "auth.json"), []byte(`{"records":{"r1":{"accessToken":"tok","clientId":"mcode-public","expiresAtMs":9999999999999}}}`), 0o600))

	res, err := readMiniMaxQuota(context.Background(), map[string]string{"MINIMAX_HOME": dir})
	require.NoError(t, err)
	require.NotNil(t, res.ResetCards)
	require.Len(t, res.ResetCards.Cards, 95)
	require.Equal(t, 125, res.ResetCards.AvailableCount)
}

func TestMergeEnvStripsInternalMarkers(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		account.HostCodexHomeEnv + "=/host/codex",
		account.CodexProjectedEnv + "=1",
		"CODEX_HOME=/old/codex",
	}
	merged := mergeEnv(base, map[string]string{
		"CODEX_HOME":              "/projected/codex",
		account.HostCodexHomeEnv:  "/host/codex-override",
		account.CodexProjectedEnv: "1",
		"EXTRA_KEY":               "ok",
	})
	require.Contains(t, merged, "PATH=/usr/bin")
	require.Contains(t, merged, "CODEX_HOME=/projected/codex")
	require.Contains(t, merged, "EXTRA_KEY=ok")
	for _, kv := range merged {
		require.NotContains(t, kv, account.HostCodexHomeEnv+"=")
		require.NotContains(t, kv, account.CodexProjectedEnv+"=")
		require.NotEqual(t, "CODEX_HOME=/old/codex", kv)
	}

	// Internal markers in base are stripped even when overrides is empty.
	stripped := mergeEnv(base, nil)
	for _, kv := range stripped {
		require.NotContains(t, kv, account.HostCodexHomeEnv+"=")
		require.NotContains(t, kv, account.CodexProjectedEnv+"=")
	}
}

func TestReader_ReadWithEnvLazyOnCacheMissAndSingleflight(t *testing.T) {
	r := NewReader()
	var prepCalls atomic.Int32
	var probeCalls atomic.Int32
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})

	r.probeFunc = func(_ context.Context, _ string, env map[string]string) (Result, error) {
		n := probeCalls.Add(1)
		if n == 1 {
			close(probeStarted)
			<-releaseProbe
		}
		require.Equal(t, "/projected/codex", env["CODEX_HOME"])
		return Result{Groups: []Group{{FiveHour: &Window{Remaining: 85}}}}, nil
	}

	prepare := func(context.Context) (map[string]string, error) {
		prepCalls.Add(1)
		return map[string]string{"CODEX_HOME": "/projected/codex"}, nil
	}

	// Unsupported provider fails before calling prepareEnv.
	_, err := r.ReadWithEnv(context.Background(), "unknown", "u1", false, prepare)
	require.Error(t, err)
	require.Equal(t, int32(0), prepCalls.Load())

	// Concurrent cold requests coalesce into a single prepareEnv + probe call.
	var wg sync.WaitGroup
	errs := make([]error, 4)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, errs[0] = r.ReadWithEnv(context.Background(), "codex", "codex-lazy", false, prepare)
	}()
	<-probeStarted
	for i := 1; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = r.ReadWithEnv(context.Background(), "codex", "codex-lazy", false, prepare)
		}(i)
	}
	time.Sleep(25 * time.Millisecond)
	close(releaseProbe)
	wg.Wait()
	for _, e := range errs {
		require.NoError(t, e)
	}
	require.Equal(t, int32(1), prepCalls.Load())
	require.Equal(t, int32(1), probeCalls.Load())

	// Cache hits must NEVER re-invoke prepareEnv.
	for i := 0; i < 3; i++ {
		res, err := r.ReadWithEnv(context.Background(), "codex", "codex-lazy", false, prepare)
		require.NoError(t, err)
		require.InDelta(t, 85.0, res.Groups[0].FiveHour.Remaining, 1e-6)
	}
	require.Equal(t, int32(1), prepCalls.Load())
	require.Equal(t, int32(1), probeCalls.Load())

	// Forced refresh invokes prepareEnv and probe again.
	_, err = r.ReadWithEnv(context.Background(), "codex", "codex-lazy", true, prepare)
	require.NoError(t, err)
	require.Equal(t, int32(2), prepCalls.Load())
	require.Equal(t, int32(2), probeCalls.Load())

	// Failed prepareEnv is not cached; subsequent attempt retries and succeeds.
	prepErr := errors.New("prepare failed")
	_, err = r.ReadWithEnv(context.Background(), "codex", "codex-err", false, func(context.Context) (map[string]string, error) {
		return nil, prepErr
	})
	require.ErrorIs(t, err, prepErr)
	res, err := r.ReadWithEnv(context.Background(), "codex", "codex-err", false, prepare)
	require.NoError(t, err)
	require.InDelta(t, 85.0, res.Groups[0].FiveHour.Remaining, 1e-6)
}

func TestReader_ProjectedCodexSkipsHostLockWhileUnprojectedLocks(t *testing.T) {
	root := t.TempDir()
	hostDir := filepath.Join(root, "host-codex")
	projectedDir := filepath.Join(root, "projected-codex")
	require.NoError(t, os.MkdirAll(hostDir, 0o700))
	require.NoError(t, os.MkdirAll(projectedDir, 0o700))

	fakeCodex := filepath.Join(root, "fake-codex.sh")
	script := `#!/bin/sh
if [ -n "${IM_XIAOMING_HOST_CODEX_HOME:-}" ] || [ -n "${IM_XIAOMING_CODEX_PROJECTED:-}" ]; then
  exit 3
fi
while IFS= read -r line; do
  case "$line" in
    *"account/rateLimits/read"*)
      printf '%s\n' '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":20,"resetsAt":1764900000,"windowDurationMins":300}}}}'
      exit 0
      ;;
    *"account/rateLimitResetCredit/consume"*)
      printf '%s\n' '{"id":2,"result":{"outcome":"reset"}}'
      exit 0
      ;;
  esac
done
`
	require.NoError(t, os.WriteFile(fakeCodex, []byte(script), 0o755))
	t.Setenv("CODEX_PATH", fakeCodex)

	// Hold the host account.Lock to simulate a concurrent host token refresh / chat startup.
	unlock, err := account.Lock(context.Background(), "codex", map[string]string{"CODEX_HOME": hostDir})
	require.NoError(t, err)
	unlocked := false
	defer func() {
		if !unlocked {
			unlock()
		}
	}()

	reader := NewReader()
	projectedEnv := map[string]string{
		"CODEX_HOME":              projectedDir,
		account.HostCodexHomeEnv:  hostDir,
		account.CodexProjectedEnv: "1",
	}

	// Projected Read must NOT block on the held host account.Lock.
	ctxRead, cancelRead := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelRead()
	res, err := reader.Read(ctxRead, "codex", "codex-proj", projectedEnv, true)
	require.NoError(t, err)
	require.Len(t, res.Groups, 1)
	require.InDelta(t, 80.0, res.Groups[0].FiveHour.Remaining, 1e-6)

	// Projected ConsumeResetCard must also NOT block on the held host account.Lock.
	ctxConsume, cancelConsume := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelConsume()
	consumed, err := reader.ConsumeResetCard(ctxConsume, "codex", "codex-proj", projectedEnv, "card-1")
	require.NoError(t, err)
	require.Equal(t, "reset", consumed.Outcome)
	require.NotNil(t, consumed.Quota)

	// Unprojected direct Codex Read MUST still serialize on host account.Lock.
	ctxDirect, cancelDirect := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelDirect()
	_, err = reader.Read(ctxDirect, "codex", "codex-direct", map[string]string{"CODEX_HOME": hostDir}, true)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Releasing host account.Lock allows the in-flight unprojected Codex Read to complete cleanly.
	unlock()
	unlocked = true
	resDirect, err := reader.Read(context.Background(), "codex", "codex-direct", map[string]string{"CODEX_HOME": hostDir}, false)
	require.NoError(t, err)
	require.Len(t, resDirect.Groups, 1)
	require.InDelta(t, 80.0, resDirect.Groups[0].FiveHour.Remaining, 1e-6)
}
