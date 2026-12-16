package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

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
	case strings.Contains(id, "codex") || strings.Contains(name, "codex") || cmdBase == "codex":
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
	call := &inflightCall{
		gen:  r.currentGenLocked(cacheKey),
		done: make(chan struct{}),
	}
	r.inflight[cacheKey] = call
	probeFn := r.probeFunc
	r.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var res Result
	var err error
	if probeFn != nil {
		res, err = probeFn(probeCtx, prov, extraEnv)
	} else if unlock, lockErr := account.Lock(probeCtx, prov, extraEnv); lockErr != nil {
		err = lockErr
	} else {
		switch prov {
		case "codex":
			res, err = readCodexQuota(probeCtx, extraEnv)
		case "antigravity":
			res, err = readAntigravityQuota(probeCtx)
		case "kimi":
			res, err = readKimiQuota(probeCtx)
		case "minimax":
			res, err = readMiniMaxQuota(probeCtx, extraEnv)
		}
		unlock()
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

	return cloneResult(res), err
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

	unlock, err := account.Lock(opCtx, prov, extraEnv)
	if err != nil {
		return ConsumeResult{}, err
	}
	var out ConsumeResult
	switch prov {
	case "codex":
		out, err = consumeCodexResetCard(opCtx, extraEnv, strings.TrimSpace(cardID))
	case "minimax":
		out, err = consumeMiniMaxResetCard(opCtx, extraEnv, strings.TrimSpace(cardID))
	}
	unlock()
	if err != nil {
		return ConsumeResult{}, err
	}

	// Invalidate cache & any pre-reset in-flight probe, then best-effort fetch fresh quota state.
	r.mu.Lock()
	r.bumpKeyGenLocked(cacheKey)
	r.mu.Unlock()

	if refreshed, readErr := r.Read(ctx, prov, agentID, extraEnv, true); readErr == nil {
		out.Quota = &refreshed
	}
	return out, nil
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
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, replaced := overrides[k]; replaced {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if k != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func readCodexQuota(ctx context.Context, extraEnv map[string]string) (Result, error) {
	bin := resolveBinary("CODEX_PATH", []string{"codex"})
	cmd := exec.CommandContext(ctx, bin, "app-server")
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	if err = cmd.Start(); err != nil {
		return Result{}, err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	_, err = io.WriteString(stdin, "{\"id\":1,\"method\":\"initialize\",\"params\":{\"clientInfo\":{\"name\":\"im-xiaoming\",\"version\":\"1\"}}}\n{\"method\":\"initialized\",\"params\":{}}\n{\"id\":2,\"method\":\"account/rateLimits/read\",\"params\":{}}\n")
	if err != nil {
		return Result{}, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		res, matched, parseErr := parseCodexRateLimitLine(scanner.Bytes())
		if !matched {
			continue
		}
		return res, parseErr
	}
	return Result{}, errors.New("codex quota unavailable")
}

func parseCodexRateLimitLine(line []byte) (Result, bool, error) {
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			RateLimits struct {
				Primary *struct {
					Used     *float64 `json:"usedPercent"`
					Reset    int64    `json:"resetsAt"`
					Duration int      `json:"windowDurationMins"`
				} `json:"primary"`
				Secondary *struct {
					Used     *float64 `json:"usedPercent"`
					Reset    int64    `json:"resetsAt"`
					Duration int      `json:"windowDurationMins"`
				} `json:"secondary"`
			} `json:"rateLimits"`
			RateLimitResetCredits *struct {
				AvailableCount int `json:"availableCount"`
				Credits        []struct {
					ID          string  `json:"id"`
					ResetType   string  `json:"resetType"`
					Status      string  `json:"status"`
					GrantedAt   int64   `json:"grantedAt"`
					ExpiresAt   *int64  `json:"expiresAt"`
					Title       *string `json:"title"`
					Description *string `json:"description"`
				} `json:"credits"`
			} `json:"rateLimitResetCredits"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.ID != 2 {
		return Result{}, false, nil
	}
	if len(reply.Error) > 0 {
		return Result{}, true, errors.New("codex quota unavailable")
	}
	g := Group{}
	if v := reply.Result.RateLimits.Primary; v != nil && v.Used != nil && (v.Duration == 0 || v.Duration == 300) {
		reset := ""
		if v.Reset > 0 {
			reset = time.Unix(v.Reset, 0).UTC().Format(time.RFC3339)
		}
		g.FiveHour = makeWindow(100-*v.Used, reset)
	}
	if v := reply.Result.RateLimits.Secondary; v != nil && v.Used != nil && (v.Duration == 0 || v.Duration == 10080) {
		reset := ""
		if v.Reset > 0 {
			reset = time.Unix(v.Reset, 0).UTC().Format(time.RFC3339)
		}
		g.Week = makeWindow(100-*v.Used, reset)
	}
	if g.FiveHour == nil && g.Week == nil {
		return Result{}, true, errors.New("codex quota missing")
	}

	resetCards := &ResetCards{
		State:          "available",
		AvailableCount: 0,
	}
	if rc := reply.Result.RateLimitResetCredits; rc != nil {
		resetCards.AvailableCount = rc.AvailableCount
		cards := make([]ResetCard, 0, len(rc.Credits))
		avail := 0
		for _, c := range rc.Credits {
			id := strings.TrimSpace(c.ID)
			if id == "" {
				continue
			}
			status := strings.ToLower(strings.TrimSpace(c.Status))
			if status == "" {
				status = "available"
			}
			if status == "redeemed" {
				continue
			}
			card := ResetCard{
				ID:         id,
				Status:     status,
				Consumable: status == "available",
			}
			if c.Title != nil {
				card.Title = strings.TrimSpace(*c.Title)
			}
			if c.Description != nil {
				card.Description = strings.TrimSpace(*c.Description)
			}
			if c.GrantedAt > 0 {
				card.GrantedAt = time.Unix(c.GrantedAt, 0).UTC().Format(time.RFC3339)
			}
			if c.ExpiresAt != nil && *c.ExpiresAt > 0 {
				card.ExpiresAt = time.Unix(*c.ExpiresAt, 0).UTC().Format(time.RFC3339)
			}
			if card.Consumable {
				avail++
			}
			cards = append(cards, card)
		}
		sortResetCards(cards)
		resetCards.Cards = cards
		if resetCards.AvailableCount < avail {
			resetCards.AvailableCount = avail
		}
	}

	return Result{Groups: []Group{g}, ResetCards: resetCards}, true, nil
}

func consumeCodexResetCard(ctx context.Context, extraEnv map[string]string, cardID string) (ConsumeResult, error) {
	bin := resolveBinary("CODEX_PATH", []string{"codex"})
	cmd := exec.CommandContext(ctx, bin, "app-server")
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ConsumeResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ConsumeResult{}, err
	}
	if err = cmd.Start(); err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	params := map[string]any{
		"idempotencyKey": uuid.NewString(),
	}
	if cardID != "" {
		params["creditId"] = cardID
	}
	reqBytes, err := json.Marshal(map[string]any{
		"id":     2,
		"method": "account/rateLimitResetCredit/consume",
		"params": params,
	})
	if err != nil {
		return ConsumeResult{}, err
	}

	payload := "{\"id\":1,\"method\":\"initialize\",\"params\":{\"clientInfo\":{\"name\":\"im-xiaoming\",\"version\":\"1\"}}}\n{\"method\":\"initialized\",\"params\":{}}\n" + string(reqBytes) + "\n"
	if _, err = io.WriteString(stdin, payload); err != nil {
		return ConsumeResult{}, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		res, matched, parseErr := parseCodexConsumeResetCardLine(scanner.Bytes())
		if !matched {
			continue
		}
		return res, parseErr
	}
	return ConsumeResult{}, errors.New("Codex 重置卡核销无响应")
}

func parseCodexConsumeResetCardLine(line []byte) (ConsumeResult, bool, error) {
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			Outcome string `json:"outcome"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.ID != 2 {
		return ConsumeResult{}, false, nil
	}
	if reply.Error != nil {
		msg := strings.TrimSpace(reply.Error.Message)
		if msg == "" {
			msg = "Codex 重置卡核销失败"
		}
		return ConsumeResult{}, true, errors.New(msg)
	}
	switch reply.Result.Outcome {
	case "reset":
		return ConsumeResult{Outcome: "reset", Message: "重置卡已使用，额度已刷新"}, true, nil
	case "nothingToReset":
		return ConsumeResult{Outcome: "nothing_to_reset", Message: "当前额度未消耗，无需重置"}, true, nil
	case "noCredit":
		return ConsumeResult{Outcome: "no_credit", Message: "当前没有可用重置卡"}, true, nil
	case "alreadyRedeemed":
		return ConsumeResult{Outcome: "already_redeemed", Message: "该重置卡已使用"}, true, nil
	default:
		return ConsumeResult{}, true, errors.New("重置卡核销结果未知")
	}
}

func readAntigravityQuota(ctx context.Context) (Result, error) {
	bin := resolveBinary("", []string{"agy"})
	out, err := exec.CommandContext(ctx, bin, "-p", "/usage", "--output-format", "json").Output()
	if err != nil {
		return Result{}, err
	}
	return parseAntigravityUsageJSON(out)
}

func parseAntigravityUsageJSON(out []byte) (Result, error) {
	var data struct {
		Command struct {
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						Reset     string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return Result{}, err
	}
	result := Result{Groups: []Group{}}
	for _, v := range data.Command.Data.Groups {
		g := Group{Name: v.Name, Description: v.Description}
		for _, b := range v.Buckets {
			if b.Remaining == nil {
				continue
			}
			switch strings.ToLower(b.Window) {
			case "5h", "five_hour", "five-hour":
				g.FiveHour = makeWindow(*b.Remaining*100, b.Reset)
			case "weekly", "week", "7d":
				g.Week = makeWindow(*b.Remaining*100, b.Reset)
			}
		}
		if g.FiveHour != nil || g.Week != nil {
			result.Groups = append(result.Groups, g)
		}
	}
	if len(result.Groups) == 0 {
		return result, errors.New("antigravity quota missing")
	}
	return result, nil
}

var kimiLocalURL = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/#token=([A-Za-z0-9_-]+)`)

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

func readKimiQuota(ctx context.Context) (Result, error) {
	bin := resolveBinary("", []string{"kimi"})
	cmd := exec.CommandContext(ctx, bin, "web", "--port", "0", "--no-open")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	if err = cmd.Start(); err != nil {
		return Result{}, err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	scanner := bufio.NewScanner(stdout)
	var address, token string
	for scanner.Scan() {
		line := scanner.Text()
		m := kimiLocalURL.FindStringSubmatch(line)
		if len(m) == 2 {
			parsed, e := url.Parse(m[0])
			if e != nil {
				return Result{}, e
			}
			address = parsed.Scheme + "://" + parsed.Host
			token = m[1]
			break
		}
	}
	if address == "" {
		return Result{}, errors.New("kimi server unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/api/v1/oauth/usage", nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("kimi status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, err
	}
	return parseKimiUsageJSON(body)
}

func parseKimiUsageJSON(raw []byte) (Result, error) {
	var data struct {
		Data struct {
			Kind  string `json:"kind"`
			Quota struct {
				Usages struct {
					Five *struct {
						Used  *float64 `json:"usedRatio"`
						Reset string   `json:"resetAt"`
					} `json:"limit5h"`
					Week *struct {
						Used  *float64 `json:"usedRatio"`
						Reset string   `json:"resetAt"`
					} `json:"limit7d"`
				} `json:"usages"`
			} `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return Result{}, err
	}
	if data.Data.Kind != "ok" {
		return Result{}, errors.New("kimi quota unavailable")
	}
	g := Group{}
	if v := data.Data.Quota.Usages.Five; v != nil && v.Used != nil {
		g.FiveHour = makeWindow((1-*v.Used)*100, v.Reset)
	}
	if v := data.Data.Quota.Usages.Week; v != nil && v.Used != nil {
		g.Week = makeWindow((1-*v.Used)*100, v.Reset)
	}
	if g.FiveHour == nil && g.Week == nil {
		return Result{}, errors.New("kimi quota missing")
	}
	return Result{Groups: []Group{g}}, nil
}
