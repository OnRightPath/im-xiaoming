package acp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/adapter/quota"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	codexRefreshAge = 7 * 24 * time.Hour // Renew proactively before Codex CLI's 8-day threshold.
	codexExpiryLead = maxProcessAge + 5*time.Minute
)

var opaqueRefresh = regexp.MustCompile(`(?im)(?:^|[^a-z0-9])refresh(?:[-_]?token)?["' ]*[:=]`)

var (
	errSharedLogin = errors.New("共享账号的访问凭据不可用，请管理员检查登录状态")
	errCodexLogin  = errors.New("Codex 账号的访问凭据不可用或已过期，请检查登录状态后重试")
)

func loginUnavailableErr(tc *tenant.Context, source codexAccount) error {
	if source.personal || (source.home != "" && tc.IsAdmin()) {
		return errCodexLogin
	}
	return errSharedLogin
}

func stripInternalAccountEnv(env map[string]string) {
	delete(env, account.HostCodexHomeEnv)
	delete(env, account.CodexProjectedEnv)
}

func sharedProvider(tc *tenant.Context, ag *store.AgentRecord, policy string) *ProviderDescriptor {
	if tc == nil || ag == nil || ag.IsIsolated() {
		return nil
	}
	d := LookupProvider(ag)
	if d == nil {
		return nil
	}
	if d.ID == "codex" {
		return d
	}
	if tc.DirectAdmin() || ag.AdminOnly || policy != AuthPolicySharedRO {
		return nil
	}
	return d
}

// Separate shared credentials from personal logins and from other CLI homes.
func sharedDir(d *ProviderDescriptor, ag *store.AgentRecord) string {
	dir := filepath.Join("shared", d.ID)
	if d.ID == "codex" {
		key := configuredCodexHome(ag)
		if codexEnvKey(ag.Env) != "" {
			key += "\x00env" // A key override must not erase an OAuth alias's projection.
		}
		dir = filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(key))))
	}
	return dir
}

// Scoped admin sessions cannot follow the host state links used by direct Codex.
func chatAuthDir(tc *tenant.Context, d *ProviderDescriptor, ag *store.AgentRecord) string {
	key := sharedDir(d, ag)
	if d.ID == "codex" && tc.IsAdmin() && !tc.DirectAdmin() {
		return filepath.Join("scoped", key)
	}
	return key
}

type authSnapshot struct {
	files                   map[string][]byte
	version                 [sha256.Size]byte
	renew, expired, current bool
}

func tokenDeadline(obj map[string]any) time.Time {
	for _, key := range []string{"expires_at", "expiresAt", "expiresAtMs", "expiry", "expiry_date", "expires", "exp"} {
		v, ok := obj[key]
		if !ok {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, fmt.Sprint(v)); err == nil {
			return t
		}
		n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64)
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		if n > 0 {
			return time.Unix(n, 0)
		}
	}
	// Some CLIs (Codex) only store exp in the access token. This is a
	// scheduling hint, never proof of identity or authorization.
	if tok, ok := obj["access_token"].(string); ok {
		parts := strings.Split(tok, ".")
		if len(parts) == 3 {
			b, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims struct {
				Exp int64 `json:"exp"`
			}
			if json.Unmarshal(b, &claims) == nil && claims.Exp > 0 {
				return time.Unix(claims.Exp, 0)
			}
		}
	}
	return time.Time{}
}

func parseCodexLastRefresh(root map[string]any) (time.Time, bool) {
	raw, ok := root["last_refresh"].(string)
	if !ok {
		return time.Time{}, false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func hasRefreshField(v any) bool {
	switch obj := v.(type) {
	case []any:
		for _, item := range obj {
			if hasRefreshField(item) {
				return true
			}
		}
	case map[string]any:
		for k, x := range obj {
			switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "_", ""), "-", "")) {
			case "refresh", "refreshtoken":
				if val, _ := x.(string); val != "" {
					return true
				}
			}
			if hasRefreshField(x) {
				return true
			}
		}
	}
	return false
}

func codexTokenDeadline(root map[string]any) time.Time {
	if tokens, ok := root["tokens"].(map[string]any); ok {
		if dl := tokenDeadline(tokens); !dl.IsZero() {
			return dl
		}
	}
	return tokenDeadline(root)
}

func (s *authSnapshot) projectCodex(root map[string]any, now time.Time) {
	hasRefresh := hasRefreshField(root)
	deadline := codexTokenDeadline(root)
	s.project(root, now, "codex")
	lastRefresh, hasLastRefresh := parseCodexLastRefresh(root)
	if hasRefresh && !deadline.IsZero() {
		// Cover a full pool lease. For short-lived credentials do not immediately
		// refresh a token just issued by the server.
		lead := codexExpiryLead
		if hasLastRefresh {
			lead = min(lead, deadline.Sub(lastRefresh)/2)
		}
		s.renew = s.renew || deadline.Sub(now) <= lead
	}
	if !hasLastRefresh || now.Sub(lastRefresh) < codexRefreshAge {
		return
	}
	if !hasRefresh && deadline.IsZero() {
		return
	}
	if hasRefresh {
		s.renew = true
	}
	if !deadline.IsZero() && !deadline.After(now) {
		return
	}
	// If host renewal transiently fails between Day 7 and JWT exp while the
	// access token is still valid, deterministically clamp last_refresh in the
	// projection so Codex CLI does not attempt a doomed refresh with an empty
	// refresh_token and pooled connection revisions stay stable across turns.
	var clamped time.Time
	if !deadline.IsZero() {
		clamped = deadline.Add(-codexRefreshAge)
	}
	if clamped.IsZero() || clamped.After(now) {
		steps := now.Sub(lastRefresh) / codexRefreshAge
		if steps < 1 {
			steps = 1
		}
		clamped = lastRefresh.Add(steps * codexRefreshAge)
	}
	root["last_refresh"] = clamped.UTC().Format(time.RFC3339)
}

func stripHashComments(raw []byte) []byte {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		inSingle, inDouble, escaped := false, false, false
		cut := len(line)
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if escaped {
				escaped = false
				continue
			}
			if inDouble {
				if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					inDouble = false
				}
				continue
			}
			if inSingle {
				if ch == '\'' {
					inSingle = false
				}
				continue
			}
			switch ch {
			case '"':
				inDouble = true
			case '\'':
				inSingle = true
			case '#':
				cut = i
			}
			if cut != len(line) {
				break
			}
		}
		if trimmed := strings.TrimSpace(line[:cut]); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return []byte(strings.Join(out, "\n"))
}

func codexConfigSkipsOpenAIAuth(rawCfg []byte) bool {
	top, sections := splitTOMLSections(string(rawCfg))
	provider := ""
	for _, line := range top {
		m := tomlKVRe.FindStringSubmatch(line)
		if len(m) == 3 && m[1] == "model_provider" {
			provider = strings.TrimSpace(unquoteTOMLValue(m[2]))
			break
		}
	}
	if provider == "" || strings.EqualFold(provider, "openai") {
		return false
	}
	for _, sec := range sections {
		if !isProviderSection(sec.header, provider) {
			continue
		}
		requiresOpenAI := false
		for _, line := range sec.lines[1:] {
			m := tomlKVRe.FindStringSubmatch(line)
			if len(m) == 3 && m[1] == "requires_openai_auth" {
				requiresOpenAI = strings.EqualFold(strings.TrimSpace(unquoteTOMLValue(m[2])), "true")
			}
		}
		return !requiresOpenAI
	}
	return false
}

// The owner uses an explicit file-store CLI override. Projected ACP clients
// must also use the projected file when the original config selected a keyring.
func codexFileStoreConfig(raw []byte) []byte {
	if !bytes.Contains(raw, []byte("cli_auth_credentials_store")) {
		return raw
	}
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			break
		}
		if m := tomlKVRe.FindStringSubmatch(line); len(m) == 3 && m[1] == "cli_auth_credentials_store" {
			lines[i] = `cli_auth_credentials_store = "file"`
			return []byte(strings.Join(lines, "\n"))
		}
	}
	return raw
}

// Keep required string fields for native clients, but never give a projected
// CLI a usable refresh token. Only the host credential owner may rotate it.
func (s *authSnapshot) project(v any, now time.Time, provider string) {
	switch obj := v.(type) {
	case []any:
		for _, item := range obj {
			s.project(item, now, provider)
		}
	case map[string]any:
		oauth := false
		canRenew := false
		for k, x := range obj {
			switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "_", ""), "-", "")) {
			case "refresh", "refreshtoken":
				value, _ := x.(string)
				canRenew = canRenew || value != ""
				obj[k] = ""
				oauth = true
				continue
			case "accesstoken":
				oauth = true
			}
			s.project(x, now, provider)
		}
		if !oauth {
			return
		}
		deadline := tokenDeadline(obj)
		if deadline.IsZero() {
			return
		}
		lead := time.Minute
		switch provider {
		case "kimi":
			// Kimi renews at half the original lifetime, with a five-minute floor.
			// The member must use the absolute expiry, not race the host at half-life.
			n, _ := strconv.ParseInt(fmt.Sprint(obj["expires_in"]), 10, 32)
			lead = max(5*time.Minute, time.Duration(n)*time.Second/2)
			obj["expires_in"] = 0
		case "codex":
			lead = 0 // projectCodex also considers the original lifetime.
		}
		s.renew = s.renew || (canRenew && deadline.Sub(now) < lead)
		s.current = s.current || deadline.After(now)
		s.expired = s.expired || !deadline.After(now)
	}
}

func hostSnapshot(d *ProviderDescriptor, ag *store.AgentRecord, now time.Time) (*authSnapshot, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	s := &authSnapshot{files: make(map[string][]byte)}
	add := func(src, rel string) error {
		if d.ID != "codex" && (isManagedAccountPath(src) || isManagedAccountPath(canonicalAuthPath(src))) {
			return ErrAuthUnsupported
		}
		s.files[rel] = nil
		info, err := os.Lstat(src)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return ErrAuthUnsupported
		}
		name := filepath.Base(src)
		if d.ID == "antigravity" && name == agyUnifiedSession {
			// This is an existence marker. Never publish any file contents.
			s.files[rel] = []byte{}
			return nil
		}
		raw, _, err := tenant.ReadRegularFileInRoot(filepath.Dir(src), name, 4<<20)
		if err != nil {
			return err
		}
		if filepath.Ext(src) == ".json" || name == "antigravity-oauth-token" || name == agyUnifiedToken {
			if len(bytes.TrimSpace(raw)) == 0 {
				return nil
			}
			var doc any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if !json.Valid(raw) || dec.Decode(&doc) != nil {
				return errSharedLogin
			}
			if d.ID == "kimi" && name == "kimi-code.json" {
				token, _ := doc.(map[string]any)
				if access, _ := token["access_token"].(string); strings.TrimSpace(access) == "" {
					return nil
				}
			}
			if d.ID == "codex" && name == "auth.json" {
				s.version = sha256.Sum256(raw)
				if key := parseCodexAuthKey(raw); key != "" || codexEnvKey(ag.Env) != "" {
					// Old OAuth fields must not select a second auth mode in the CLI.
					s.current = true
					if codexEnvKey(ag.Env) != "" {
						return nil // supplied via the process environment only
					}
					doc = map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": key}
				} else if root, ok := doc.(map[string]any); ok {
					s.projectCodex(root, now)
				} else {
					s.project(doc, now, d.ID)
				}
			} else if d.ID == "antigravity" && name == agyUnifiedToken {
				// agy requires a nonempty refresh field to retain the host's
				// unified plan. Only the host can renew the real access token.
				root, _ := doc.(map[string]any)
				token, _ := root["token"].(map[string]any)
				refresh, _ := token["refresh_token"].(string)
				// agy tries to refresh five minutes before expiry. Only the host can do so.
				if deadline := tokenDeadline(token); refresh != "" && !deadline.IsZero() && deadline.Sub(now) <= 5*time.Minute {
					s.renew = true
				}
				s.project(doc, now, d.ID)
				if root["unified"] == true && refresh != "" {
					token["refresh_token"] = "managed-by-host"
				}
			} else {
				s.project(doc, now, d.ID)
			}
			raw, err = json.Marshal(doc)
			if err != nil {
				return err
			}
		} else {
			if d.ID == "codex" && name == "config.toml" {
				if codexConfigSkipsOpenAIAuth(raw) {
					s.current, s.renew = true, false
					if parseCodexAuthKey(s.files["home/.codex/auth.json"]) == "" {
						s.files["home/.codex/auth.json"] = nil
					}
				}
				raw = codexFileStoreConfig(raw)
			}
			if opaqueRefresh.Match(stripHashComments(raw)) {
				// Unsupported credential syntax must never fall back to raw copying.
				return ErrAuthUnsupported
			}
		}
		s.files[rel] = raw
		return nil
	}
	if d.ID == "codex" {
		dir := configuredCodexHome(ag)
		for _, name := range []string{"auth.json", "config.toml"} {
			if err := add(filepath.Join(dir, name), filepath.Join("home", ".codex", name)); err != nil {
				return nil, err
			}
		}
	}
	for _, g := range []struct {
		src, dst string
		files    []string
	}{
		{"", "home", d.SharedHomeFiles},
		{".config", "xdg-config", d.SharedXDGConfigFiles},
		{".config", "xdg-config", d.SharedXDGConfigBoth},
		{".config", "home/.config", d.SharedXDGConfigBoth},
		{".local/share", "xdg-data", d.SharedXDGDataFiles},
	} {
		for _, name := range g.files {
			if err := add(filepath.Join(home, g.src, name), filepath.Join(g.dst, name)); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *authSnapshot) publishToRoot(rootDir, base string) (string, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, dir := range []string{"home", "xdg-config", "xdg-data", "xdg-cache"} {
		if err := root.MkdirAll(filepath.Join(base, dir), 0700); err != nil {
			return "", err
		}
	}
	if _, codex := s.files["home/.codex/auth.json"]; codex {
		if err := root.MkdirAll(filepath.Join(base, "home", ".codex"), 0700); err != nil {
			return "", err
		}
	}
	for name, data := range s.files {
		rel := filepath.Join(base, name)
		if data == nil {
			if fi, e := root.Lstat(rel); e == nil && !fi.Mode().IsRegular() {
				return "", ErrAuthUnsupported
			}
			if e := root.Remove(rel); e != nil && !errors.Is(e, os.ErrNotExist) {
				return "", e
			}
			continue
		}
		if fi, e := root.Lstat(rel); e == nil && fi.Mode().IsRegular() && fi.Mode().Perm() == 0600 {
			if prev, _, e := tenant.ReadRegularFileFromRoot(root, rel, 4<<20); e == nil && bytes.Equal(prev, data) {
				continue
			}
		}
		if err := tenant.AtomicWriteFileInRoot(rootDir, rel, data, 0600); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(s.files)
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func canonicalPathWithParent(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	dir := filepath.Dir(path)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(realDir, filepath.Base(path))
	}
	return filepath.Clean(path)
}

func isCodexExcludedEntry(name string) bool {
	low := strings.ToLower(name)
	if low == "" || low == "." || low == ".." {
		return true
	}
	switch low {
	case "auth.json", "auth.lock", "config.toml", "sqlite", ".tmp":
		return true
	}
	return strings.HasPrefix(low, "auth.json") ||
		strings.HasPrefix(low, "config.toml.") ||
		strings.HasPrefix(low, ".im-xiaoming") ||
		strings.HasPrefix(low, ".cb-tmp-") ||
		strings.HasPrefix(low, ".env") ||
		strings.HasSuffix(low, ".lock") ||
		strings.Contains(low, ".sqlite") ||
		strings.Contains(low, "backup") ||
		strings.HasSuffix(low, ".bak") ||
		strings.Contains(low, ".bak.")
}

func linkCodexAdminState(host, projected string) error {
	if err := os.MkdirAll(projected, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(host, "sessions"), 0o700); err != nil {
		return err
	}
	host = canonicalAuthPath(host)

	alwaysLink := map[string]bool{
		"sessions":                 true,
		"history.jsonl":            true,
		"session_index.jsonl":      true,
		".codex-global-state.json": true,
		"models_cache.json":        true,
		"installation_id":          true,
		"version.json":             true,
	}
	names := make(map[string]bool, len(alwaysLink)+16)
	for name := range alwaysLink {
		names[name] = true
	}
	entries, err := os.ReadDir(host)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if isCodexExcludedEntry(name) {
			continue
		}
		names[name] = true
	}

	// Clean up legacy excluded symlinks (e.g., *.sqlite*, sqlite, *.lock) and
	// symlinks to deleted host entries, never touching regular files.
	if existing, err := os.ReadDir(projected); err == nil {
		for _, entry := range existing {
			name := entry.Name()
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			dst := filepath.Join(projected, name)
			if isCodexExcludedEntry(name) {
				_ = os.Remove(dst)
				continue
			}
			if !names[name] {
				if target, err := os.Readlink(dst); err == nil && filepath.Dir(canonicalPathWithParent(target)) == host {
					_ = os.Remove(dst)
				}
			}
		}
	}

	link := func(name string) error {
		src, dst := filepath.Join(host, name), filepath.Join(projected, name)
		info, err := os.Lstat(dst)
		if err == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				return nil
			}
			target, err := os.Readlink(dst)
			if err != nil {
				return ErrAuthUnsupported
			}
			if target == src {
				return nil
			}
			if canonicalPathWithParent(target) == src {
				_ = os.Remove(dst)
				return os.Symlink(src, dst)
			}
			return ErrAuthUnsupported
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return os.Symlink(src, dst)
	}
	for name := range names {
		if err := link(name); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) syncProviderToRoot(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, d *ProviderDescriptor, source codexAccount, rootDir, key string, forQuota bool) (string, error) {
	var unlock func()
	var err error
	owner := &tenant.Context{Role: tenant.RoleAdmin}
	retryKey := key
	if d.ID == "codex" {
		if source.personal {
			owner = tc
		}
		retryKey = source.binding()
		ag = source.agent(ag)
		unlock, err = source.lock(ctx, tc)
	} else {
		unlock, err = account.Lock(ctx, d.ID, ag.Env)
	}
	if err != nil {
		return "", err
	}
	defer unlock()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	s, err := hostSnapshot(d, ag, time.Now())
	if err != nil {
		if errors.Is(err, errSharedLogin) {
			return "", loginUnavailableErr(tc, source)
		}
		return "", err
	}
	failure := a.renewalFailure(retryKey)
	if d.ID == "codex" && failure.cause != nil && s.version == failure.version && !s.current && len(s.files["home/.codex/auth.json"]) == 0 {
		// The CLI may have deleted a rejected login. Preserve the diagnostic
		// until an explicit logout or a new login changes the source.
		s.expired = true
	}
	if s.renew && (failure.version != s.version || !failure.blocked()) {
		// Once a rotation starts let the CLI finish persisting its result,
		// even if the caller disconnects. A later RPC error can follow a
		// successful token write, so the fresh snapshot is authoritative.
		renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		cause := a.renewHost(renewCtx, owner, d, ag)
		cancel()
		s, err = hostSnapshot(d, ag, time.Now())
		if err != nil {
			if errors.Is(err, errSharedLogin) {
				return "", loginUnavailableErr(tc, source)
			}
			return "", err
		}
		if d.ID == "codex" && len(s.files["home/.codex/auth.json"]) == 0 && !s.current {
			// A rejected login may have been removed by the CLI.
			s.expired = true
			if cause == nil {
				cause = errRenewRejected
			}
		}
		if s.renew || (d.ID == "codex" && s.expired && !s.current) {
			if cause == nil {
				cause = errRenewUnchanged
			}
			failure = renewalFailure{version: s.version, cause: cause, retry: time.Now().Add(30 * time.Second)}
			a.renewRetry.Store(retryKey, failure)
			slog.Warn("account renewal failed", "provider", d.ID, "agent", ag.ID, "cause", cause, "accessValid", s.current)
		}
	}
	if !s.renew && !s.expired && codexEnvKey(ag.Env) == "" {
		a.renewRetry.Delete(retryKey)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if forQuota && source.personal {
		// A member's CLI configuration must never run in the host quota process.
		s.files["home/.codex/config.toml"] = nil
	}
	hash, err := s.publishToRoot(rootDir, key)
	if err != nil {
		return "", err
	}
	if !forQuota && d.ID == "codex" && tc.DirectAdmin() {
		host := source.state
		projected := filepath.Join(rootDir, key, "home", ".codex")
		if err := linkCodexAdminState(host, projected); err != nil {
			return "", err
		}
	}
	if s.expired && !s.current && !hasAuthEnv(ag.Env) {
		loginErr := loginUnavailableErr(tc, source)
		if loginErr == errCodexLogin && failure.version == s.version && failure.cause != nil {
			return "", fmt.Errorf("%w。%w", loginErr, failure.cause)
		}
		return "", loginErr
	}
	return hash, nil
}

func (a *Adapter) syncSharedAuth(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, policy string) (string, error) {
	d := sharedProvider(tc, ag, policy)
	if d == nil {
		return "", nil
	}
	if tc.RuntimeRoot == "" {
		return "", ErrAuthUnsupported
	}
	if (!tc.IsAdmin() || d.ID != "codex") && (ag.Env["IM_XIAOMING_ISOLATED_HOME"] != "" || isManagedAccountPath(ag.Env["HOME"])) {
		return "", ErrAuthUnsupported
	}
	var source codexAccount
	var err error
	key := chatAuthDir(tc, d, ag)
	if d.ID == "codex" {
		source, err = a.agentAuth.codexAccount(tc, ag, policy)
		if err != nil {
			return "", err
		}
		if source.personal {
			key = "" // Preserve the member's session and SQLite paths.
		}
	}
	if a.agentAuth != nil {
		binding := source.binding()
		if d.ID != "codex" {
			binding = a.agentAuth.binding(tc, ag)
		}
		a.mu.Lock()
		busy := a.authChanging[binding]
		a.mu.Unlock()
		if busy {
			return "", ErrAuthBusy
		}
	}
	if err := tc.EnsureDirs(); err != nil {
		return "", err
	}
	return a.syncProviderToRoot(ctx, tc, ag, d, source, tc.RuntimeRoot, key, false)
}

func (a *Adapter) renewHost(ctx context.Context, owner *tenant.Context, d *ProviderDescriptor, ag *store.AgentRecord) error {
	if a.refreshHost != nil {
		a.refreshHost(ctx, d.ID, ag)
		return nil
	}
	if d.ID == "kimi" || d.ID == "antigravity" {
		quota.RefreshHostLogin(ctx, d.ID)
		return nil
	}
	if a.agentAuth == nil {
		return nil
	}
	if d.ID == "codex" {
		peer, err := a.agentAuth.openCodex(ctx, owner, ag)
		if err != nil {
			if ctx.Err() != nil {
				return errRenewNetwork
			}
			return errCodexAuth
		}
		return peer.refresh(ctx)
	}
	// Only use a known host-installed CLI here. Never elevate a member command.
	home, err := os.UserHomeDir()
	if err != nil || d.ResolveLaunch == nil {
		return nil
	}
	bin, args, env, ok := d.ResolveLaunch(home, false)
	if !ok || filepath.Base(bin) == "npx" {
		return nil
	}
	native := &store.AgentRecord{ID: d.ID, Backend: d.ID, Command: bin, Args: args, Env: env}
	peer, err := a.agentAuth.openACP(ctx, owner, native, nil, nil)
	if err == nil {
		defer peer.close()
		_, _ = acpSessionStatus(ctx, peer)
	}
	return nil
}

func (s *AgentAuth) quotaStagingRoot() (string, error) {
	if s == nil || strings.TrimSpace(s.secretsDir) == "" {
		return "", ErrAuthUnsupported
	}
	root := filepath.Join(s.secretsDir, "quota")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return root, nil
}

// CodexQuota pins the policy used for the cache key and the deferred probe.
// Keep the agent ID suffix so Reader.Invalidate also drops personal entries.
func (s *AgentAuth) CodexQuota(tc *tenant.Context, ag *store.AgentRecord) (string, func(context.Context) (map[string]string, error)) {
	policy := s.adapter.NonAdminAuthPolicy()
	id := ag.ID
	if personalCodex(tc, policy) {
		id = fmt.Sprintf("\x00user-%d:%s", tc.UserID, id)
	}
	return id, func(ctx context.Context) (map[string]string, error) {
		if policy != s.adapter.NonAdminAuthPolicy() {
			return nil, ErrAuthBusy
		}
		return s.quotaEnv(ctx, tc, ag, policy)
	}
}

func (s *AgentAuth) QuotaEnv(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (map[string]string, error) {
	if s == nil {
		return nil, ErrAuthUnsupported
	}
	return s.quotaEnv(ctx, tc, ag, s.adapter.NonAdminAuthPolicy())
}

func (s *AgentAuth) quotaEnv(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, policy string) (map[string]string, error) {
	if s == nil || s.adapter == nil || tc == nil || ag == nil {
		return nil, ErrAuthUnsupported
	}
	env := maps.Clone(ag.Env)
	if env == nil {
		env = make(map[string]string)
	}
	stripInternalAccountEnv(env)

	d := LookupProvider(ag)
	if d == nil || d.ID != "codex" {
		return env, nil
	}
	source, err := s.codexAccount(tc, ag, policy)
	if err != nil {
		return nil, err
	}
	if source.personal {
		env = map[string]string{}
	}
	delete(env, "CODEX_SQLITE_HOME")
	quotaRoot, err := s.quotaStagingRoot()
	if err != nil {
		return nil, err
	}
	binding := source.binding()
	s.adapter.mu.Lock()
	busy := s.adapter.authChanging[binding]
	s.adapter.mu.Unlock()
	if busy {
		return nil, ErrAuthBusy
	}
	key := sharedDir(d, source.agent(ag))
	if _, err := s.adapter.syncProviderToRoot(ctx, tc, ag, d, source, quotaRoot, key, true); err != nil {
		return nil, err
	}
	env["CODEX_HOME"] = filepath.Join(quotaRoot, key, "home", ".codex")
	env[account.HostCodexHomeEnv] = source.home
	env[account.CodexProjectedEnv] = "1"
	return env, nil
}

func sharedEnv(tc *tenant.Context, ag *store.AgentRecord, policy string, env map[string]string) {
	stripInternalAccountEnv(env)
	d := sharedProvider(tc, ag, policy)
	if d == nil {
		return
	}
	if d.ID == "codex" && personalCodex(tc, policy) {
		delete(env, "CODEX_SQLITE_HOME")
		delete(env, "OPENAI_API_KEY")
		delete(env, "CODEX_API_KEY")
		env["CODEX_HOME"] = nonAdminCodexHome(tc)
		return
	}
	base := filepath.Join(tc.RuntimeRoot, chatAuthDir(tc, d, ag))
	if d.ID == "codex" && tc.DirectAdmin() {
		host := configuredCodexHome(ag)
		env["CODEX_HOME"] = filepath.Join(base, "home", ".codex")
		if strings.TrimSpace(env["CODEX_SQLITE_HOME"]) == "" {
			env["CODEX_SQLITE_HOME"] = host
		}
		return
	}
	env["HOME"] = filepath.Join(base, "home")
	env["XDG_CONFIG_HOME"] = filepath.Join(base, "xdg-config")
	env["XDG_DATA_HOME"] = filepath.Join(base, "xdg-data")
	env["XDG_CACHE_HOME"] = filepath.Join(base, "xdg-cache")
	switch d.ID {
	case "codex":
		delete(env, "CODEX_SQLITE_HOME")
		env["CODEX_HOME"] = filepath.Join(env["HOME"], ".codex")
	case "minimax":
		env["MINIMAX_HOME"] = filepath.Join(env["HOME"], ".minimax")
	}
}

// Kimi persists rejected logins as a non-empty JSON tombstone.
func kimiLoginState(home string) string {
	if home == "" {
		return ""
	}
	raw, _, err := tenant.ReadRegularFileInRoot(home, ".kimi-code/credentials/kimi-code.json", 256<<10)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	var token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int64  `json:"expires_at"`
	}
	if err != nil || json.Unmarshal(raw, &token) != nil || strings.TrimSpace(token.Access) == "" {
		return "signedOut"
	}
	if token.Expires > 0 && token.Expires <= time.Now().Unix() {
		if token.Refresh == "" {
			return "signedOut"
		}
		return "unknown"
	}
	return "connected"
}

// Re-publish during long turns, including waits for approval. A running CLI
// can reload the file. Never assume it did: retire its lease after this turn,
// without killing the process or replaying a potentially billable prompt.
func (a *Adapter) maintainSharedAuth(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, l launch, c *connClient) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !a.maintainAuthOnce(ctx, tc, ag, l, c) {
				return
			}
		}
	}
}

func (a *Adapter) maintainAuthOnce(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, l launch, c *connClient) bool {
	if !tc.IsAdmin() && l.policy != a.NonAdminAuthPolicy() {
		return false // Never switch an in-flight turn to another credential source.
	}
	revision, err := a.syncSharedAuth(ctx, tc, ag, l.policy)
	if ctx.Err() != nil || errors.Is(err, ErrAuthBusy) {
		return false
	}
	if err != nil || revision != l.revision {
		a.mu.Lock()
		first := !c.retired
		c.retired = true
		a.mu.Unlock()
		if first && err != nil {
			slog.Warn("could not update active credentials", "agent", ag.ID, "user", tc.UserID)
		}
	}
	return true
}
