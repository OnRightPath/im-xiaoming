// Provider authentication flow, interaction contracts (browser, deviceCode,
// terminal, credentials), credential binding, and ACP auth discovery in this
// package are adapted from T3 Code (https://github.com/pingdotgg/t3code,
// commit 107a69e1c25f77c1067ab2238645329a09bd63dc, MIT License).
package acp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var (
	ErrAuthBusy        = errors.New("此账号正在登录或退出")
	ErrAuthFlow        = errors.New("登录流程已结束或不可访问")
	ErrAuthInput       = errors.New("登录输入无效或已提交")
	ErrAuthUnsupported = errors.New("此代理的登录方式在当前服务器不可用")
)

type AuthField struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

type AuthMethod struct {
	Kind string `json:"kind,omitempty"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type AuthInteraction struct {
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	URL      string      `json:"url,omitempty"`
	UserCode string      `json:"userCode,omitempty"`
	Fields   []AuthField `json:"fields,omitempty"`
	Output   string      `json:"output,omitempty"`
}

type AuthFlowState struct {
	ID          string           `json:"flowId"`
	Phase       string           `json:"phase"`
	ExpiresAt   time.Time        `json:"expiresAt"`
	Message     string           `json:"message,omitempty"`
	Interaction *AuthInteraction `json:"interaction,omitempty"`
}

type AuthStatus struct {
	State         string            `json:"state"`
	Methods       []AuthMethod      `json:"methods"`
	CanLogout     bool              `json:"canLogout"`
	Flow          *AuthFlowState    `json:"flow,omitempty"`
	Hint          string            `json:"hint,omitempty"`
	SupportsRelay bool              `json:"supportsRelay,omitempty"`
	ActiveRelay   *RelayActiveInfo  `json:"activeRelay,omitempty"`
	RelayProfiles []store.RelayView `json:"relayProfiles,omitempty"`
}

type AuthResponse struct {
	InteractionID string            `json:"interactionId"`
	Values        map[string]string `json:"values"`
	Data          string            `json:"data"`
	Key           string            `json:"key"`
	Action        string            `json:"action"`
}

type AgentAuth struct {
	adapter       *Adapter
	control       *store.ControlStore
	managedRoot   string
	agentHomesDir string
	secretsDir    string
	onChange      func(string)
	mu            sync.Mutex
	flows         map[string]*authFlow
	closed        bool
	wg            sync.WaitGroup
}

func NewAgentAuth(adapter *Adapter, managedRoot, dataDir string, onChange func(string)) *AgentAuth {
	homesDir := ""
	if strings.TrimSpace(dataDir) != "" {
		homesDir = filepath.Join(dataDir, "agent-homes")
	}
	s := &AgentAuth{
		adapter:       adapter,
		managedRoot:   managedRoot,
		agentHomesDir: homesDir,
		secretsDir:    filepath.Join(dataDir, "agent-auth"),
		onChange:      onChange,
		flows:         make(map[string]*authFlow),
	}
	adapter.agentAuth = s
	return s
}

// AgentHomesDir returns the server-managed directory for isolated cloned agent homes.
func (s *AgentAuth) AgentHomesDir() string {
	if s == nil {
		return ""
	}
	return s.agentHomesDir
}

// HasIsolatedHome reports whether an agent points to an isolated per-instance credential directory.
func (s *AgentAuth) HasIsolatedHome(ag *store.AgentRecord) bool {
	if ag == nil {
		return false
	}
	if p := strings.TrimSpace(ag.Env["CODEX_HOME"]); p != "" && isManagedAccountPath(p) {
		return true
	}
	if p := strings.TrimSpace(ag.Env["IM_XIAOMING_ISOLATED_HOME"]); p != "" {
		return true
	}
	if p := strings.TrimSpace(ag.Env["HOME"]); p != "" && isManagedAccountPath(p) {
		return true
	}
	return false
}

func (s *AgentAuth) SetControlStore(ctrl *store.ControlStore) {
	if s != nil {
		s.control = ctrl
	}
}

func (s *AgentAuth) Close() {
	s.mu.Lock()
	s.closed = true
	for _, f := range s.flows {
		f.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *AgentAuth) writable(tc *tenant.Context) bool {
	return tc.IsAdmin() || (s.adapter.NonAdminAuthPolicy() == AuthPolicyIsolated && s.adapter.sandbox != nil)
}

func codexAuthHome(tc *tenant.Context, ag *store.AgentRecord) string {
	if !tc.IsAdmin() {
		return nonAdminCodexHome(tc)
	}
	if path := strings.TrimSpace(ag.Env["CODEX_HOME"]); path != "" {
		return path
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

func canonicalAuthPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func isCodexAgent(ag *store.AgentRecord) bool {
	d := LookupProvider(ag)
	return d != nil && d.ID == "codex"
}

func (s *AgentAuth) binding(tc *tenant.Context, ag *store.AgentRecord) string {
	if ag.IsIsolated() {
		return fmt.Sprintf("isolated:%d:%s", tc.UserID, ag.ID)
	}
	if ag.RelayID != "" {
		return "relay:" + ag.ID + ":" + ag.RelayID
	}
	if isCodexAgent(ag) {
		if !tc.IsAdmin() && s.adapter.NonAdminAuthPolicy() == AuthPolicySharedRO {
			admin := *tc
			admin.Role = tenant.RoleAdmin
			return "codex:" + canonicalAuthPath(codexAuthHome(&admin, ag))
		}
		return "codex:" + canonicalAuthPath(codexAuthHome(tc, ag))
	}
	// Instances using one provider's default home may share its native account;
	// custom ACP or isolated-home clones get per-instance bindings.
	identity := ag.Backend
	if identity == "acp" || identity == "custom-acp" || s.HasIsolatedHome(ag) {
		identity += ":" + ag.ID
	}
	if tc.IsAdmin() || s.adapter.NonAdminAuthPolicy() == AuthPolicySharedRO {
		return "host:" + identity
	}
	return fmt.Sprintf("user:%d:%s", tc.UserID, identity)
}

func matchesManagedAccountDir(rootDir, agentID, candidateDir string) bool {
	if rootDir == "" || agentID == "" || candidateDir == "" {
		return false
	}
	root, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return false
	}
	expected := filepath.Join(root, agentID)
	target := filepath.Join(rootDir, agentID)
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() {
		return false
	}
	cleanDir := filepath.Clean(candidateDir)
	if cleanDir != filepath.Clean(target) && cleanDir != expected {
		return false
	}
	return canonicalAuthPath(candidateDir) == expected
}

func (s *AgentAuth) validateCodexHome(tc *tenant.Context, ag *store.AgentRecord) (string, error) {
	dir := codexAuthHome(tc, ag)
	if dir == "" || !filepath.IsAbs(dir) {
		return "", ErrAuthUnsupported
	}
	if !tc.IsAdmin() {
		if tc.RuntimeRoot == "" {
			return "", ErrAuthUnsupported
		}
		safeDir, err := tenant.ResolveInside(tc.RuntimeRoot, dir)
		if err != nil {
			return "", ErrAuthUnsupported
		}
		for _, checkDir := range []string{filepath.Join(tc.RuntimeRoot, "home"), safeDir} {
			if info, err := os.Lstat(checkDir); err == nil && !info.IsDir() {
				return "", ErrAuthUnsupported
			}
		}
		dir = safeDir
		if st, err := os.Lstat(filepath.Join(dir, "config.toml")); err == nil && !st.Mode().IsRegular() {
			return "", ErrAuthUnsupported
		}
	}
	if ag.AdminOnly {
		if !tc.IsAdmin() || filepath.Base(ag.ID) != ag.ID || ag.ID == "." || ag.ID == ".." {
			return "", ErrAuthUnsupported
		}
		okManaged := matchesManagedAccountDir(s.managedRoot, ag.ID, dir)
		okCloned := matchesManagedAccountDir(s.agentHomesDir, ag.ID, dir)
		if !okManaged && !okCloned {
			return "", ErrAuthUnsupported
		}
	}
	for _, name := range []string{"auth.json", "auth.json.lock", "auth.lock"} {
		if st, err := os.Lstat(filepath.Join(dir, name)); err == nil && !st.Mode().IsRegular() {
			return "", ErrAuthUnsupported
		}
	}
	return dir, nil
}

func (s *AgentAuth) Status(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) AuthStatus {
	status := AuthStatus{State: "unknown", Methods: []AuthMethod{}}
	if ag.RelayID != "" {
		status.State, status.Hint, _ = s.QuickState(tc, ag)
		return status
	}
	if f := s.latest(tc.UserID, ag.ID); f != nil {
		snapshot := f.snapshot()
		status.Flow = &snapshot
		if snapshot.Phase == "starting" || snapshot.Phase == "waiting" || snapshot.Phase == "verifying" {
			return status
		}
	}
	if ag.IsIsolated() {
		state, hint, manage := s.isolatedState(tc, ag)
		status.State, status.Hint, status.CanLogout = state, hint, state == "configured"
		if manage {
			status.Methods = []AuthMethod{{ID: "isolated", Name: "保存隔离代理专用凭据", Kind: "credentials"}}
		}
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	isCodex := isCodexAgent(ag)
	var codexHome string
	codexHomeValid := false
	if isCodex {
		if home, err := s.validateCodexHome(tc, ag); err == nil {
			codexHome = home
			codexHomeValid = true
		}
	}
	if d := LookupProvider(ag); tc.IsAdmin() && d != nil && (!isCodex || codexHomeValid) {
		unlock, err := account.Lock(ctx, d.ID, ag.Env)
		if err != nil {
			return status
		}
		defer unlock()
	}
	if isCodex {
		if codexHomeValid {
			status.SupportsRelay = s.writable(tc)
			if tc.IsAdmin() {
				status.RelayProfiles = s.listAdminRelayViews(tc)
			}
			if relay := readCodexRelayConfig(codexHome); relay != nil {
				s.matchRelayProfile(tc, relay)
				status.ActiveRelay = relay
				status.State = "configured"
				if s.writable(tc) {
					status.Methods = []AuthMethod{{Kind: "deviceCode", ID: "chatgptDeviceCode", Name: "ChatGPT 设备码"}, {Kind: "credentials", ID: "apiKey", Name: "OpenAI API 密钥"}}
					status.CanLogout = true
				}
			} else {
				status.State, _ = s.codexStatus(ctx, tc, ag)
				if s.writable(tc) {
					status.Methods = []AuthMethod{{Kind: "deviceCode", ID: "chatgptDeviceCode", Name: "ChatGPT 设备码"}, {Kind: "credentials", ID: "apiKey", Name: "OpenAI API 密钥"}}
					status.CanLogout = status.State == "connected" || status.State == "configured"
				}
			}
		}
	} else {
		status.State, status.Methods, status.CanLogout = s.acpStatus(ctx, tc, ag)
	}
	if d := LookupProvider(ag); d != nil && (d.ID == "kimi" || d.ID == "minimax") {
		if st, _, _ := s.QuickState(tc, ag); st == "signedOut" {
			status.State = st
			status.CanLogout = false
		}
	}
	if !s.writable(tc) {
		status.Hint = "此代理的凭据由服务器管理。"
	} else if len(status.Methods) == 0 {
		status.Hint = "应用内登录不可用。请在服务器上按代理的官方说明登录，然后刷新状态。"
	}
	return status
}

func (s *AgentAuth) Start(tc *tenant.Context, ag *store.AgentRecord, method string) (AuthFlowState, error) {
	if ag.RelayID != "" {
		return AuthFlowState{}, ErrAuthUnsupported
	}
	if ag.IsIsolated() {
		if method != "isolated" {
			return AuthFlowState{}, ErrAuthUnsupported
		}
		return s.isolatedAuth(tc, ag, false)
	}
	if !s.writable(tc) || method == "" || len(method) > 128 {
		return AuthFlowState{}, ErrAuthUnsupported
	}
	isCodex := isCodexAgent(ag)
	if isCodex {
		if _, err := s.validateCodexHome(tc, ag); err != nil || (method != "chatgptDeviceCode" && method != "apiKey") {
			return AuthFlowState{}, ErrAuthUnsupported
		}
	}
	return s.run(tc, ag, func(ctx context.Context, f *authFlow) error {
		if isCodex {
			return s.codexLogin(ctx, tc, ag, method, f)
		}
		return s.acpLogin(ctx, tc, ag, method, f)
	})
}

func (s *AgentAuth) Logout(tc *tenant.Context, ag *store.AgentRecord) (AuthFlowState, error) {
	if ag.RelayID != "" {
		return AuthFlowState{}, ErrAuthUnsupported
	}
	if ag.IsIsolated() {
		return s.isolatedAuth(tc, ag, true)
	}
	if !s.writable(tc) {
		return AuthFlowState{}, ErrAuthUnsupported
	}
	isCodex := isCodexAgent(ag)
	if isCodex {
		if _, err := s.validateCodexHome(tc, ag); err != nil {
			return AuthFlowState{}, ErrAuthUnsupported
		}
	}
	return s.run(tc, ag, func(ctx context.Context, f *authFlow) error {
		if isCodex {
			return s.codexLogout(ctx, tc, ag)
		}
		return s.acpLogout(ctx, tc, ag)
	})
}

var authEnvName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,62}_(API_KEY|AUTH_TOKEN|ACCESS_TOKEN|TOKEN|SECRET_KEY|PASSWORD)$`)

func (s *AgentAuth) credentialsPath(tc *tenant.Context, ag *store.AgentRecord) string {
	user := tc.UserID
	if tc.IsAdmin() && !ag.IsIsolated() {
		user = 0 // Admins who manage the same instance share its credential source.
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", user, ag.Backend, ag.ID)))
	return filepath.Join(s.secretsDir, fmt.Sprintf("%x.json", key))
}

func (s *AgentAuth) extraSecrets(tc *tenant.Context, ag *store.AgentRecord) map[string]string {
	if s == nil || isCodexAgent(ag) || !s.writable(tc) {
		return nil
	}
	raw, err := os.ReadFile(s.credentialsPath(tc, ag))
	if err != nil || len(raw) > 32768 {
		return nil
	}
	var values map[string]string
	if json.Unmarshal(raw, &values) != nil {
		return nil
	}
	for name := range values {
		if !authEnvName.MatchString(name) {
			delete(values, name)
		}
	}
	return values
}

func (s *AgentAuth) saveSecrets(tc *tenant.Context, ag *store.AgentRecord, values map[string]string) error {
	if err := os.MkdirAll(s.secretsDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.secretsDir, ".credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(values)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), s.credentialsPath(tc, ag))
}

func (a *Adapter) beginAuthChange(binding, agentID string) (func(), error) {
	a.mu.Lock()
	if a.authChanging[binding] {
		a.mu.Unlock()
		return nil, ErrAuthBusy
	}
	a.authChanging[binding] = true
	a.authEpoch[binding]++
	for run := range a.guestRuns {
		if run.binding == binding {
			run.cancel()
		}
	}
	affected := map[string]bool{agentID: true}
	retired := a.detachConnsLocked(func(key poolKey, conn *connClient) bool {
		if conn.authBinding == binding {
			affected[key.agentID] = true
			return true
		}
		return false
	})
	a.mu.Unlock()
	for _, conn := range retired {
		if a.policy != nil {
			a.policy.CancelThreadApprovals(conn.policyUserID(), conn.threadID)
		}
		conn.close()
	}
	return func() {
		a.mu.Lock()
		for key, entry := range a.metaCache {
			if affected[key.agentID] || entry.binding == binding {
				delete(a.metaCache, key)
			}
		}
		delete(a.authChanging, binding)
		a.mu.Unlock()
	}, nil
}
