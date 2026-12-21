package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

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
				AuthMode string `json:"auth_mode"`
				Tokens   *struct {
					AccessToken string `json:"access_token"`
					IDToken     string `json:"id_token"`
				} `json:"tokens"`
			}
			if json.Unmarshal(rawAuth, &auth) == nil {
				if auth.AuthMode == "chatgpt" && auth.Tokens != nil &&
					(strings.TrimSpace(auth.Tokens.AccessToken) != "" || strings.TrimSpace(auth.Tokens.IDToken) != "") {
					hasChatGPTTokens = true
				}
			}
			if parseCodexAuthKey(rawAuth) != "" {
				hasAPIKey = true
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
