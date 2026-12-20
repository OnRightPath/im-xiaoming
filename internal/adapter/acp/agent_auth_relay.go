package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var (
	ErrRelayInvalid = errors.New("中转站配置无效，请检查地址和 API 密钥")

	tomlSectionRe = regexp.MustCompile(`^\s*\[([^\[\]]+)\]\s*$`)
	tomlKVRe      = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*=\s*(.+?)\s*$`)
	providerIDRe  = regexp.MustCompile(`[^a-z0-9_-]+`)
)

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

func sanitizeProviderID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = providerIDRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_-")
	if s == "" || s == "openai" || len(s) > 32 {
		return "relay"
	}
	return s
}

func unquoteTOMLValue(raw string) string {
	v := strings.TrimSpace(raw)
	if idx := strings.Index(v, " #"); idx >= 0 {
		v = strings.TrimSpace(v[:idx])
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if unq, err := strconv.Unquote(v); err == nil {
			return unq
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return v[1 : len(v)-1]
	}
	return v
}

type tomlSection struct {
	header string
	lines  []string
}

func splitTOMLSections(content string) (top []string, sections []tomlSection) {
	rawLines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var current *tomlSection
	for _, line := range rawLines {
		if m := tomlSectionRe.FindStringSubmatch(line); len(m) == 2 {
			sections = append(sections, tomlSection{header: strings.TrimSpace(m[1]), lines: []string{line}})
			current = &sections[len(sections)-1]
			continue
		}
		if current == nil {
			top = append(top, line)
		} else {
			current.lines = append(current.lines, line)
		}
	}
	return top, sections
}

func isProviderSection(header, provider string) bool {
	h := strings.TrimSpace(header)
	return h == "model_providers."+provider ||
		h == fmt.Sprintf("model_providers.%q", provider) ||
		h == fmt.Sprintf("model_providers.'%s'", provider)
}

func readCodexRelayConfig(codexHome string) *RelayActiveInfo {
	if codexHome == "" {
		return nil
	}
	rawCfg, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil || len(rawCfg) == 0 || len(rawCfg) > 256<<10 {
		return nil
	}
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
		return nil
	}

	var name, baseURL string
	requiresOpenAI := false
	for _, sec := range sections {
		if !isProviderSection(sec.header, provider) {
			continue
		}
		for _, line := range sec.lines[1:] {
			m := tomlKVRe.FindStringSubmatch(line)
			if len(m) != 3 {
				continue
			}
			switch m[1] {
			case "name":
				name = strings.TrimSpace(unquoteTOMLValue(m[2]))
			case "base_url":
				baseURL = strings.TrimSpace(unquoteTOMLValue(m[2]))
			case "requires_openai_auth":
				requiresOpenAI = strings.EqualFold(strings.TrimSpace(m[2]), "true")
			}
		}
		break
	}
	if requiresOpenAI || baseURL == "" {
		return nil
	}
	if norm, err := NormalizeRelayBaseURL(baseURL); err == nil {
		baseURL = norm
	}

	hasKey := false
	if rawAuth, err := os.ReadFile(filepath.Join(codexHome, "auth.json")); err == nil && len(rawAuth) <= 256<<10 {
		var m map[string]any
		if json.Unmarshal(rawAuth, &m) == nil {
			if k, ok := m["CODEX_API_KEY"].(string); ok && strings.TrimSpace(k) != "" {
				hasKey = true
			} else if k, ok := m["OPENAI_API_KEY"].(string); ok && strings.TrimSpace(k) != "" {
				hasKey = true
			}
		}
	}
	if name == "" || strings.EqualFold(name, "relay") {
		name = relayHostLabel(baseURL)
	}
	return &RelayActiveInfo{
		Provider: provider,
		Name:     name,
		BaseURL:  baseURL,
		HasKey:   hasKey,
	}
}

func writeFileAtomic0600(path string, data []byte) error {
	return writeFileAtomicMode(path, data, 0o600)
}

func writeFileAtomicMode(path string, data []byte, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o600
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cb-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

type fileSnapshot struct {
	exists bool
	data   []byte
	mode   os.FileMode
}

func snapshotFile(path string) (fileSnapshot, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fileSnapshot{exists: false}, nil
		}
		return fileSnapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return fileSnapshot{}, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fileSnapshot{}, err
	}
	return fileSnapshot{
		exists: true,
		data:   data,
		mode:   info.Mode().Perm(),
	}, nil
}

func restoreFileSnapshot(path string, snap fileSnapshot) error {
	if !snap.exists {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	mode := snap.mode
	if mode == 0 {
		mode = 0o600
	}
	return writeFileAtomicMode(path, snap.data, mode)
}

func clearCodexModelsCache(codexHome string) {
	if codexHome == "" {
		return
	}
	_ = os.Remove(filepath.Join(codexHome, "models_cache.json"))
	_ = os.Remove(filepath.Join(codexHome, ".im-xiaoming_models_cache_origin.json"))
}

func writeCodexRelayConfig(codexHome, providerID, displayName, baseURL, apiKey string) error {
	return writeCodexRelayConfigTx(codexHome, providerID, displayName, baseURL, apiKey, writeFileAtomicMode, nil)
}

func writeCodexRelayConfigTx(
	codexHome, providerID, displayName, baseURL, apiKey string,
	writeFn func(path string, data []byte, mode os.FileMode) error,
	afterWrite func() error,
) error {
	if codexHome == "" {
		return ErrAuthUnsupported
	}
	if writeFn == nil {
		writeFn = writeFileAtomicMode
	}
	normURL, err := NormalizeRelayBaseURL(baseURL)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(apiKey)
	if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\x00\r\n") {
		return ErrRelayInvalid
	}
	pid := sanitizeProviderID(providerID)
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = relayHostLabel(normURL)
	}

	cfgPath := filepath.Join(codexHome, "config.toml")
	authPath := filepath.Join(codexHome, "auth.json")

	cfgSnap, err := snapshotFile(cfgPath)
	if err != nil {
		return fmt.Errorf("read config.toml: %w", err)
	}
	authSnap, err := snapshotFile(authPath)
	if err != nil {
		return fmt.Errorf("read auth.json: %w", err)
	}

	top, sections := splitTOMLSections(string(cfgSnap.data))

	oldProvider := ""
	nextTop := make([]string, 0, len(top)+2)
	for _, line := range top {
		if m := tomlKVRe.FindStringSubmatch(line); len(m) == 3 && m[1] == "model_provider" {
			oldProvider = strings.TrimSpace(unquoteTOMLValue(m[2]))
			continue
		}
		nextTop = append(nextTop, line)
	}
	for len(nextTop) > 0 && strings.TrimSpace(nextTop[len(nextTop)-1]) == "" {
		nextTop = nextTop[:len(nextTop)-1]
	}
	nextTop = append(nextTop, fmt.Sprintf("model_provider = %s", strconv.Quote(pid)))

	keptSections := make([]tomlSection, 0, len(sections)+1)
	for _, sec := range sections {
		if isProviderSection(sec.header, pid) || (oldProvider != "" && isProviderSection(sec.header, oldProvider)) {
			continue
		}
		keptSections = append(keptSections, sec)
	}
	keptSections = append(keptSections, tomlSection{
		header: "model_providers." + pid,
		lines: []string{
			fmt.Sprintf("[model_providers.%s]", pid),
			fmt.Sprintf("name = %s", strconv.Quote(name)),
			fmt.Sprintf("base_url = %s", strconv.Quote(normURL)),
			`env_key = "CODEX_API_KEY"`,
			`wire_api = "responses"`,
		},
	})

	var b strings.Builder
	b.WriteString(strings.Join(nextTop, "\n"))
	b.WriteString("\n")
	for _, sec := range keptSections {
		lines := sec.lines
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) == 0 {
			continue
		}
		b.WriteString("\n")
		b.WriteString(strings.Join(lines, "\n"))
		b.WriteString("\n")
	}

	authBytes, err := json.MarshalIndent(map[string]string{"CODEX_API_KEY": key}, "", "  ")
	if err != nil {
		return err
	}
	authBytes = append(authBytes, '\n')

	if err := writeFn(cfgPath, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if err := writeFn(authPath, authBytes, 0o600); err != nil {
		if rbErr := restoreFileSnapshot(cfgPath, cfgSnap); rbErr != nil {
			return fmt.Errorf("write auth.json: %w (rollback config.toml failed: %v)", err, rbErr)
		}
		return err
	}
	if afterWrite != nil {
		if err := afterWrite(); err != nil {
			var rbErrs []error
			if rbErr := restoreFileSnapshot(authPath, authSnap); rbErr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("restore auth.json: %w", rbErr))
			}
			if rbErr := restoreFileSnapshot(cfgPath, cfgSnap); rbErr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("restore config.toml: %w", rbErr))
			}
			if len(rbErrs) > 0 {
				return fmt.Errorf("%w (rollback failed: %v)", err, errors.Join(rbErrs...))
			}
			return err
		}
	}
	clearCodexModelsCache(codexHome)
	return nil
}

func clearCodexRelayConfig(codexHome string) error {
	if codexHome == "" {
		return nil
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	existingRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			clearCodexModelsCache(codexHome)
			return nil
		}
		return err
	}
	top, sections := splitTOMLSections(string(existingRaw))
	oldProvider := ""
	nextTop := make([]string, 0, len(top))
	for _, line := range top {
		if m := tomlKVRe.FindStringSubmatch(line); len(m) == 3 && m[1] == "model_provider" {
			oldProvider = strings.TrimSpace(unquoteTOMLValue(m[2]))
			continue
		}
		nextTop = append(nextTop, line)
	}
	if oldProvider == "" {
		return nil
	}
	for len(nextTop) > 0 && strings.TrimSpace(nextTop[len(nextTop)-1]) == "" {
		nextTop = nextTop[:len(nextTop)-1]
	}

	var b strings.Builder
	if len(nextTop) > 0 {
		b.WriteString(strings.Join(nextTop, "\n"))
		b.WriteString("\n")
	}
	for _, sec := range sections {
		if isProviderSection(sec.header, oldProvider) {
			continue
		}
		lines := sec.lines
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strings.Join(lines, "\n"))
		b.WriteString("\n")
	}
	if err := writeFileAtomic0600(cfgPath, []byte(b.String())); err != nil {
		return err
	}
	clearCodexModelsCache(codexHome)
	return nil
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
		rawAuth, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
		if err != nil {
			continue
		}
		var auth map[string]any
		if json.Unmarshal(rawAuth, &auth) != nil {
			continue
		}
		key, _ := auth["CODEX_API_KEY"].(string)
		if strings.TrimSpace(key) == "" {
			key, _ = auth["OPENAI_API_KEY"].(string)
		}
		key = strings.TrimSpace(key)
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
	release()
	if writeErr != nil {
		return AuthStatus{}, writeErr
	}
	if s.onChange != nil {
		s.onChange(ag.ID)
	}
	return s.Status(ctx, tc, ag), nil
}
