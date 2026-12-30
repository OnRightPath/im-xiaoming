package transport

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	sessionCookieName    = "imx_session"
	loginRateLimitMax    = 10
	loginRateLimitWindow = time.Minute
	maxRateLimitBuckets  = 4096
)

type loginLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{buckets: make(map[string][]time.Time)}
}

func (l *loginLimiter) allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-loginRateLimitWindow)
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.buckets[key]; !exists && len(l.buckets) >= maxRateLimitBuckets {
		for k, ts := range l.buckets {
			if len(ts) == 0 || !ts[len(ts)-1].After(cutoff) {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= maxRateLimitBuckets {
			type bucketAge struct {
				key  string
				last time.Time
			}
			ages := make([]bucketAge, 0, len(l.buckets))
			for k, ts := range l.buckets {
				var last time.Time
				if len(ts) > 0 {
					last = ts[len(ts)-1]
				}
				ages = append(ages, bucketAge{key: k, last: last})
			}
			sort.Slice(ages, func(i, j int) bool { return ages[i].last.Before(ages[j].last) })
			target := maxRateLimitBuckets - maxRateLimitBuckets/16
			if target >= maxRateLimitBuckets {
				target = maxRateLimitBuckets - 1
			}
			for i := 0; i < len(ages) && len(l.buckets) > target; i++ {
				delete(l.buckets, ages[i].key)
			}
		}
	}
	prev := l.buckets[key]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= loginRateLimitMax {
		l.buckets[key] = kept
		return false
	}
	l.buckets[key] = append(kept, now)
	return true
}

type AuthService struct {
	cfg     config.Config
	control *store.ControlStore
	limiter *loginLimiter
}

func NewAuthService(cfg config.Config, ctrl *store.ControlStore) *AuthService {
	return &AuthService{
		cfg:     cfg,
		control: ctrl,
		limiter: newLoginLimiter(),
	}
}

func (a *AuthService) EnsureBootstrapAdmin() (*store.UserRecord, error) {
	cnt, err := a.control.CountUsers()
	if err != nil {
		return nil, err
	}
	if cnt > 0 {
		if u, err := a.control.GetUserByUsername(a.cfg.BootstrapAdmin); err == nil {
			return u, nil
		}
		list, err := a.control.ListUsers()
		if err != nil {
			return nil, err
		}
		if len(list) > 0 {
			return list[0], nil
		}
	}

	pass := strings.TrimSpace(a.cfg.BootstrapPass)
	generated := false
	if pass == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		pass = hex.EncodeToString(buf)
		generated = true
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	u := &store.UserRecord{
		Username:      a.cfg.BootstrapAdmin,
		PasswordHash:  string(hash),
		DisplayName:   "Administrator",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: filepath.Join(a.cfg.WorkspaceBaseDir, a.cfg.BootstrapAdmin),
		SkillsRoot:    filepath.Join(a.cfg.DataDir, "skills", a.cfg.BootstrapAdmin),
		AllowedAgents: []string{"*"},
		AllowedModels: []string{"*"},
	}
	if err := a.control.CreateUser(u); err != nil {
		return nil, err
	}
	tc := a.TenantContext(u)
	_ = tc.EnsureDirs()
	if generated {
		slog.Warn("im 小明 generated first-boot bootstrap admin password (set IM_XIAOMING_ADMIN_PASS to customize)",
			"username", u.Username, "password", pass)
	}
	return u, nil
}

func (a *AuthService) TenantContext(u *store.UserRecord) *tenant.Context {
	return &tenant.Context{
		UserID:        u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		WorkspaceRoot: u.WorkspaceRoot,
		SkillsRoot:    u.SkillsRoot,
		RuntimeRoot:   filepath.Join(a.cfg.DataDir, "runtime", u.Username),
		AllowedAgents: u.AllowedAgents,
		AllowedModels: u.AllowedModels,
		QuotaLimit2h:  u.QuotaLimit2h,
		QuotaLimitDay: u.QuotaLimitDay,
	}
}

// AuthenticateRequest resolves credentials strictly from HttpOnly Cookie or Authorization Bearer header.
// Query-string tokens are intentionally rejected and no per-request MkdirAll syscalls are performed.
func (a *AuthService) AuthenticateRequest(r *http.Request) (*tenant.Context, *store.UserRecord, bool, error) {
	token := ""
	usedCookie := false
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		token = c.Value
		usedCookie = true
	}
	if token == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			token = strings.TrimSpace(auth[7:])
		}
	}
	if token == "" {
		return nil, nil, false, tenant.ErrUnauthenticated
	}
	u, err := a.control.ResolveToken(token)
	if err != nil || u.Disabled {
		return nil, nil, false, tenant.ErrUnauthenticated
	}
	return a.TenantContext(u), u, usedCookie, nil
}

func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		if first, _, _ := strings.Cut(proto, ","); strings.EqualFold(strings.TrimSpace(first), "https") {
			return true
		}
	}
	return false
}

// IsAllowedOrigin enforces same-origin (or explicitly configured AllowedOrigins) to prevent CSWSH and CSRF.
func (a *AuthService) IsAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if r.Host != "" && strings.EqualFold(u.Host, r.Host) {
		if !requestIsHTTPS(r) || scheme == "https" {
			return true
		}
	}
	for _, allowed := range a.cfg.AllowedOrigins {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(allowed), "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}

func clientIPKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func (a *AuthService) HandleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.IsAllowedOrigin(r) {
		writeErr(w, http.StatusForbidden, "origin not allowed")
		return
	}
	ipKey := "ip:" + clientIPKey(r)
	if !a.limiter.allow(ipKey) {
		writeErr(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSONBody(w, r, 64*1024, false, &req, "request body too large", "invalid json") {
		return
	}
	username := strings.TrimSpace(req.Username)
	if username != "" && !a.limiter.allow("user:"+strings.ToLower(username)) {
		writeErr(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	u, err := a.control.GetUserByUsername(username)
	if err != nil || u.Disabled {
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)); err != nil {
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to generate session token")
		return
	}
	token := hex.EncodeToString(tokBytes)
	exp := time.Now().UTC().Add(14 * 24 * time.Hour)
	if err := a.control.SaveToken(token, u.ID, exp); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.cfg.CookieSecure && requestIsHTTPS(r),
		Expires:  exp,
	})
	resp := map[string]any{"user": u}
	if r.Header.Get("Origin") == "" {
		resp["token"] = token
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *AuthService) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.IsAllowedOrigin(r) {
		writeErr(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = a.control.DeleteToken(c.Value)
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		_ = a.control.DeleteToken(strings.TrimSpace(auth[7:]))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.cfg.CookieSecure && requestIsHTTPS(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AuthService) HandleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, u, _, err := a.AuthenticateRequest(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "version": a.cfg.Version})
}

func (a *AuthService) RequireAuth(next func(http.ResponseWriter, *http.Request, *tenant.Context)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tc, _, usedCookie, err := a.AuthenticateRequest(r)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		if usedCookie && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !a.IsAllowedOrigin(r) {
				writeErr(w, http.StatusForbidden, "cross-origin mutation forbidden")
				return
			}
		}
		next(w, r, tc)
	}
}
