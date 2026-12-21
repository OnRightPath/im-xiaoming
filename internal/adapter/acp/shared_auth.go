package acp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

var opaqueRefresh = regexp.MustCompile(`(?im)(?:^|[^a-z0-9])refresh(?:[-_]?token)?["' ]*[:=]`)

var errSharedLogin = errors.New("共享账号的访问凭据不可用，请管理员检查宿主机登录状态")

func sharedProvider(tc *tenant.Context, ag *store.AgentRecord, policy string) *ProviderDescriptor {
	if tc == nil || tc.IsAdmin() || ag == nil || ag.AdminOnly || policy != AuthPolicySharedRO {
		return nil
	}
	return LookupProvider(ag)
}

// Separate shared credentials from personal logins and from other CLI homes.
func sharedDir(d *ProviderDescriptor, ag *store.AgentRecord) string {
	dir := filepath.Join("shared", d.ID)
	if d.ID == "codex" {
		home := codexAuthHome(&tenant.Context{Role: tenant.RoleAdmin}, ag)
		dir = filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalAuthPath(home)))))
	}
	return dir
}

type authSnapshot struct {
	files                   map[string][]byte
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

// Keep required string fields for native clients, but never give the CLI
// inside a member sandbox a usable refresh token.
func (s *authSnapshot) project(v any, now time.Time, kimi bool) {
	switch obj := v.(type) {
	case []any:
		for _, item := range obj {
			s.project(item, now, kimi)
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
			s.project(x, now, kimi)
		}
		if !oauth {
			return
		}
		deadline := tokenDeadline(obj)
		if deadline.IsZero() {
			return
		}
		lead := time.Minute
		if kimi {
			// Kimi renews at half the original lifetime, with a five-minute floor.
			// The member must use the absolute expiry, not race the host at half-life.
			n, _ := strconv.ParseInt(fmt.Sprint(obj["expires_in"]), 10, 32)
			lead = max(5*time.Minute, time.Duration(n)*time.Second/2)
			obj["expires_in"] = 0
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
		if isManagedAccountPath(src) || isManagedAccountPath(canonicalAuthPath(src)) {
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
		raw, _, err := tenant.ReadRegularFileInRoot(filepath.Dir(src), filepath.Base(src), 4<<20)
		if err != nil {
			return err
		}
		if filepath.Ext(src) == ".json" || filepath.Base(src) == "antigravity-oauth-token" || filepath.Base(src) == "antigravity-oauth-token-unified" {
			if len(bytes.TrimSpace(raw)) == 0 {
				return nil
			}
			var doc any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if !json.Valid(raw) || dec.Decode(&doc) != nil {
				return errSharedLogin
			}
			if d.ID == "kimi" && filepath.Base(src) == "kimi-code.json" {
				token, _ := doc.(map[string]any)
				if access, _ := token["access_token"].(string); strings.TrimSpace(access) == "" {
					return nil
				}
			}
			s.project(doc, now, d.ID == "kimi")
			raw, err = json.Marshal(doc)
			if err != nil {
				return err
			}
		} else if opaqueRefresh.Match(raw) {
			// Unsupported credential syntax must never fall back to raw copying.
			return ErrAuthUnsupported
		}
		s.files[rel] = raw
		return nil
	}
	if d.ID == "codex" {
		dir := codexAuthHome(&tenant.Context{Role: tenant.RoleAdmin}, ag)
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
	// agy acp oauth-personal reads the legacy consumer token in headless
	// sessions. Derive it only from the already redacted shared snapshot.
	if d.ID == "antigravity" && (ag.Env["IM_XIAOMING_ACP_AUTH_METHOD"] == "" || ag.Env["IM_XIAOMING_ACP_AUTH_METHOD"] == "oauth-personal") {
		legacy := filepath.Join("home", ".gemini", "antigravity-cli", "antigravity-oauth-token")
		if raw := s.files[legacy+"-unified"]; len(raw) > 0 && len(s.files[legacy]) == 0 {
			var doc map[string]any
			if json.Unmarshal(raw, &doc) == nil && doc["auth_method"] == "consumer" && doc["unified"] == true {
				token, _ := doc["token"].(map[string]any)
				if access, _ := token["access_token"].(string); access != "" {
					doc["unified"] = false
					s.files[legacy], err = json.Marshal(doc)
					if err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return s, nil
}

func (s *authSnapshot) publish(tc *tenant.Context, base string) (string, error) {
	root, err := os.OpenRoot(tc.RuntimeRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, dir := range []string{"home", "xdg-config", "xdg-data", "xdg-cache"} {
		if err := root.MkdirAll(filepath.Join(base, dir), 0700); err != nil {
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
		if err := tenant.AtomicWriteFileInRoot(tc.RuntimeRoot, rel, data, 0600); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(s.files)
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (a *Adapter) syncSharedAuth(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, policy string) (string, error) {
	d := sharedProvider(tc, ag, policy)
	if d == nil {
		return "", nil
	}
	if tc.RuntimeRoot == "" {
		return "", ErrAuthUnsupported
	}
	if ag.Env["IM_XIAOMING_ISOLATED_HOME"] != "" || isManagedAccountPath(ag.Env["HOME"]) {
		return "", ErrAuthUnsupported
	}
	if a.agentAuth != nil {
		binding := a.agentAuth.binding(tc, ag)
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
	unlock, err := account.Lock(ctx, d.ID, ag.Env)
	if err != nil {
		return "", err
	}
	defer unlock()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	s, err := hostSnapshot(d, ag, time.Now())
	if err != nil {
		return "", err
	}
	key := sharedDir(d, ag)
	retry, _ := a.renewRetry.Load(key)
	next, _ := retry.(time.Time)
	if s.renew && !time.Now().Before(next) {
		// A turn can end during token rotation. Let the host CLI persist
		// the replacement before releasing the account to the next caller.
		renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		a.renewHost(renewCtx, d, ag)
		cancel()
		s, err = hostSnapshot(d, ag, time.Now())
		if err != nil {
			return "", err
		}
		// On failure, all waiting members share the same short backoff.
		// The next request still reads the host first, including new logins.
		if s.renew {
			a.renewRetry.Store(key, time.Now().Add(30*time.Second))
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if !s.renew {
		a.renewRetry.Delete(key)
	}
	hash, err := s.publish(tc, key)
	if err != nil {
		return "", err
	}
	if s.expired && !s.current && !hasAuthEnv(ag.Env) {
		return "", errSharedLogin
	}
	return hash, nil
}

func (a *Adapter) renewHost(ctx context.Context, d *ProviderDescriptor, ag *store.AgentRecord) {
	if a.refreshHost != nil {
		a.refreshHost(ctx, d.ID, ag)
		return
	}
	if d.ID == "kimi" || d.ID == "antigravity" {
		quota.RefreshHostLogin(ctx, d.ID)
		return
	}
	if a.agentAuth == nil {
		return
	}
	admin := &tenant.Context{Role: tenant.RoleAdmin}
	if d.ID == "codex" {
		native := &store.AgentRecord{ID: d.ID, Backend: d.ID, Env: map[string]string{"CODEX_HOME": codexAuthHome(admin, ag)}}
		peer, err := a.agentAuth.openCodex(ctx, admin, native)
		if err == nil {
			defer peer.close()
			_ = peer.call("account/read", map[string]bool{"refreshToken": true}, nil)
		}
		return
	}
	// Only use a known host-installed CLI here. Never elevate a member command.
	home, err := os.UserHomeDir()
	if err != nil || d.ResolveLaunch == nil {
		return
	}
	bin, args, env, ok := d.ResolveLaunch(home, false)
	if !ok || filepath.Base(bin) == "npx" {
		return
	}
	native := &store.AgentRecord{ID: d.ID, Backend: d.ID, Command: bin, Args: args, Env: env}
	peer, err := a.agentAuth.openACP(ctx, admin, native, nil, nil)
	if err == nil {
		defer peer.close()
		_, _ = acpSessionStatus(ctx, peer)
	}
}

func sharedEnv(tc *tenant.Context, ag *store.AgentRecord, policy string, env map[string]string) {
	d := sharedProvider(tc, ag, policy)
	if d == nil {
		return
	}
	base := filepath.Join(tc.RuntimeRoot, sharedDir(d, ag))
	env["HOME"] = filepath.Join(base, "home")
	env["XDG_CONFIG_HOME"] = filepath.Join(base, "xdg-config")
	env["XDG_DATA_HOME"] = filepath.Join(base, "xdg-data")
	env["XDG_CACHE_HOME"] = filepath.Join(base, "xdg-cache")
	switch d.ID {
	case "codex":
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

// Re-publish while a turn is live (including waits for user approvals). A
// transient host error must never terminate or replay an in-flight prompt.
func (a *Adapter) maintainSharedAuth(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if a.NonAdminAuthPolicy() != AuthPolicySharedRO {
				return
			}
			_, _ = a.syncSharedAuth(ctx, tc, ag, AuthPolicySharedRO)
		}
	}
}
