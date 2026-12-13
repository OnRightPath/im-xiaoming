package pricing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/store"
)

func TestSyncer_FetchesBundleAndMatchesNormalizedModels(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/data/llmModels.json":
			http.NotFound(w, r)
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><script src="/assets/app-abc123.js"></script></html>`))
		case "/assets/app-abc123.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`const models=[{id:"claude-sonnet-4-6",name:"Claude Sonnet 4.6",provider:"Anthropic",inputPrice:3.5,outputPrice:17.5},{id:"gpt-5.4",name:"GPT-5.4",provider:"OpenAI",inputPrice:2.5,outputPrice:15}];`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ctrl, err := store.NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer ctrl.Close()

	syncer := NewSyncer(ctrl)
	syncer.baseURL = ts.URL
	syncer.client = ts.Client()

	st, err := syncer.SyncNow(context.Background())
	require.NoError(t, err)
	require.Equal(t, "llmapiprices.xyz", st.Source)
	require.GreaterOrEqual(t, st.LastSyncCount, len(DefaultCatalog))

	// Live bundle price (3.5/17.5) overrides seed (3.0/15.0) and matches dot/slash variants.
	cost := ctrl.EstimateCostUSD("anthropic/claude-sonnet-4.6", 1_000_000, 1_000_000)
	require.InDelta(t, 21.0, cost, 1e-6)

	// Cached read token billing uses cache rate.
	cachedCost := ctrl.EstimateCostWithCacheUSD("gpt-5.4", 1_000_000, 0, 500_000)
	require.InDelta(t, 1.375, cachedCost, 1e-6)
}

// [T-25] Context cancellation during SyncNow or Close must NOT overwrite live prices with DefaultCatalog,
// and Close must wait for the background worker goroutine to exit before returning.
func TestSyncer_CancellationPreservesLivePricesAndCloseWaits(t *testing.T) {
	reqStarted := make(chan struct{})
	var startOnce sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(reqStarted) })
		// Block until client cancels request context.
		<-r.Context().Done()
	}))
	defer ts.Close()

	ctrl, err := store.NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer ctrl.Close()

	// Seed a distinctive live price for claude-sonnet-4-6 (DefaultCatalog has 3.0/15.0).
	liveRule := []*store.PricingRecord{
		{ModelPattern: "claude-sonnet-4-6", InputPerM: 9.99, OutputPerM: 49.99, CachePerM: 0.99},
	}
	require.NoError(t, ctrl.UpsertPricingBatch(liveRule))

	syncer := NewSyncer(ctrl)
	syncer.baseURL = ts.URL
	syncer.client = ts.Client()

	// 1. Direct SyncNow cancelled mid-flight must return context.Canceled and leave live price untouched.
	ctx, cancel := context.WithCancel(context.Background())
	syncErrCh := make(chan error, 1)
	go func() {
		_, sErr := syncer.SyncNow(ctx)
		syncErrCh <- sErr
	}()

	select {
	case <-reqStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("SyncNow did not start HTTP request")
	}
	cancel()

	select {
	case sErr := <-syncErrCh:
		require.ErrorIs(t, sErr, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("SyncNow did not return after cancellation")
	}
	// Live price (9.99 + 49.99 = 59.98) must NOT be overwritten by DefaultCatalog (3.0 + 15.0 = 18.0)!
	require.InDelta(t, 59.98, ctrl.EstimateCostUSD("claude-sonnet-4-6", 1_000_000, 1_000_000), 1e-6)

	// 2. Background Start() + Close(): Close must wait for worker exit and never overwrite live prices.
	bgStarted := make(chan struct{})
	var bgOnce sync.Once
	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bgOnce.Do(func() { close(bgStarted) })
		<-r.Context().Done()
	}))
	defer ts2.Close()

	syncer2 := NewSyncer(ctrl)
	syncer2.baseURL = ts2.URL
	syncer2.client = ts2.Client()
	syncer2.Start()

	select {
	case <-bgStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background syncer did not start HTTP fetch")
	}

	// Write live prices while background fetch is blocked, then close syncer and control store.
	require.NoError(t, ctrl.UpsertPricingBatch(liveRule))
	syncer2.Close()
	require.InDelta(t, 59.98, ctrl.EstimateCostUSD("claude-sonnet-4-6", 1_000_000, 1_000_000), 1e-6)
}
