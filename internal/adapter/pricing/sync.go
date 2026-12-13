package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/store"
)

const defaultBaseURL = "https://llmapiprices.xyz"

var (
	llmApiBundleRe = regexp.MustCompile(`src="(/assets/app-[^"]+\.js)"`)
	llmApiEntryRe  = regexp.MustCompile(`\{id:"([^"]+)",name:"([^"]+)",provider:"([^"]+)",inputPrice:([0-9.eE+-]+),outputPrice:([0-9.eE+-]+)`)
)

// DefaultCatalog holds the snapshot from https://llmapiprices.xyz/ plus im 小明 model aliases.
var DefaultCatalog = []*store.PricingRecord{
	{ModelPattern: "gpt-6.1-sol", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "gpt-6.1-terra", InputPerM: 2.5, OutputPerM: 15.0, CachePerM: 0.25},
	{ModelPattern: "gpt-6-sol", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "gpt-6-astra", InputPerM: 10.0, OutputPerM: 50.0, CachePerM: 1.0},
	{ModelPattern: "gpt-6-luna", InputPerM: 0.1, OutputPerM: 0.5, CachePerM: 0.01},
	{ModelPattern: "gpt-5.6-sol", InputPerM: 5.0, OutputPerM: 30.0, CachePerM: 0.5},
	{ModelPattern: "gpt-5.6-terra", InputPerM: 2.5, OutputPerM: 15.0, CachePerM: 0.25},
	{ModelPattern: "gpt-5.6-luna", InputPerM: 1.0, OutputPerM: 6.0, CachePerM: 0.1},
	{ModelPattern: "gpt-5.5-pro", InputPerM: 30.0, OutputPerM: 180.0, CachePerM: 3.0},
	{ModelPattern: "gpt-5.5", InputPerM: 5.0, OutputPerM: 30.0, CachePerM: 0.5},
	{ModelPattern: "gpt-5.4", InputPerM: 2.5, OutputPerM: 15.0, CachePerM: 0.25},
	{ModelPattern: "gpt-5.4-pro", InputPerM: 30.0, OutputPerM: 180.0, CachePerM: 3.0},
	{ModelPattern: "gpt-5.4-mini", InputPerM: 0.75, OutputPerM: 4.5, CachePerM: 0.075},
	{ModelPattern: "gpt-5.4-nano", InputPerM: 0.2, OutputPerM: 1.25, CachePerM: 0.02},
	{ModelPattern: "gpt-5.3-codex", InputPerM: 1.75, OutputPerM: 14.0, CachePerM: 0.175},
	{ModelPattern: "gpt-5.3-codex-spark", InputPerM: 1.75, OutputPerM: 14.0, CachePerM: 0.175},
	{ModelPattern: "gpt-5.2", InputPerM: 1.75, OutputPerM: 14.0, CachePerM: 0.175},
	{ModelPattern: "gpt-5.2-pro", InputPerM: 21.0, OutputPerM: 168.0, CachePerM: 2.1},
	{ModelPattern: "gpt-5.1", InputPerM: 1.25, OutputPerM: 10.0, CachePerM: 0.125},
	{ModelPattern: "gpt-5-pro", InputPerM: 15.0, OutputPerM: 120.0, CachePerM: 1.5},
	{ModelPattern: "gpt-5", InputPerM: 1.25, OutputPerM: 10.0, CachePerM: 0.125},
	{ModelPattern: "gpt-5-mini", InputPerM: 0.25, OutputPerM: 2.0, CachePerM: 0.025},
	{ModelPattern: "gpt-5-nano", InputPerM: 0.05, OutputPerM: 0.4, CachePerM: 0.005},
	{ModelPattern: "o3", InputPerM: 2.0, OutputPerM: 8.0, CachePerM: 0.2},
	{ModelPattern: "gpt-4.1", InputPerM: 2.0, OutputPerM: 8.0, CachePerM: 0.2},
	{ModelPattern: "gpt-4.1-mini", InputPerM: 0.4, OutputPerM: 1.6, CachePerM: 0.04},
	{ModelPattern: "gpt-4.1-nano", InputPerM: 0.1, OutputPerM: 0.4, CachePerM: 0.01},
	{ModelPattern: "o1", InputPerM: 15.0, OutputPerM: 60.0, CachePerM: 1.5},
	{ModelPattern: "gpt-4o-mini", InputPerM: 0.15, OutputPerM: 0.6, CachePerM: 0.015},
	{ModelPattern: "gpt-4o", InputPerM: 2.5, OutputPerM: 10.0, CachePerM: 0.25},
	{ModelPattern: "gpt-4", InputPerM: 30.0, OutputPerM: 60.0, CachePerM: 3.0},
	{ModelPattern: "claude-fable-5-1", InputPerM: 10.0, OutputPerM: 50.0, CachePerM: 1.0},
	{ModelPattern: "claude-fable-5", InputPerM: 10.0, OutputPerM: 50.0, CachePerM: 1.0},
	{ModelPattern: "claude-opus-5-5", InputPerM: 4.0, OutputPerM: 20.0, CachePerM: 0.4},
	{ModelPattern: "claude-opus-5", InputPerM: 5.0, OutputPerM: 25.0, CachePerM: 0.5},
	{ModelPattern: "claude-opus-4-8", InputPerM: 5.0, OutputPerM: 25.0, CachePerM: 0.5},
	{ModelPattern: "claude-sonnet-5-5", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "claude-sonnet-5", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "claude-sonnet-4-6", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-haiku-4-5", InputPerM: 1.0, OutputPerM: 5.0, CachePerM: 0.1},
	{ModelPattern: "claude-opus-4-7", InputPerM: 5.0, OutputPerM: 25.0, CachePerM: 0.5},
	{ModelPattern: "claude-opus-4-6", InputPerM: 5.0, OutputPerM: 25.0, CachePerM: 0.5},
	{ModelPattern: "claude-opus-4-5", InputPerM: 5.0, OutputPerM: 25.0, CachePerM: 0.5},
	{ModelPattern: "claude-sonnet-4-5", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-opus-4-1", InputPerM: 15.0, OutputPerM: 75.0, CachePerM: 1.5},
	{ModelPattern: "claude-sonnet-4", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-opus-4", InputPerM: 15.0, OutputPerM: 75.0, CachePerM: 1.5},
	{ModelPattern: "claude-3-7-sonnet", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-3-5-haiku", InputPerM: 0.8, OutputPerM: 4.0, CachePerM: 0.08},
	{ModelPattern: "claude-3-5-sonnet-v2", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-3-5-sonnet", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-3-haiku", InputPerM: 0.25, OutputPerM: 1.25, CachePerM: 0.025},
	{ModelPattern: "claude-3-sonnet", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "claude-3-opus", InputPerM: 15.0, OutputPerM: 75.0, CachePerM: 1.5},
	{ModelPattern: "gemini-4-argon", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "gemini-4-pro", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "gemini-4-flash", InputPerM: 0.75, OutputPerM: 3.75, CachePerM: 0.075},
	{ModelPattern: "gemini-3-8-flash", InputPerM: 0.75, OutputPerM: 3.75, CachePerM: 0.075},
	{ModelPattern: "gemini-3.8-flash", InputPerM: 0.75, OutputPerM: 3.75, CachePerM: 0.075},
	{ModelPattern: "gemini-3-7-flash", InputPerM: 0.75, OutputPerM: 3.75, CachePerM: 0.075},
	{ModelPattern: "gemini-3-6-flash", InputPerM: 0.75, OutputPerM: 3.75, CachePerM: 0.075},
	{ModelPattern: "gemini-3-5-flash-lite", InputPerM: 0.3, OutputPerM: 2.5, CachePerM: 0.03},
	{ModelPattern: "gemini-3-5-flash", InputPerM: 1.5, OutputPerM: 9.0, CachePerM: 0.15},
	{ModelPattern: "gemini-3-1-pro", InputPerM: 2.0, OutputPerM: 12.0, CachePerM: 0.2},
	{ModelPattern: "gemini-3-1-flash-lite", InputPerM: 0.25, OutputPerM: 1.5, CachePerM: 0.025},
	{ModelPattern: "gemini-3-flash", InputPerM: 0.5, OutputPerM: 3.0, CachePerM: 0.05},
	{ModelPattern: "gemini-3-pro", InputPerM: 2.0, OutputPerM: 12.0, CachePerM: 0.2},
	{ModelPattern: "gemini-2.5-flash-lite", InputPerM: 0.1, OutputPerM: 0.4, CachePerM: 0.01},
	{ModelPattern: "gemini-2.5-flash", InputPerM: 0.3, OutputPerM: 2.5, CachePerM: 0.03},
	{ModelPattern: "gemini-2.5-pro", InputPerM: 1.25, OutputPerM: 10.0, CachePerM: 0.125},
	{ModelPattern: "muse-spark-1.3", InputPerM: 1.25, OutputPerM: 4.25, CachePerM: 0.125},
	{ModelPattern: "grok-4.7", InputPerM: 2.0, OutputPerM: 6.0, CachePerM: 0.2},
	{ModelPattern: "grok-4.6", InputPerM: 2.0, OutputPerM: 6.0, CachePerM: 0.2},
	{ModelPattern: "grok-4.5", InputPerM: 2.0, OutputPerM: 6.0, CachePerM: 0.2},
	{ModelPattern: "grok-4.3", InputPerM: 1.25, OutputPerM: 2.5, CachePerM: 0.125},
	{ModelPattern: "grok-build-0.1", InputPerM: 1.0, OutputPerM: 2.0, CachePerM: 0.1},
	{ModelPattern: "grok-4.1", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "grok-4.1-fast", InputPerM: 0.2, OutputPerM: 0.5, CachePerM: 0.02},
	{ModelPattern: "grok-code-fast-1", InputPerM: 0.2, OutputPerM: 1.5, CachePerM: 0.02},
	{ModelPattern: "grok-4", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "grok-3", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-k3.1-pro", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "kimi-k3.1-pro-highspeed", InputPerM: 4.0, OutputPerM: 20.0, CachePerM: 0.4},
	{ModelPattern: "kimi-k3", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-k2.7-code", InputPerM: 0.95, OutputPerM: 4.0, CachePerM: 0.095},
	{ModelPattern: "kimi-k2.6", InputPerM: 0.95, OutputPerM: 4.0, CachePerM: 0.095},
	{ModelPattern: "kimi-k2.5", InputPerM: 0.6, OutputPerM: 3.0, CachePerM: 0.06},
	{ModelPattern: "kimi-code/k3.1-pro", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "kimi-code/k3.1-pro-highspeed", InputPerM: 4.0, OutputPerM: 20.0, CachePerM: 0.4},
	{ModelPattern: "kimi-code/k3", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-code/k3-256k", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-code/kimi-for-coding", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-code/kimi-for-coding-highspeed", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-coding/k3.1-pro", InputPerM: 2.0, OutputPerM: 10.0, CachePerM: 0.2},
	{ModelPattern: "kimi-coding/k3.1-pro-highspeed", InputPerM: 4.0, OutputPerM: 20.0, CachePerM: 0.4},
	{ModelPattern: "kimi-coding/k3", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-coding/k3-256k", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-coding/kimi-for-coding", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-for-coding", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-for-coding-highspeed", InputPerM: 3.0, OutputPerM: 15.0, CachePerM: 0.3},
	{ModelPattern: "kimi-k2-0711-chat", InputPerM: 0.6, OutputPerM: 2.5, CachePerM: 0.15},
	{ModelPattern: "kimi-latest", InputPerM: 0.6, OutputPerM: 3.0, CachePerM: 0.06},
	{ModelPattern: "moonshot-v1-128k", InputPerM: 2.0, OutputPerM: 5.0, CachePerM: 0.2},
	{ModelPattern: "moonshot-v1-32k", InputPerM: 1.0, OutputPerM: 3.0, CachePerM: 0.1},
	{ModelPattern: "moonshot-v1-8k", InputPerM: 0.5, OutputPerM: 2.0, CachePerM: 0.05},
	{ModelPattern: "qwen3.8-max", InputPerM: 2.0, OutputPerM: 6.0, CachePerM: 0.2},
	{ModelPattern: "qwen3.8-flash", InputPerM: 0.15, OutputPerM: 0.47, CachePerM: 0.015},
	{ModelPattern: "qwen3.8-27b", InputPerM: 0.5, OutputPerM: 3.0, CachePerM: 0.05},
	{ModelPattern: "qwen3.7-max", InputPerM: 2.5, OutputPerM: 7.5, CachePerM: 0.25},
	{ModelPattern: "qwen3.6-plus", InputPerM: 0.5, OutputPerM: 3.0, CachePerM: 0.05},
	{ModelPattern: "qwen3.6-flash", InputPerM: 0.1875, OutputPerM: 1.125, CachePerM: 0.01875},
	{ModelPattern: "deepseek-v4-pro", InputPerM: 1.32, OutputPerM: 3.96, CachePerM: 0.132},
	{ModelPattern: "deepseek-v4-flash", InputPerM: 0.44, OutputPerM: 1.32, CachePerM: 0.044},
	{ModelPattern: "deepseek-v4.1-flash", InputPerM: 0.44, OutputPerM: 1.32, CachePerM: 0.044},
	{ModelPattern: "deepseek-v4-flash-vision-exp", InputPerM: 0.44, OutputPerM: 1.32, CachePerM: 0.044},
	{ModelPattern: "deepseek-chat", InputPerM: 0.28, OutputPerM: 0.42, CachePerM: 0.028},
	{ModelPattern: "glm-5.3-flash", InputPerM: 0.15, OutputPerM: 0.5, CachePerM: 0.015},
	{ModelPattern: "glm-5.3", InputPerM: 1.4, OutputPerM: 4.4, CachePerM: 0.14},
	{ModelPattern: "glm-5.2", InputPerM: 1.4, OutputPerM: 4.4, CachePerM: 0.14},
	{ModelPattern: "glm-5.1", InputPerM: 1.4, OutputPerM: 4.4, CachePerM: 0.14},
	{ModelPattern: "glm-5", InputPerM: 0.72, OutputPerM: 2.3, CachePerM: 0.072},
	{ModelPattern: "glm-4.7", InputPerM: 0.6, OutputPerM: 2.2, CachePerM: 0.06},
	{ModelPattern: "glm-4.6", InputPerM: 0.6, OutputPerM: 2.2, CachePerM: 0.06},
	{ModelPattern: "glm-4.5", InputPerM: 0.6, OutputPerM: 2.2, CachePerM: 0.06},
	{ModelPattern: "MiniMax-M3.1-Flash", InputPerM: 0.15, OutputPerM: 0.6, CachePerM: 0.015},
	{ModelPattern: "minimax-m3", InputPerM: 0.6, OutputPerM: 2.4, CachePerM: 0.06},
	{ModelPattern: "minimax-m2.7", InputPerM: 0.3, OutputPerM: 1.2, CachePerM: 0.03},
	{ModelPattern: "mimo-v2.6-pro", InputPerM: 0.435, OutputPerM: 0.87, CachePerM: 0.0435},
	{ModelPattern: "mimo-v2.6-flash", InputPerM: 0.14, OutputPerM: 0.28, CachePerM: 0.014},
	{ModelPattern: "mimo-v2.5-pro", InputPerM: 0.435, OutputPerM: 0.87, CachePerM: 0.0435},
	{ModelPattern: "mimo-v2.5", InputPerM: 0.14, OutputPerM: 0.28, CachePerM: 0.014},
	{ModelPattern: "mimo-v2-flash", InputPerM: 0.1, OutputPerM: 0.3, CachePerM: 0.01},
}

// SyncStatus describes the most recent model pricing synchronization state.
type SyncStatus struct {
	Source         string    `json:"source"`
	LastSyncAt     time.Time `json:"lastSyncAt,omitempty"`
	LastSyncCount  int       `json:"lastSyncCount"`
	LastError      string    `json:"lastError,omitempty"`
	IntervalHours  int       `json:"intervalHours"`
	AutoSyncActive bool      `json:"autoSyncActive"`
}

// Syncer keeps ControlStore model_pricing fresh from https://llmapiprices.xyz/.
type Syncer struct {
	ctrl     *store.ControlStore
	baseURL  string
	client   *http.Client
	interval time.Duration

	mu     sync.Mutex
	status SyncStatus
	cancel context.CancelFunc
	done   chan struct{}
}

func NewSyncer(ctrl *store.ControlStore) *Syncer {
	return &Syncer{
		ctrl:     ctrl,
		baseURL:  defaultBaseURL,
		client:   &http.Client{Timeout: 15 * time.Second},
		interval: 6 * time.Hour,
		status: SyncStatus{
			Source:        "llmapiprices.xyz",
			IntervalHours: 6,
		},
	}
}

// SeedDefaults immediately upserts the built-in llmapiprices snapshot so startup queries have accurate pricing.
func (s *Syncer) SeedDefaults() error {
	if err := s.ctrl.UpsertPricingBatch(DefaultCatalog); err != nil {
		return err
	}
	s.mu.Lock()
	if s.status.LastSyncCount == 0 {
		s.status.LastSyncCount = len(DefaultCatalog)
		s.status.Source = "built-in seed"
	}
	s.mu.Unlock()
	return nil
}

// Start seeds defaults immediately and runs background refreshes every 6 hours until Close is called.
func (s *Syncer) Start() {
	_ = s.SeedDefaults()

	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancel = cancel
	s.done = done
	s.status.AutoSyncActive = true
	s.mu.Unlock()

	go func() {
		defer close(done)
		_, _ = s.SyncNow(ctx)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.SyncNow(ctx)
			}
		}
	}()
}

// Close stops the periodic background sync worker and waits for it to exit cleanly.
func (s *Syncer) Close() {
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.cancel = nil
	s.done = nil
	s.status.AutoSyncActive = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Status returns a snapshot of the sync worker state.
func (s *Syncer) Status() SyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// SyncNow fetches live prices from llmapiprices.xyz (falling back to DefaultCatalog if unreachable)
// and persists them into ControlStore. If ctx is cancelled, it returns immediately without
// overwriting stored prices with DefaultCatalog.
func (s *Syncer) SyncNow(ctx context.Context) (SyncStatus, error) {
	if err := ctx.Err(); err != nil {
		return s.Status(), err
	}
	rules, fetchErr := s.fetchLive(ctx)
	if err := ctx.Err(); err != nil {
		return s.Status(), err
	}
	source := "llmapiprices.xyz"
	if fetchErr != nil || len(rules) == 0 {
		if fetchErr != nil {
			slog.Warn("llmapiprices.xyz live fetch failed, using built-in catalog", "err", fetchErr)
		}
		rules = DefaultCatalog
		source = "built-in catalog (fallback)"
	}

	if err := s.ctrl.UpsertPricingBatch(rules); err != nil {
		s.mu.Lock()
		s.status.LastError = err.Error()
		st := s.status
		s.mu.Unlock()
		return st, err
	}

	s.mu.Lock()
	s.status.Source = source
	s.status.LastSyncAt = time.Now().UTC()
	s.status.LastSyncCount = len(rules)
	if fetchErr != nil {
		s.status.LastError = fetchErr.Error()
	} else {
		s.status.LastError = ""
	}
	st := s.status
	s.mu.Unlock()

	slog.Info("synced model pricing", "source", source, "count", len(rules))
	return st, fetchErr
}

func (s *Syncer) fetchLive(ctx context.Context) ([]*store.PricingRecord, error) {
	base := strings.TrimRight(s.baseURL, "/")

	// 1. Try /data/llmModels.json first.
	if rules, err := s.fetchJSON(ctx, base+"/data/llmModels.json"); err == nil && len(rules) > 0 {
		return mergeWithSeedAliases(rules), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 2. Fetch index HTML to locate the current /assets/app-*.js bundle.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; im-xiaoming-PricingSync/1.0)")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("llmapiprices status %d", resp.StatusCode)
	}

	m := llmApiBundleRe.FindStringSubmatch(string(bodyBytes))
	if len(m) < 2 {
		return nil, fmt.Errorf("app bundle URL not found in %s", base)
	}

	bundleURL := base + m[1]
	reqBundle, err := http.NewRequestWithContext(ctx, http.MethodGet, bundleURL, nil)
	if err != nil {
		return nil, err
	}
	reqBundle.Header.Set("User-Agent", "Mozilla/5.0 (compatible; im-xiaoming-PricingSync/1.0)")
	respBundle, err := s.client.Do(reqBundle)
	if err != nil {
		return nil, err
	}
	bundleBytes, err := io.ReadAll(io.LimitReader(respBundle.Body, 8*1024*1024))
	_ = respBundle.Body.Close()
	if err != nil {
		return nil, err
	}
	if respBundle.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bundle status %d", respBundle.StatusCode)
	}

	matches := llmApiEntryRe.FindAllStringSubmatch(string(bundleBytes), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("no model price entries found in %s", bundleURL)
	}

	rules := make([]*store.PricingRecord, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, item := range matches {
		id := strings.TrimSpace(item[1])
		if id == "" {
			continue
		}
		inPrice, err1 := strconv.ParseFloat(item[4], 64)
		outPrice, err2 := strconv.ParseFloat(item[5], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		key := strings.ToLower(id)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		cachePrice := math.Round(inPrice*0.1*1e6) / 1e6
		rules = append(rules, &store.PricingRecord{
			ModelPattern: id,
			InputPerM:    inPrice,
			OutputPerM:   outPrice,
			CachePerM:    cachePrice,
		})
	}
	return mergeWithSeedAliases(rules), nil
}

func (s *Syncer) fetchJSON(ctx context.Context, url string) ([]*store.PricingRecord, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		return nil, fmt.Errorf("got html instead of json")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID          string  `json:"id"`
		InputPrice  float64 `json:"inputPrice"`
		OutputPrice float64 `json:"outputPrice"`
		CachePrice  float64 `json:"cachePrice"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]*store.PricingRecord, 0, len(raw))
	for _, r := range raw {
		if strings.TrimSpace(r.ID) == "" {
			continue
		}
		cp := r.CachePrice
		if cp <= 0 {
			cp = math.Round(r.InputPrice*0.1*1e6) / 1e6
		}
		out = append(out, &store.PricingRecord{
			ModelPattern: strings.TrimSpace(r.ID),
			InputPerM:    r.InputPrice,
			OutputPerM:   r.OutputPrice,
			CachePerM:    cp,
		})
	}
	return out, nil
}

func mergeWithSeedAliases(live []*store.PricingRecord) []*store.PricingRecord {
	seen := make(map[string]struct{}, len(live))
	out := make([]*store.PricingRecord, 0, len(live)+len(DefaultCatalog))
	for _, r := range live {
		seen[strings.ToLower(r.ModelPattern)] = struct{}{}
		out = append(out, r)
	}
	for _, seed := range DefaultCatalog {
		key := strings.ToLower(seed.ModelPattern)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, seed)
		}
	}
	return out
}
