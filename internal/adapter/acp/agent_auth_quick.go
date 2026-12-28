package acp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var minimaxSecretLineRe = regexp.MustCompile(`(?im)^\s*(?:api_?key|access_?token|auth_?token|token)\s*:\s*['"]?([^\s'"#]+)`)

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
		source, err := s.codexAccount(tc, ag, policy)
		if err != nil {
			return "signedOut", "", canManage
		}
		codexHome := source.home
		if relay := readCodexRelayConfig(codexHome); relay != nil {
			s.matchRelayProfile(tc, relay)
			return "configured", relay.Name, canManage
		}
		if st, _ := s.codexState(tc, ag, source); st != "" {
			return st, "", canManage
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

const codexDefaultHint = "请在小明内登录 Codex，默认账号与终端和 IDE 分开管理。"

func codexEnvKey(env map[string]string) string {
	if k := strings.TrimSpace(env["CODEX_API_KEY"]); k != "" {
		return k
	}
	return strings.TrimSpace(env["OPENAI_API_KEY"])
}

func parseCodexAuthKey(raw []byte) string {
	var auth struct {
		CodexAPIKey  string `json:"CODEX_API_KEY"`
		OpenAIAPIKey string `json:"OPENAI_API_KEY"`
	}
	if json.Unmarshal(raw, &auth) != nil {
		return ""
	}
	if k := strings.TrimSpace(auth.CodexAPIKey); k != "" {
		return k
	}
	return strings.TrimSpace(auth.OpenAIAPIKey)
}

func readCodexAuthKey(codexHome string, confined bool) string {
	if codexHome == "" {
		return ""
	}
	var (
		raw []byte
		err error
	)
	if confined {
		raw, _, err = tenant.ReadRegularFileInRoot(codexHome, "auth.json", 256<<10)
	} else {
		raw, err = os.ReadFile(filepath.Join(codexHome, "auth.json"))
	}
	if err != nil || len(raw) > 256<<10 {
		return ""
	}
	return parseCodexAuthKey(raw)
}

// codexState only reads local files. Don't start a second CLI merely to
// display status: even a status request may cause a CLI to renew a login.
func (s *AgentAuth) codexState(tc *tenant.Context, ag *store.AgentRecord, c codexAccount) (string, string) {
	if !c.personal && codexEnvKey(ag.Env) != "" {
		return "configured", ""
	}
	rawCfg, _, _ := tenant.ReadRegularFileInRoot(c.home, "config.toml", 256<<10)
	if codexConfigSkipsOpenAIAuth(rawCfg) {
		return "noAuthRequired", ""
	}
	raw, _, err := tenant.ReadRegularFileInRoot(c.home, "auth.json", 4<<20)
	if errors.Is(err, os.ErrNotExist) && c.home != c.state {
		if _, markerErr := os.Lstat(filepath.Join(c.home, codexInitialized)); errors.Is(markerErr, os.ErrNotExist) {
			if c.personal {
				raw, _, err = tenant.ReadRegularFileInRoot(tc.RuntimeRoot, "home/.codex/auth.json", 4<<20)
			} else if readCodexAuthKey(c.state, true) != "" {
				return "configured", ""
			}
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		if f := s.adapter.renewalFailure(c.binding()); f.cause != nil && f.version == [sha256.Size]byte{} {
			return "signedOut", f.cause.Error()
		}
		if tc.IsAdmin() && c.state != c.home {
			return "signedOut", codexDefaultHint
		}
		return "signedOut", ""
	}
	if parseCodexAuthKey(raw) != "" {
		return "configured", ""
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if !json.Valid(raw) || decoder.Decode(&doc) != nil {
		return "", ""
	}
	deadline := codexTokenDeadline(doc)
	expired := !deadline.IsZero() && !deadline.After(time.Now())
	if f := s.adapter.renewalFailure(c.binding()); f.cause != nil && f.version == sha256.Sum256(raw) {
		if errors.Is(f.cause, errRenewRejected) {
			return "signedOut", f.cause.Error()
		}
		if expired {
			return "unknown", f.cause.Error()
		}
		return "connected", f.cause.Error()
	}
	if expired {
		if !hasRefreshField(doc) {
			return "signedOut", errCodexLogin.Error()
		}
		return "unknown", "Codex 访问令牌已过期，下次请求时会尝试续期。"
	}
	tokens, _ := doc["tokens"].(map[string]any)
	access, _ := tokens["access_token"].(string)
	id, _ := tokens["id_token"].(string)
	if strings.TrimSpace(access) != "" || strings.TrimSpace(id) != "" {
		return "connected", ""
	}
	return "signedOut", ""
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
