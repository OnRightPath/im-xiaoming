package acp

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var ErrRelayInvalid = errors.New("中转站配置无效，请检查地址和 API 密钥")

// RelayActiveInfo describes the active relay configuration currently written in CODEX_HOME.
type RelayActiveInfo struct {
	ProfileID string `json:"profileId,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Name      string `json:"name,omitempty"`
	BaseURL   string `json:"baseUrl"`
	HasKey    bool   `json:"hasKey"`
}

// RelayApplyRequest selects a saved relay profile or configures a custom relay endpoint.
type RelayApplyRequest struct {
	ProfileID   string `json:"profileId"`
	Name        string `json:"name"`
	BaseURL     string `json:"baseUrl"`
	APIKey      string `json:"apiKey"`
	SaveProfile bool   `json:"saveProfile"`
}

// Claude's client appends /v1/messages itself. Use a single HTTPS origin
// for both the local client and the sandbox model gateway.
func NormalizeProviderRelay(provider, raw string) (string, error) {
	switch provider {
	case "", "codex":
		return NormalizeRelayBaseURL(raw)
	case "claude":
		u, err := url.Parse(strings.TrimSpace(raw))
		if err == nil && u.Scheme == "https" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" &&
			(u.Port() == "" || u.Port() == "443") && (strings.TrimRight(u.Path, "/") == "" || strings.TrimRight(u.Path, "/") == "/v1") {
			host := strings.ToLower(u.Hostname())
			if isolated.ValidModelHost(host) {
				return "https://" + host, nil
			}
		}
		return "", errors.New("Claude 中转需要 HTTPS 域名，例如 https://relay.example.com")
	}
	return "", ErrRelayInvalid
}

// SavedRelay never combines a saved key with an endpoint from the request.
func SavedRelay(ctrl *store.ControlStore, provider, id string) (*store.RelayProfile, error) {
	if ctrl == nil || id == "" {
		return nil, ErrRelayInvalid
	}
	p, err := ctrl.GetRelayProfile(id)
	if err != nil || p.Provider != provider || strings.TrimSpace(p.APIKey) == "" || len(p.APIKey) > 4096 || strings.ContainsAny(p.APIKey, "\x00\r\n") {
		return nil, ErrRelayInvalid
	}
	p.BaseURL, err = NormalizeProviderRelay(provider, p.BaseURL)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// A new Codex instance must never overwrite the default or a previous account's files.
func CreateCodexRelayAgent(ctrl *store.ControlStore, root string, ag *store.AgentRecord, p *store.RelayProfile) error {
	if ctrl == nil || ag == nil || p == nil || root == "" || p.Provider != "codex" || ag.Backend != "codex" || !ag.AdminOnly || filepath.Base(ag.ID) != ag.ID || ag.ID == "." || ag.ID == ".." {
		return ErrRelayInvalid
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	dir := filepath.Join(root, ag.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("此 ID 已有账号目录，请换一个 ID")
		}
		return err
	}
	if ag.Env == nil {
		ag.Env = make(map[string]string)
	}
	ag.Env["CODEX_HOME"] = dir
	err := writeCodexRelayConfigTx(dir, p.ID, p.Name, p.BaseURL, p.APIKey, writeFileAtomicMode, func() error { return ctrl.CreateAgent(ag) })
	if err != nil {
		_ = os.Remove(dir)
	}
	return err
}

// NormalizeRelayBaseURL validates and normalizes a relay base URL.
// Bare origins such as "https://relay.example.com" or "https://relay.example.com/" automatically receive "/v1".
func NormalizeRelayBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 1024 || strings.ContainsAny(s, "\x00\r\n\t ") {
		return "", ErrRelayInvalid
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return "", ErrRelayInvalid
	}
	u.Fragment = ""
	u.RawQuery = ""
	path := strings.TrimRight(u.Path, "/")
	if path == "" {
		path = "/v1"
	}
	u.Path = path
	return u.String(), nil
}

func relayHostLabel(rawURL string) string {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimSpace(rawURL)
}

// SeedRelayProfilesFromAgents discovers any pre-configured Codex relay
// into relay_profiles when the table is still empty.
func SeedRelayProfilesFromAgents(ctrl *store.ControlStore) {
	if ctrl == nil {
		return
	}
	if existing, err := ctrl.ListRelayProfiles(); err == nil && len(existing) > 0 {
		return
	}
	agents, err := ctrl.ListAgents()
	if err != nil {
		return
	}
	seenURLs := map[string]bool{}
	for _, ag := range agents {
		if ag == nil || ag.Backend != "codex" {
			continue
		}
		codexHome := strings.TrimSpace(ag.Env["CODEX_HOME"])
		if codexHome == "" {
			continue
		}
		relay := readCodexRelayConfig(codexHome)
		if relay == nil || relay.BaseURL == "" || seenURLs[relay.BaseURL] {
			continue
		}
		key := readCodexAuthKey(codexHome, false)
		if key == "" {
			continue
		}
		name := relay.Name
		id := sanitizeProviderID(relay.Provider)
		if id == "relay" {
			id = "relay-" + uuid.NewString()[:8]
		}
		_ = ctrl.UpsertRelayProfile(&store.RelayProfile{
			ID:       id,
			Name:     name,
			BaseURL:  relay.BaseURL,
			APIKey:   key,
			Provider: "codex",
		})
		seenURLs[relay.BaseURL] = true
	}
}

func (s *AgentAuth) matchRelayProfile(tc *tenant.Context, info *RelayActiveInfo) {
	if s == nil || s.control == nil || info == nil || !tc.IsAdmin() {
		return
	}
	profiles, err := s.control.ListRelayProfiles()
	if err != nil {
		return
	}
	for _, p := range profiles {
		if p.Provider != "codex" {
			continue
		}
		normP, err := NormalizeRelayBaseURL(p.BaseURL)
		if err != nil {
			normP = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		}
		if strings.EqualFold(normP, info.BaseURL) {
			info.ProfileID = p.ID
			if strings.TrimSpace(p.Name) != "" {
				info.Name = p.Name
			}
			return
		}
	}
}

func (s *AgentAuth) listAdminRelayViews(tc *tenant.Context) []store.RelayView {
	if s == nil || s.control == nil || tc == nil || !tc.IsAdmin() {
		return nil
	}
	profiles, err := s.control.ListRelayProfiles()
	if err != nil || len(profiles) == 0 {
		return []store.RelayView{}
	}
	views := make([]store.RelayView, 0, len(profiles))
	for _, p := range profiles {
		if p.Provider == "codex" {
			views = append(views, p.ToView())
		}
	}
	return views
}

// ApplyRelay connects a Codex agent to either a saved relay profile or custom relay credentials.
func (s *AgentAuth) ApplyRelay(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, req RelayApplyRequest) (AuthStatus, error) {
	return s.applyRelayWithWriter(ctx, tc, ag, req, writeFileAtomicMode)
}

func (s *AgentAuth) applyRelayWithWriter(
	ctx context.Context,
	tc *tenant.Context,
	ag *store.AgentRecord,
	req RelayApplyRequest,
	writeFn func(path string, data []byte, mode os.FileMode) error,
) (AuthStatus, error) {
	if s == nil || s.adapter == nil || tc == nil || ag == nil || ag.Backend != "codex" || !s.writable(tc) {
		return AuthStatus{}, ErrAuthUnsupported
	}
	home, err := s.validateCodexHome(tc, ag)
	if err != nil {
		return AuthStatus{}, err
	}

	profileID := strings.TrimSpace(req.ProfileID)
	name := strings.TrimSpace(req.Name)
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)

	if profileID != "" && tc.IsAdmin() && s.control != nil {
		if saved, err := SavedRelay(s.control, "codex", profileID); err == nil {
			if baseURL != "" && apiKey == "" {
				normalized, err := NormalizeRelayBaseURL(baseURL)
				if err != nil || normalized != saved.BaseURL {
					return AuthStatus{}, ErrRelayInvalid
				}
			}
			if baseURL == "" {
				baseURL = saved.BaseURL
			}
			if name == "" {
				name = saved.Name
			}
			if apiKey == "" {
				apiKey = saved.APIKey
			}
		} else {
			return AuthStatus{}, ErrRelayInvalid
		}
	}

	normURL, err := NormalizeRelayBaseURL(baseURL)
	if err != nil {
		return AuthStatus{}, err
	}
	if apiKey == "" || len(apiKey) > 4096 || strings.ContainsAny(apiKey, "\x00\r\n") {
		return AuthStatus{}, ErrRelayInvalid
	}
	if name == "" {
		name = relayHostLabel(normURL)
	}

	saveProfile := req.SaveProfile && tc.IsAdmin() && s.control != nil
	if saveProfile && profileID == "" {
		profileID = "relay-" + uuid.NewString()[:8]
	}

	binding := s.binding(tc, ag)
	finish, err := s.adapter.beginAuthChange(binding, ag.ID)
	if err != nil {
		return AuthStatus{}, err
	}
	finished := false
	release := func() {
		if !finished {
			finished = true
			finish()
		}
	}
	defer release()

	var unlockAccount func()
	if tc.IsAdmin() {
		var lockErr error
		unlockAccount, lockErr = account.Lock(ctx, "codex", ag.Env)
		if lockErr != nil {
			return AuthStatus{}, lockErr
		}
	}
	releaseAccount := func() {
		if unlockAccount != nil {
			u := unlockAccount
			unlockAccount = nil
			u()
		}
	}
	defer releaseAccount()

	providerID := "relay"
	if profileID != "" {
		providerID = sanitizeProviderID(profileID)
	}
	var afterWrite func() error
	if saveProfile {
		profile := &store.RelayProfile{
			ID:       profileID,
			Name:     name,
			BaseURL:  normURL,
			APIKey:   apiKey,
			Provider: "codex",
		}
		afterWrite = func() error {
			return s.control.UpsertRelayProfile(profile)
		}
	}

	writeErr := writeCodexRelayConfigTx(home, providerID, name, normURL, apiKey, writeFn, afterWrite)
	releaseAccount()
	release()
	if writeErr != nil {
		return AuthStatus{}, writeErr
	}
	if s.onChange != nil {
		s.onChange(ag.ID)
	}
	return s.Status(ctx, tc, ag), nil
}
