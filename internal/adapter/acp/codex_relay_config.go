package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	tomlSectionRe = regexp.MustCompile(`^\s*\[([^\[\]]+)\]\s*$`)
	tomlKVRe      = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*=\s*(.+?)\s*$`)
	providerIDRe  = regexp.MustCompile(`[^a-z0-9_-]+`)
)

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

	hasKey := readCodexAuthKey(codexHome, false) != ""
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
