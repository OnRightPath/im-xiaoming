package quota

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/adapter/account"
)

var (
	ErrUnsupportedResetCards = errors.New("当前代理不支持重置卡")
	ErrConsumeInProgress     = errors.New("重置卡正在核销中，请稍候")
	ErrResetCardAuthRequired = errors.New("需先登录账号以使用重置卡")
)

// Window represents a single remaining quota percentage and reset timestamp.
type Window struct {
	Remaining float64 `json:"remaining"`
	ResetAt   string  `json:"resetAt,omitempty"`
}

// Group represents a provider's quota bucket (e.g. default, Gemini, Claude/GPT).
type Group struct {
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	FiveHour    *Window `json:"fiveHour,omitempty"`
	Week        *Window `json:"week,omitempty"`
}

// ResetCard represents one available quota reset card.
type ResetCard struct {
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status,omitempty"`
	GrantedAt   string `json:"grantedAt,omitempty"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	Consumable  bool   `json:"consumable,omitempty"`
}

// ResetCards summarizes quota reset card availability for providers that support it.
type ResetCards struct {
	State          string      `json:"state"`
	AvailableCount int         `json:"availableCount"`
	CanConsume     bool        `json:"canConsume,omitempty"`
	Cards          []ResetCard `json:"cards,omitempty"`
}

// Result contains only quota percentages, reset times, and reset card metadata — never credentials or account identifiers.
type Result struct {
	Groups     []Group     `json:"groups"`
	ResetCards *ResetCards `json:"resetCards,omitempty"`
}

// ConsumeResult reports the outcome of consuming a reset card.
type ConsumeResult struct {
	Outcome string  `json:"outcome"`
	Message string  `json:"message,omitempty"`
	Quota   *Result `json:"quota,omitempty"`
}

type cachedEntry struct {
	result Result
	until  time.Time
}

type inflightCall struct {
	gen    uint64
	done   chan struct{}
	result Result
	err    error
}

// Reader probes real-time 5h/7d account quotas for supported host CLI providers with 45s caching.
type Reader struct {
	mu        sync.Mutex
	cache     map[string]cachedEntry
	inflight  map[string]*inflightCall
	gen       map[string]uint64
	globalGen uint64
	consuming map[string]bool
	ttl       time.Duration
	probeFunc func(ctx context.Context, prov string, extraEnv map[string]string) (Result, error)
}

func NewReader() *Reader {
	return &Reader{
		cache:     make(map[string]cachedEntry),
		inflight:  make(map[string]*inflightCall),
		gen:       make(map[string]uint64),
		consuming: make(map[string]bool),
		ttl:       45 * time.Second,
	}
}

// SupportedProvider reports whether provider supports live 5h/7d account quota probing.
func SupportedProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex", "antigravity", "kimi", "minimax":
		return true
	default:
		return false
	}
}

// SupportsResetCards reports whether provider has quota reset cards.
func SupportsResetCards(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex", "minimax":
		return true
	default:
		return false
	}
}

// InferProvider normalizes an explicit provider or infers it from agent metadata.
func InferProvider(provider, agentID, agentName, command string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if SupportedProvider(p) {
		return p
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	name := strings.ToLower(strings.TrimSpace(agentName))
	cmdBase := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	switch {
	case strings.Contains(id, "codex") || strings.Contains(name, "codex") || strings.Contains(cmdBase, "codex"):
		return "codex"
	case strings.Contains(id, "antigravity") || id == "agy" || strings.Contains(name, "antigravity") || cmdBase == "agy":
		return "antigravity"
	case strings.Contains(id, "kimi") || strings.Contains(name, "kimi") || cmdBase == "kimi":
		return "kimi"
	case strings.Contains(id, "minimax") || strings.Contains(name, "minimax") || strings.Contains(id, "mcode") || cmdBase == "mcode":
		return "minimax"
	default:
		return p
	}
}

func cloneResult(src Result) Result {
	out := Result{}
	if len(src.Groups) > 0 {
		out.Groups = make([]Group, len(src.Groups))
		for i, g := range src.Groups {
			ng := Group{Name: g.Name, Description: g.Description}
			if g.FiveHour != nil {
				w := *g.FiveHour
				ng.FiveHour = &w
			}
			if g.Week != nil {
				w := *g.Week
				ng.Week = &w
			}
			out.Groups[i] = ng
		}
	}
	if src.ResetCards != nil {
		rc := *src.ResetCards
		if len(src.ResetCards.Cards) > 0 {
			rc.Cards = append([]ResetCard(nil), src.ResetCards.Cards...)
		}
		out.ResetCards = &rc
	}
	return out
}

func sortResetCards(cards []ResetCard) {
	sort.SliceStable(cards, func(i, j int) bool {
		ei, ej := cards[i].ExpiresAt, cards[j].ExpiresAt
		if ei == ej {
			return cards[i].ID < cards[j].ID
		}
		if ei == "" {
			return false
		}
		if ej == "" {
			return true
		}
		return ei < ej
	})
}

func matchesAgentKey(cacheKey, agentID string) bool {
	return cacheKey == agentID || strings.HasSuffix(cacheKey, ":"+agentID)
}

func (r *Reader) currentGenLocked(cacheKey string) uint64 {
	return r.globalGen + r.gen[cacheKey]
}

func (r *Reader) bumpKeyGenLocked(cacheKey string) {
	if r.gen == nil {
		r.gen = make(map[string]uint64)
	}
	r.gen[cacheKey]++
	delete(r.cache, cacheKey)
	delete(r.inflight, cacheKey)
}

// Invalidate clears cached quota entries and advances generations for a specific agent
// (or all entries if agentID is empty) so stale in-flight probes cannot publish old results.
func (r *Reader) Invalidate(agentID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if agentID == "" {
		r.globalGen++
		r.cache = make(map[string]cachedEntry)
		r.inflight = make(map[string]*inflightCall)
		return
	}
	keys := make(map[string]struct{})
	for k := range r.cache {
		if matchesAgentKey(k, agentID) {
			keys[k] = struct{}{}
		}
	}
	for k := range r.inflight {
		if matchesAgentKey(k, agentID) {
			keys[k] = struct{}{}
		}
	}
	for k := range keys {
		r.bumpKeyGenLocked(k)
	}
}

// Read returns the cached or freshly probed 5h/7d quota for provider.
// extraEnv optionally supplies agent-specific environment overrides (e.g. CODEX_HOME).
func (r *Reader) Read(ctx context.Context, provider, agentID string, extraEnv map[string]string, forceRefresh bool) (Result, error) {
	var prepareEnv func(context.Context) (map[string]string, error)
	if len(extraEnv) > 0 {
		envCopy := maps.Clone(extraEnv)
		prepareEnv = func(context.Context) (map[string]string, error) {
			return envCopy, nil
		}
	}
	return r.ReadWithEnv(ctx, provider, agentID, forceRefresh, prepareEnv)
}

// ReadWithEnv returns the cached or freshly probed 5h/7d quota for provider.
// prepareEnv is invoked lazily only when a fresh probe starts (cache miss or forceRefresh),
// avoiding disk I/O and host account locking on cache hits and coalesced in-flight requests.
func (r *Reader) ReadWithEnv(
	ctx context.Context,
	provider, agentID string,
	forceRefresh bool,
	prepareEnv func(context.Context) (map[string]string, error),
) (Result, error) {
	prov := strings.ToLower(strings.TrimSpace(provider))
	if !SupportedProvider(prov) {
		return Result{}, fmt.Errorf("unsupported quota provider %q", provider)
	}
	cacheKey := prov
	if agentID != "" {
		cacheKey = prov + ":" + agentID
	}

	r.mu.Lock()
	if forceRefresh {
		// Advance generation so forceRefresh never joins or is overwritten by an older in-flight probe.
		r.bumpKeyGenLocked(cacheKey)
	} else {
		if c, ok := r.cache[cacheKey]; ok && time.Now().Before(c.until) {
			r.mu.Unlock()
			return cloneResult(c.result), nil
		}
		if call, ok := r.inflight[cacheKey]; ok {
			r.mu.Unlock()
			select {
			case <-call.done:
				return cloneResult(call.result), call.err
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
	}
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		return Result{}, err
	}
	call := &inflightCall{
		gen:  r.currentGenLocked(cacheKey),
		done: make(chan struct{}),
	}
	r.inflight[cacheKey] = call
	probeFn := r.probeFunc
	r.mu.Unlock()

	go func() {
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()

		var (
			res     Result
			err     error
			envCopy map[string]string
		)
		if prepareEnv != nil {
			var prepEnv map[string]string
			prepEnv, err = prepareEnv(probeCtx)
			if err == nil {
				envCopy = maps.Clone(prepEnv)
			}
		}
		if err == nil {
			if probeFn != nil {
				res, err = probeFn(probeCtx, prov, envCopy)
			} else {
				res, err = probeProvider(probeCtx, prov, envCopy)
			}
		}

		r.mu.Lock()
		call.result = res
		call.err = err
		if r.currentGenLocked(cacheKey) == call.gen {
			if err == nil {
				r.cache[cacheKey] = cachedEntry{result: res, until: time.Now().Add(r.ttl)}
			}
			if r.inflight[cacheKey] == call {
				delete(r.inflight, cacheKey)
			}
		}
		close(call.done)
		r.mu.Unlock()
	}()

	select {
	case <-call.done:
		return cloneResult(call.result), call.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func probeProvider(ctx context.Context, prov string, env map[string]string) (Result, error) {
	// Projected Codex envs are refresh-token-free copies already prepared under account.Lock;
	// skip holding the host lock across the slow network RPC so concurrent logins/chats are not stalled.
	if prov != "codex" || !account.IsProjectedCodex(env) {
		unlock, err := account.Lock(ctx, prov, env)
		if err != nil {
			return Result{}, err
		}
		defer unlock()
	}
	switch prov {
	case "codex":
		return readCodexQuota(ctx, env)
	case "antigravity":
		return readAntigravityQuota(ctx)
	case "kimi":
		return readKimiQuota(ctx)
	case "minimax":
		return readMiniMaxQuota(ctx, env)
	default:
		return Result{}, fmt.Errorf("unsupported quota provider %q", prov)
	}
}

// ConsumeResetCard spends one available reset card for supported providers and refreshes cached quota.
func (r *Reader) ConsumeResetCard(ctx context.Context, provider, agentID string, extraEnv map[string]string, cardID string) (ConsumeResult, error) {
	prov := strings.ToLower(strings.TrimSpace(provider))
	if !SupportsResetCards(prov) {
		return ConsumeResult{}, ErrUnsupportedResetCards
	}
	cacheKey := prov
	if agentID != "" {
		cacheKey = prov + ":" + agentID
	}

	r.mu.Lock()
	if r.consuming[cacheKey] {
		r.mu.Unlock()
		return ConsumeResult{}, ErrConsumeInProgress
	}
	r.consuming[cacheKey] = true
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.consuming, cacheKey)
		r.mu.Unlock()
	}()

	opCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	envCopy := maps.Clone(extraEnv)
	out, err := func() (ConsumeResult, error) {
		if prov != "codex" || !account.IsProjectedCodex(envCopy) {
			unlock, lockErr := account.Lock(opCtx, prov, envCopy)
			if lockErr != nil {
				return ConsumeResult{}, lockErr
			}
			defer unlock()
		}
		switch prov {
		case "codex":
			return consumeCodexResetCard(opCtx, envCopy, strings.TrimSpace(cardID))
		case "minimax":
			return consumeMiniMaxResetCard(opCtx, envCopy, strings.TrimSpace(cardID))
		default:
			return ConsumeResult{}, ErrUnsupportedResetCards
		}
	}()
	if err != nil {
		return ConsumeResult{}, err
	}

	// Invalidate cache & any pre-reset in-flight probe, then best-effort fetch fresh quota state.
	r.mu.Lock()
	r.bumpKeyGenLocked(cacheKey)
	r.mu.Unlock()

	if refreshed, readErr := r.Read(ctx, prov, agentID, envCopy, true); readErr == nil {
		out.Quota = &refreshed
	}
	return out, nil
}

// RefreshHostLogin asks the native CLI to obtain a fresh access token without
// sending a model prompt. Caller holds account.Lock and verifies the file after
// the call, since usage decoding can fail even when renewal succeeded.
func RefreshHostLogin(ctx context.Context, provider string) {
	switch provider {
	case "kimi":
		_, _ = readKimiQuota(ctx)
	case "antigravity":
		_, _ = readAntigravityQuota(ctx)
	}
}

func makeWindow(remaining float64, reset string) *Window {
	if remaining < 0 || remaining > 100 {
		return nil
	}
	return &Window{Remaining: remaining, ResetAt: reset}
}

func resolveBinary(envKey string, names []string) string {
	if envKey != "" {
		if p := strings.TrimSpace(os.Getenv(envKey)); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	home, _ := os.UserHomeDir()
	extraDirs := []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".kimi-code", "bin"),
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			return p
		}
		for _, dir := range extraDirs {
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return cand
			}
		}
	}
	return names[0]
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if account.IsInternalEnv(k) {
			continue
		}
		if _, replaced := overrides[k]; replaced {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if k != "" && !account.IsInternalEnv(k) {
			out = append(out, k+"="+v)
		}
	}
	return out
}
