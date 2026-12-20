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

	"github.com/google/uuid"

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

type authFlow struct {
	mu        sync.Mutex
	state     AuthFlowState
	user      int64
	agent     string
	binding   string
	cancel    context.CancelFunc
	response  chan AuthResponse
	submitted bool
}

func (f *authFlow) snapshot() AuthFlowState {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.state
	if s.Interaction != nil {
		copy := *s.Interaction
		s.Interaction = &copy
	}
	return s
}

func (f *authFlow) waitFor(interaction AuthInteraction) {
	f.mu.Lock()
	defer f.mu.Unlock()
	interaction.ID = uuid.NewString()
	f.state.Phase = "waiting"
	f.state.Interaction = &interaction
	f.submitted = false
}

func (f *authFlow) phase(phase, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.Phase = phase
	f.state.Message = message
	f.state.Interaction = nil
}

func (f *authFlow) respond(v AuthResponse) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.state.Interaction
	if f.state.Phase != "waiting" || i == nil || i.ID != v.InteractionID {
		return ErrAuthInput
	}
	switch i.Type {
	case "credentials":
		if f.submitted || len(v.Values) != len(i.Fields) {
			return ErrAuthInput
		}
		for _, field := range i.Fields {
			value := strings.TrimSpace(v.Values[field.Name])
			if len(value) == 0 || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
				return ErrAuthInput
			}
			v.Values[field.Name] = value
		}
	case "terminal":
		if v.Key != "" {
			if v.Data != "" || terminalKeys[v.Key] == "" {
				return ErrAuthInput
			}
		} else if len(v.Data) == 0 || len(v.Data) > 4096 || strings.ContainsAny(strings.TrimRight(v.Data, "\r\n"), "\x00\r\n\x1b") {
			return ErrAuthInput
		}
	case "browser":
		if f.submitted || (v.Action != "accept" && v.Action != "decline") {
			return ErrAuthInput
		}
	default:
		return ErrAuthInput
	}
	select {
	case f.response <- v:
		f.submitted = true
		return nil
	default:
		return ErrAuthBusy
	}
}

func (f *authFlow) input(ctx context.Context) (AuthResponse, error) {
	select {
	case v := <-f.response:
		return v, nil
	case <-ctx.Done():
		return AuthResponse{}, ctx.Err()
	}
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

var (
	minimaxSecretLineRe = regexp.MustCompile(`(?im)^\s*(?:api_?key|access_?token|auth_?token|token)\s*:\s*['"]?([^\s'"#]+)`)
	codexProviderRe     = regexp.MustCompile(`(?m)^\s*model_provider\s*=\s*["']([^"']+)["']`)
	codexRequireOAIRe   = regexp.MustCompile(`(?m)^\s*requires_openai_auth\s*=\s*true\b`)
)

// QuickState inspects local credential artifacts and live ACP probe cache without
// spawning subprocesses, returning the agent's auth state, optional display detail
// (such as active relay name), and whether the caller can manage credentials.
func (s *AgentAuth) QuickState(tc *tenant.Context, ag *store.AgentRecord) (string, string, bool) {
	if s == nil || tc == nil || ag == nil {
		return "unknown", "", false
	}
	if ag.RelayID != "" {
		if tc.IsAdmin() && ag.AdminOnly {
			if relay, err := SavedRelay(s.control, "claude", ag.RelayID); err == nil {
				return "configured", relay.Name, false
			}
		}
		return "unknown", "", false
	}
	if ag.IsIsolated() {
		state, _, manage := s.isolatedState(tc, ag)
		return state, "", manage
	}
	canManage := s.writable(tc)
	if !ag.Enabled && !tc.IsAdmin() {
		return "unknown", "", canManage
	}

	policy := s.adapter.NonAdminAuthPolicy()
	hostHome, _ := os.UserHomeDir()
	var homeDir, xdgConfig, xdgData string
	if tc.IsAdmin() || policy == AuthPolicySharedRO {
		homeDir = hostHome
		xdgConfig = filepath.Join(hostHome, ".config")
		xdgData = filepath.Join(hostHome, ".local", "share")
		if tc.IsAdmin() {
			if isolated := strings.TrimSpace(ag.Env["HOME"]); isolated != "" && isManagedAccountPath(isolated) {
				homeDir = isolated
				xdgConfig = filepath.Join(isolated, ".config")
				xdgData = filepath.Join(isolated, ".local", "share")
			}
			if xc := strings.TrimSpace(ag.Env["XDG_CONFIG_HOME"]); xc != "" && isManagedAccountPath(xc) {
				xdgConfig = xc
			}
			if xd := strings.TrimSpace(ag.Env["XDG_DATA_HOME"]); xd != "" && isManagedAccountPath(xd) {
				xdgData = xd
			}
		}
	} else if tc.RuntimeRoot != "" {
		if safe, err := tenant.ResolveInside(tc.RuntimeRoot, "home"); err == nil {
			homeDir = safe
		}
		if safe, err := tenant.ResolveInside(tc.RuntimeRoot, "xdg-config"); err == nil {
			xdgConfig = safe
		}
		if safe, err := tenant.ResolveInside(tc.RuntimeRoot, "xdg-data"); err == nil {
			xdgData = safe
		}
	}

	hasEnvKey := hasAuthEnv(ag.Env)
	hasExtraSecrets := len(s.extraSecrets(tc, ag)) > 0
	hasLiveMeta := s.adapter != nil && s.adapter.HasLiveMeta(tc, ag.ID)

	desc := LookupProvider(ag)
	if desc != nil && desc.ID == "codex" {
		codexHome := ""
		if tc.IsAdmin() {
			codexHome = codexAuthHome(tc, ag)
		} else if policy == AuthPolicySharedRO {
			if p := strings.TrimSpace(ag.Env["CODEX_HOME"]); p != "" && !isManagedAccountPath(p) {
				codexHome = p
			} else if hostHome != "" {
				codexHome = filepath.Join(hostHome, ".codex")
			}
		} else {
			if safe, err := s.validateCodexHome(tc, ag); err == nil {
				codexHome = safe
			}
		}
		if relay := readCodexRelayConfig(codexHome); relay != nil {
			s.matchRelayProfile(tc, relay)
			return "configured", relay.Name, canManage
		}
		if st := quickCodexState(codexHome, ag.Env); st != "" {
			return st, "", canManage
		}
		if hasLiveMeta {
			return "connected", "", canManage
		}
		return "signedOut", "", canManage
	}

	if desc != nil && desc.ID != "custom-acp" {
		if desc.ID == "kimi" {
			if hasEnvKey || hasExtraSecrets {
				return "configured", "", canManage
			}
			if state := kimiLoginState(homeDir); state != "" {
				return state, "", canManage
			}
		}
		foundLocal := false
		for _, rel := range desc.QuickAuthHomeFiles {
			if anyNonEmptyFile(filepath.Join(homeDir, rel)) {
				foundLocal = true
				break
			}
		}
		if !foundLocal {
			for _, rel := range desc.QuickAuthXDGConfig {
				if anyNonEmptyFile(filepath.Join(xdgConfig, rel)) {
					foundLocal = true
					break
				}
			}
		}
		if !foundLocal {
			for _, rel := range desc.QuickAuthXDGData {
				if anyNonEmptyFile(filepath.Join(xdgData, rel)) {
					foundLocal = true
					break
				}
			}
		}
		if !foundLocal {
			for _, rel := range desc.QuickAuthSecretYAML {
				if fileMatchesSecretYAML(filepath.Join(homeDir, rel)) {
					foundLocal = true
					break
				}
			}
		}
		if foundLocal {
			st := desc.QuickAuthState
			if st == "" {
				st = "connected"
			}
			return st, "", canManage
		}
		if hasExtraSecrets || hasEnvKey {
			return "configured", "", canManage
		}
		if hasLiveMeta && desc.ID != "kimi" && desc.ID != "minimax" {
			return "connected", "", canManage
		}
		return "signedOut", "", canManage
	}

	if hasExtraSecrets || hasEnvKey {
		return "configured", "", canManage
	}
	if hasLiveMeta {
		return "connected", "", canManage
	}
	return "unknown", "", canManage
}

func quickCodexState(codexHome string, env map[string]string) string {
	hasCustomProvider := false
	requiresOpenAI := false
	if codexHome != "" {
		if rawCfg, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil && len(rawCfg) <= 256<<10 {
			if m := codexProviderRe.FindSubmatch(rawCfg); len(m) == 2 {
				provider := strings.ToLower(strings.TrimSpace(string(m[1])))
				if provider != "" && provider != "openai" {
					hasCustomProvider = true
					requiresOpenAI = codexRequireOAIRe.Match(rawCfg)
				}
			}
		}
	}

	hasChatGPTTokens := false
	hasAPIKey := strings.TrimSpace(env["OPENAI_API_KEY"]) != "" || strings.TrimSpace(env["CODEX_API_KEY"]) != ""
	if codexHome != "" {
		if rawAuth, err := os.ReadFile(filepath.Join(codexHome, "auth.json")); err == nil && len(rawAuth) <= 256<<10 {
			var auth struct {
				AuthMode     string `json:"auth_mode"`
				OpenAIAPIKey string `json:"OPENAI_API_KEY"`
				CodexAPIKey  string `json:"CODEX_API_KEY"`
				Tokens       *struct {
					AccessToken string `json:"access_token"`
					IDToken     string `json:"id_token"`
				} `json:"tokens"`
			}
			if json.Unmarshal(rawAuth, &auth) == nil {
				if auth.AuthMode == "chatgpt" && auth.Tokens != nil &&
					(strings.TrimSpace(auth.Tokens.AccessToken) != "" || strings.TrimSpace(auth.Tokens.IDToken) != "") {
					hasChatGPTTokens = true
				}
				if strings.TrimSpace(auth.OpenAIAPIKey) != "" || strings.TrimSpace(auth.CodexAPIKey) != "" {
					hasAPIKey = true
				}
			}
		}
	}

	if hasCustomProvider && !requiresOpenAI {
		return "noAuthRequired"
	}
	if hasChatGPTTokens {
		return "connected"
	}
	if hasAPIKey {
		return "configured"
	}
	return ""
}

func hasAuthEnv(env map[string]string) bool {
	for k, v := range env {
		if authEnvName.MatchString(k) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func hasArgContaining(args []string, needle string) bool {
	for _, a := range args {
		if strings.Contains(strings.ToLower(a), needle) {
			return true
		}
	}
	return false
}

func anyNonEmptyFile(paths ...string) bool {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return true
		}
	}
	return false
}

func fileMatchesSecretYAML(path string) bool {
	if path == "" {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > 256<<10 {
		return false
	}
	return minimaxSecretLineRe.Match(raw)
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

func (s *AgentAuth) binding(tc *tenant.Context, ag *store.AgentRecord) string {
	if ag.IsIsolated() {
		return fmt.Sprintf("isolated:%d:%s", tc.UserID, ag.ID)
	}
	if ag.RelayID != "" {
		return "relay:" + ag.ID + ":" + ag.RelayID
	}
	if ag.Backend == "codex" {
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
	if d := LookupProvider(ag); tc.IsAdmin() && d != nil {
		unlock, err := account.Lock(ctx, d.ID, ag.Env)
		if err != nil {
			return status
		}
		defer unlock()
	}
	if ag.Backend == "codex" {
		if home, err := s.validateCodexHome(tc, ag); err == nil {
			status.SupportsRelay = s.writable(tc)
			if tc.IsAdmin() {
				status.RelayProfiles = s.listAdminRelayViews(tc)
			}
			if relay := readCodexRelayConfig(home); relay != nil {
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

func (s *AgentAuth) latest(user int64, agent string) *authFlow {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *authFlow
	for _, flow := range s.flows {
		if flow.user == user && flow.agent == agent && (latest == nil || flow.state.ExpiresAt.After(latest.state.ExpiresAt)) {
			latest = flow
		}
	}
	return latest
}

func (s *AgentAuth) Flow(tc *tenant.Context, ag *store.AgentRecord, id string) (*authFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.flows[id]
	if f == nil || f.user != tc.UserID || f.agent != ag.ID || f.binding != s.binding(tc, ag) {
		return nil, ErrAuthFlow
	}
	return f, nil
}

func (s *AgentAuth) ReadFlow(tc *tenant.Context, ag *store.AgentRecord, id string) (AuthFlowState, error) {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return AuthFlowState{}, err
	}
	return f.snapshot(), nil
}

func (s *AgentAuth) Respond(tc *tenant.Context, ag *store.AgentRecord, id string, v AuthResponse) error {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return err
	}
	return f.respond(v)
}

func (s *AgentAuth) Cancel(tc *tenant.Context, ag *store.AgentRecord, id string) error {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return err
	}
	f.cancel()
	return nil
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
	if ag.Backend == "codex" {
		if _, err := s.validateCodexHome(tc, ag); err != nil || (method != "chatgptDeviceCode" && method != "apiKey") {
			return AuthFlowState{}, ErrAuthUnsupported
		}
	}
	return s.run(tc, ag, func(ctx context.Context, f *authFlow) error {
		if ag.Backend == "codex" {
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
	return s.run(tc, ag, func(ctx context.Context, f *authFlow) error {
		if ag.Backend == "codex" {
			return s.codexLogout(ctx, tc, ag)
		}
		return s.acpLogout(ctx, tc, ag)
	})
}

func (s *AgentAuth) run(tc *tenant.Context, ag *store.AgentRecord, work func(context.Context, *authFlow) error) (AuthFlowState, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return AuthFlowState{}, ErrAuthUnsupported
	}
	for id, f := range s.flows {
		if time.Now().After(f.state.ExpiresAt.Add(5 * time.Minute)) {
			delete(s.flows, id)
		}
	}
	if len(s.flows) >= 128 {
		s.mu.Unlock()
		return AuthFlowState{}, ErrAuthBusy
	}
	binding := s.binding(tc, ag)
	finish, err := s.adapter.beginAuthChange(binding, ag.ID)
	if err != nil {
		s.mu.Unlock()
		return AuthFlowState{}, err
	}
	expires := time.Now().Add(12 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	f := &authFlow{state: AuthFlowState{ID: uuid.NewString(), Phase: "starting", ExpiresAt: expires}, user: tc.UserID, agent: ag.ID, binding: binding, cancel: cancel, response: make(chan AuthResponse, 1)}
	s.flows[f.state.ID] = f
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer cancel()
		var err error
		if d := LookupProvider(ag); tc.IsAdmin() && d != nil {
			var unlock func()
			unlock, err = account.Lock(ctx, d.ID, ag.Env)
			if err == nil {
				err = work(ctx, f)
				unlock()
			}
		} else {
			err = work(ctx, f)
		}
		finish()
		if s.onChange != nil {
			s.onChange(ag.ID)
		}
		switch {
		case err == nil:
			f.phase("succeeded", "")
		case errors.Is(ctx.Err(), context.Canceled):
			f.phase("cancelled", "登录已取消")
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			f.phase("failed", "登录已超时，请重试")
		default:
			f.phase("failed", err.Error())
		}
		select {
		case discarded := <-f.response:
			clear(discarded.Values)
		default:
		}
	}()
	return f.snapshot(), nil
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
	if s == nil || ag.Backend == "codex" || !s.writable(tc) {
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

func agentMetaKey(tc *tenant.Context, agentID string) string {
	if tc == nil {
		return agentID
	}
	return fmt.Sprintf("%s\x00%d", agentID, tc.UserID)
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
	var retired []*connClient
	for key, conn := range a.conns {
		if conn != nil && conn.authBinding == binding {
			retired = append(retired, conn)
			affected[key.agentID] = true
			delete(a.conns, key)
		}
	}
	a.mu.Unlock()
	for _, conn := range retired {
		if a.policy != nil {
			a.policy.CancelThreadApprovals(conn.tc.UserID, conn.threadID)
		}
		conn.close()
	}
	return func() {
		a.mu.Lock()
		for key, entry := range a.metaCache {
			id, _, _ := strings.Cut(key, "\x00")
			if affected[id] || entry.binding == binding {
				delete(a.metaCache, key)
			}
		}
		delete(a.authChanging, binding)
		a.mu.Unlock()
	}, nil
}
