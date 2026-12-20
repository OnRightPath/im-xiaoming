package acp

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/store"
)

// ProviderTemplate is the public/admin-facing template metadata for a supported ACP backend.
type ProviderTemplate struct {
	SandboxIDs           []string `json:"sandboxIds,omitempty"`
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Icon                 string   `json:"icon"`
	Specialty            string   `json:"specialty"`
	DefaultCommand       string   `json:"defaultCommand"`
	DefaultArgs          []string `json:"defaultArgs"`
	DefaultEffort        string   `json:"defaultEffort"`
	SupportsRelay        bool     `json:"supportsRelay,omitempty"`
	SupportsQuota        bool     `json:"supportsQuota,omitempty"`
	SupportsIsolatedHome bool     `json:"supportsIsolatedHome,omitempty"`
	Hint                 string   `json:"hint,omitempty"`
}

// DiscoveredAgent represents a host CLI detected during live discovery scan.
type DiscoveredAgent struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Backend           string            `json:"backend"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env,omitempty"`
	Icon              string            `json:"icon"`
	Specialty         string            `json:"specialty"`
	DefaultEffort     string            `json:"defaultEffort"`
	AlreadyRegistered bool              `json:"alreadyRegistered"`
	ExistingAgentID   string            `json:"existingAgentId,omitempty"`
}

// ProviderDescriptor consolidates CLI detection, sandbox read-only mounts,
// shared-ro auth leaf staging, local quick auth checks, and CLI login hooks
// into a single source of truth for each ACP provider.
type ProviderDescriptor struct {
	ID                   string
	Name                 string
	Icon                 string
	Specialty            string
	DefaultCommand       string
	DefaultArgs          []string
	DefaultEffort        string
	Hint                 string
	SeedOnBoot           bool
	SupportsRelay        bool
	SupportsQuota        bool
	SupportsIsolatedHome bool

	Match func(backend, cmdBase, nameLow string, args []string) bool

	// ResolveLaunch probes the host filesystem to find an executable command/args/env pair.
	// forBootSeed is true during initial SeedAgents, false during interactive ScanHostAgents.
	ResolveLaunch func(home string, forBootSeed bool) (cmd string, args []string, env map[string]string, ok bool)

	// Sandbox RO mounts relative to hostHome.
	SandboxRODirs   []string // mounted 1:1 src->src RO
	SandboxROMapped []string // mounted hostHome/<rel> -> tenantHome/<rel> RO

	// Shared-ro leaf files. OAuth refresh tokens stay on the host.
	SharedHomeFiles      []string // hostHome/<rel> -> tenantHome/<rel>
	SharedXDGConfigFiles []string // hostHome/.config/<rel> -> tenantXDGConfig/<rel>
	SharedXDGConfigBoth  []string // staged into BOTH tenantXDGConfig/<rel> and tenantHome/.config/<rel>
	SharedXDGDataFiles   []string // hostHome/.local/share/<rel> -> tenantXDGData/<rel>

	// Fast non-spawning local auth state inspection.
	QuickAuthState      string // "connected" (default) or "configured"
	QuickAuthHomeFiles  []string
	QuickAuthXDGConfig  []string
	QuickAuthXDGData    []string
	QuickAuthSecretYAML []string

	// Optional CLI fallback login methods and allowed OAuth link domains.
	CLILoginMethods     func(ag *store.AgentRecord) []acpLoginMethod
	AllowedLoginDomains []string
}

var providerDescriptors = []ProviderDescriptor{
	{
		ID:             "antigravity",
		Name:           "Antigravity",
		Icon:           "antigravity",
		Specialty:      "Google Antigravity 深度推理与全栈工程代理",
		DefaultCommand: "agy",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "high",
		Hint:           "支持 Google OAuth 个人授权与多模型切换",
		SeedOnBoot:     true,
		SupportsQuota:  true,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "antigravity" || cmdBase == "agy"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"agy"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"acp"}, nil, true
		},
		SandboxROMapped: []string{
			filepath.Join(".gemini", "antigravity", "bin"),
			filepath.Join(".gemini", "antigravity-cli", "bin"),
			filepath.Join(".gemini", "antigravity-cli", "builtin"),
		},
		SharedHomeFiles: []string{
			filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
			filepath.Join(".gemini", "antigravity-cli", "installation_id"),
			filepath.Join(".gemini", "antigravity-acp", "acp_token.json"),
			filepath.Join(".gemini", "oauth_creds.json"),
			filepath.Join(".gemini", "google_accounts.json"),
		},
		SharedXDGConfigBoth: []string{
			filepath.Join("antigravity", "context.env"),
			filepath.Join("antigravity", "credential-user-scope"),
			filepath.Join("antigravity", "auth.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
			filepath.Join(".gemini", "antigravity-acp", "acp_token.json"),
			filepath.Join(".gemini", "oauth_creds.json"),
			filepath.Join(".config", "antigravity", "auth.json"),
		},
		QuickAuthXDGConfig: []string{
			filepath.Join("antigravity", "auth.json"),
		},
	},
	{
		ID:                   "codex",
		Name:                 "Codex",
		Icon:                 "codex",
		Specialty:            "OpenAI Codex 编码与自动测试修复",
		DefaultCommand:       "npx",
		DefaultArgs:          []string{"-y", "@agentclientprotocol/codex-acp@latest"},
		DefaultEffort:        "medium",
		Hint:                 "支持 ChatGPT 设备码登录、API 密钥、多账号隔离及中转站一键切换",
		SeedOnBoot:           true,
		SupportsRelay:        true,
		SupportsQuota:        true,
		SupportsIsolatedHome: true,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "codex" || strings.Contains(cmdBase, "codex")
		},
		ResolveLaunch: func(home string, forBootSeed bool) (string, []string, map[string]string, bool) {
			launchers, _ := filepath.Glob(filepath.Join(home, ".local", "share", "*", "codex-acp-bin", "npx"))
			sort.Strings(launchers)
			for _, launcher := range launchers {
				if st, err := os.Stat(launcher); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return launcher, []string{"-y", "@agentclientprotocol/codex-acp@latest"},
						map[string]string{"CODEX_HOME": filepath.Join(home, ".codex")}, true
				}
			}
			if forBootSeed {
				return "", nil, nil, false
			}
			localBin := filepath.Join(home, ".local", "bin")
			if bin := findBin([]string{"codex-acp"}, []string{localBin}); bin != "" {
				return bin, []string{}, map[string]string{"CODEX_HOME": filepath.Join(home, ".codex")}, true
			}
			if findBin([]string{"codex"}, []string{localBin}) != "" {
				if npxBin, err := exec.LookPath("npx"); err == nil {
					return npxBin, []string{"-y", "@agentclientprotocol/codex-acp@latest"},
						map[string]string{"CODEX_HOME": filepath.Join(home, ".codex")}, true
				}
			}
			return "", nil, nil, false
		},
	},
	{
		ID:             "kimi",
		Name:           "Kimi Code",
		Icon:           "kimi",
		Specialty:      "Kimi 长上下文分析与中文工程代理",
		DefaultCommand: "kimi",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "on",
		Hint:           "支持 Kimi Code 应用内终端登录与配额查询",
		SeedOnBoot:     true,
		SupportsQuota:  true,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "kimi" || cmdBase == "kimi"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"kimi"}, []string{filepath.Join(home, ".kimi-code", "bin"), filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"acp"}, nil, true
		},
		SandboxRODirs: []string{
			filepath.Join(".kimi-code", "bin"),
		},
		SharedHomeFiles: []string{
			filepath.Join(".kimi-code", "config.toml"),
			filepath.Join(".kimi-code", "device_id"),
			filepath.Join(".kimi-code", "region"),
			filepath.Join(".kimi-code", "credentials.json"),
			filepath.Join(".kimi-code", "credentials", "kimi-code.json"),
			filepath.Join(".kimi-code", "auth.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".kimi-code", "credentials.json"),
			filepath.Join(".kimi-code", "credentials", "kimi-code.json"),
			filepath.Join(".kimi-code", "auth.json"),
		},
		CLILoginMethods: func(ag *store.AgentRecord) []acpLoginMethod {
			if filepath.Base(ag.Command) != "kimi" {
				return nil
			}
			return []acpLoginMethod{{
				AuthMethod: AuthMethod{ID: "cli:kimi", Name: "Kimi Code 登录"},
				kind:       "terminal",
				bin:        ag.Command,
				args:       []string{"login"},
			}}
		},
		AllowedLoginDomains: []string{"www.kimi.com", "www.kimi.ai", "kimi.com", "kimi.ai"},
	},
	{
		ID:             "pi",
		Name:           "Pi Agent",
		Icon:           "pi",
		Specialty:      "轻量极速多模型编码代理",
		DefaultCommand: "npx",
		DefaultArgs:    []string{"-y", "pi-acp@latest"},
		DefaultEffort:  "medium",
		Hint:           "通过 npx 运行 pi-acp，支持多供应商模型",
		SeedOnBoot:     true,
		Match: func(backend, cmdBase, _ string, args []string) bool {
			return backend == "pi" || cmdBase == "pi" || hasArgContaining(args, "pi-acp")
		},
		ResolveLaunch: func(_ string, _ bool) (string, []string, map[string]string, bool) {
			if _, err := exec.LookPath("pi"); err != nil {
				return "", nil, nil, false
			}
			npxBin, err := exec.LookPath("npx")
			if err != nil {
				return "", nil, nil, false
			}
			return npxBin, []string{"-y", "pi-acp@latest"}, nil, true
		},
		SandboxRODirs: []string{
			filepath.Join(".npm", "_npx"),
		},
		SandboxROMapped: []string{
			filepath.Join(".pi", "agent", "npm"),
		},
		SharedHomeFiles: []string{
			filepath.Join(".pi", "agent", "auth.json"),
			filepath.Join(".pi", "agent", "antigravity-accounts.json"),
			filepath.Join(".pi", "agent", "models.json"),
			filepath.Join(".pi", "agent", "settings.json"),
			filepath.Join(".pi", "agent", "trust.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".pi", "agent", "auth.json"),
			filepath.Join(".pi", "agent", "antigravity-accounts.json"),
		},
	},
	{
		ID:             "claude",
		Name:           "Claude Code",
		Icon:           "claude",
		Specialty:      "架构重构与深度代码审阅",
		DefaultCommand: "npx",
		DefaultArgs:    []string{"-y", "@agentclientprotocol/claude-agent-acp@0.118.1"},
		SupportsRelay:  true,
		DefaultEffort:  "high",
		Hint:           "支持 Claude 订阅与 Anthropic Console 终端授权",
		SeedOnBoot:     true,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "claude" || strings.Contains(cmdBase, "claude")
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"claude-agent-acp", "claude-code-acp"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{}, nil, true
		},
		SharedHomeFiles: []string{
			filepath.Join(".claude", ".credentials.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".claude", ".credentials.json"),
		},
		CLILoginMethods: func(ag *store.AgentRecord) []acpLoginMethod {
			bin := ag.Command
			if filepath.Base(bin) != "claude" {
				home, _ := os.UserHomeDir()
				bin = findBin([]string{"claude"}, []string{filepath.Join(home, ".local", "bin")})
			}
			if bin == "" {
				return nil
			}
			return []acpLoginMethod{
				{AuthMethod: AuthMethod{ID: "cli:claude", Name: "Claude 订阅"}, kind: "terminal", bin: bin, args: []string{"auth", "login", "--claudeai"}},
				{AuthMethod: AuthMethod{ID: "cli:console", Name: "Anthropic Console"}, kind: "terminal", bin: bin, args: []string{"auth", "login", "--console"}},
			}
		},
		AllowedLoginDomains: []string{"claude.ai", "console.anthropic.com", "platform.claude.com"},
	},
	{
		ID:             "opencode",
		Name:           "OpenCode",
		Icon:           "opencode",
		Specialty:      "开源多模型编码代理",
		DefaultCommand: "opencode",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "medium",
		Hint:           "支持 OpenCode 多供应商终端登录",
		SeedOnBoot:     true,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "opencode" || cmdBase == "opencode"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"opencode"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"acp"}, nil, true
		},
		SharedXDGConfigFiles: []string{
			filepath.Join("opencode", "opencode.json"),
		},
		SharedXDGDataFiles: []string{
			filepath.Join("opencode", "auth.json"),
		},
		QuickAuthState: "connected",
		QuickAuthXDGData: []string{
			filepath.Join("opencode", "auth.json"),
		},
		QuickAuthHomeFiles: []string{
			filepath.Join(".local", "share", "opencode", "auth.json"),
		},
		CLILoginMethods: func(ag *store.AgentRecord) []acpLoginMethod {
			if filepath.Base(ag.Command) != "opencode" {
				return nil
			}
			return []acpLoginMethod{{
				AuthMethod: AuthMethod{ID: "cli:opencode", Name: "OpenCode 供应商登录"},
				kind:       "terminal",
				bin:        ag.Command,
				args:       []string{"auth", "login"},
			}}
		},
	},
	{
		ID:             "minimax",
		Name:           "MiniMax Code",
		Icon:           "minimax",
		Specialty:      "MiniMax 高速中文编码与工程代理",
		DefaultCommand: "mcode",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "medium",
		Hint:           "支持 MiniMax 账号配额查询与重置卡核销",
		SeedOnBoot:     false,
		SupportsQuota:  true,
		Match: func(backend, cmdBase, nameLow string, _ []string) bool {
			return backend == "minimax" || cmdBase == "mcode" || strings.Contains(nameLow, "minimax")
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"mcode"}, []string{filepath.Join(home, ".minimax", "bin"), filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"acp"}, nil, true
		},
		SandboxROMapped: []string{
			filepath.Join(".minimax", "bin"),
			filepath.Join(".minimax", ".builtin-skills"),
			filepath.Join(".minimax", "agents", ".builtin"),
		},
		SharedHomeFiles: []string{
			filepath.Join(".minimax", "config.yaml"),
			filepath.Join(".minimax", ".config-state.json"),
			filepath.Join(".minimax", "preferences", "mcode-region.json"),
			filepath.Join(".minimax", "credentials.json"),
			filepath.Join(".minimax", "auth.json"),
			filepath.Join(".minimax", "config.json"),
		},
		QuickAuthState: "configured",
		CLILoginMethods: func(ag *store.AgentRecord) []acpLoginMethod {
			if filepath.Base(ag.Command) != "mcode" {
				return nil
			}
			return []acpLoginMethod{{
				AuthMethod: AuthMethod{ID: "cli:minimax", Name: "MiniMax Code 网页登录"},
				kind:       "terminal", bin: ag.Command, args: []string{"login", "--no-browser"},
			}}
		},
		QuickAuthHomeFiles: []string{
			filepath.Join(".minimax", "auth", "prod", "cn", "mcode-public", "auth.json"),
			filepath.Join(".minimax", "auth", "prod", "en", "mcode-public", "auth.json"),
			filepath.Join(".minimax", "auth", "prod", "io", "mcode-public", "auth.json"),
			filepath.Join(".minimax", "credentials.json"),
			filepath.Join(".minimax", "auth.json"),
			filepath.Join(".minimax", "config.json"),
		},
		QuickAuthSecretYAML: []string{
			filepath.Join(".minimax", "config.yaml"),
		},
	},
	{
		ID:             "gemini",
		Name:           "Gemini CLI",
		Icon:           "antigravity",
		Specialty:      "Google Gemini CLI 通用编程与多模态代理",
		DefaultCommand: "gemini",
		DefaultArgs:    []string{"--experimental-acp"},
		DefaultEffort:  "high",
		Hint:           "Google 官方 Gemini CLI（ACP 模式）",
		SeedOnBoot:     false,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "gemini" || cmdBase == "gemini"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"gemini"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"--experimental-acp"}, nil, true
		},
		SharedHomeFiles: []string{
			filepath.Join(".gemini", "oauth_creds.json"),
			filepath.Join(".gemini", "google_accounts.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".gemini", "oauth_creds.json"),
		},
	},
	{
		ID:             "copilot",
		Name:           "GitHub Copilot",
		Icon:           "copilot",
		Specialty:      "GitHub Copilot 编码与 PR 协作代理",
		DefaultCommand: "copilot",
		DefaultArgs:    []string{"--acp"},
		DefaultEffort:  "medium",
		Hint:           "GitHub Copilot CLI（ACP 模式）",
		SeedOnBoot:     false,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "copilot" || cmdBase == "copilot"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"copilot"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"--acp"}, nil, true
		},
		SharedHomeFiles: []string{
			filepath.Join(".copilot", "config.json"),
			filepath.Join(".config", "gh", "hosts.yml"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".copilot", "config.json"),
			filepath.Join(".config", "gh", "hosts.yml"),
		},
	},
	{
		ID:             "commandcode",
		Name:           "Command Code",
		Icon:           "acp",
		Specialty:      "Command Code 编码代理",
		DefaultCommand: "cmdc",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "medium",
		Hint:           "Command Code CLI（ACP 模式）",
		SeedOnBoot:     false,
		Match: func(backend, cmdBase, _ string, _ []string) bool {
			return backend == "commandcode" || cmdBase == "cmdc"
		},
		ResolveLaunch: func(home string, _ bool) (string, []string, map[string]string, bool) {
			bin := findBin([]string{"cmdc"}, []string{filepath.Join(home, ".local", "bin")})
			if bin == "" {
				return "", nil, nil, false
			}
			return bin, []string{"acp"}, nil, true
		},
		SharedHomeFiles: []string{
			filepath.Join(".commandcode", "auth.json"),
			filepath.Join(".commandcode", "credentials.json"),
		},
		QuickAuthState: "connected",
		QuickAuthHomeFiles: []string{
			filepath.Join(".commandcode", "auth.json"),
			filepath.Join(".commandcode", "credentials.json"),
		},
	},
	{
		ID:             "custom-acp",
		Name:           "自定义 ACP",
		Icon:           "acp",
		Specialty:      "任意兼容 ACP v1 协议的本地命令行代理",
		DefaultCommand: "",
		DefaultArgs:    []string{"acp"},
		DefaultEffort:  "medium",
		Hint:           "填写任意实现 ACP JSON-RPC stdio 协议的可执行程序与启动参数",
		SeedOnBoot:     false,
	},
}

// LookupProvider returns the matching ProviderDescriptor for an agent record, or nil.
func LookupProvider(ag *store.AgentRecord) *ProviderDescriptor {
	if ag == nil || ag.IsIsolated() {
		return nil
	}
	backend := strings.ToLower(strings.TrimSpace(ag.Backend))
	cmdBase := strings.ToLower(filepath.Base(strings.TrimSpace(ag.Command)))
	nameLow := strings.ToLower(strings.TrimSpace(ag.Name))
	for i := range providerDescriptors {
		d := &providerDescriptors[i]
		if d.Match != nil && d.Match(backend, cmdBase, nameLow, ag.Args) {
			return d
		}
	}
	return nil
}

// LookupProviderByID finds a ProviderDescriptor by its canonical backend ID.
func LookupProviderByID(id string) *ProviderDescriptor {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "acp" {
		key = "custom-acp"
	}
	for i := range providerDescriptors {
		if providerDescriptors[i].ID == key {
			return &providerDescriptors[i]
		}
	}
	return nil
}

func SandboxProvider(p isolated.Profile) string {
	if len(p.Command) > 0 {
		if d := LookupProvider(&store.AgentRecord{Command: p.Command[0], Args: p.Command[1:]}); d != nil {
			return d.ID
		}
	}
	return "custom-acp"
}

// ProviderCatalog returns all built-in ACP provider templates for UI dropdowns and quick-add.
func ProviderCatalog(profiles ...isolated.Profile) []ProviderTemplate {
	out := make([]ProviderTemplate, 0, len(providerDescriptors))
	for _, d := range providerDescriptors {
		args := append([]string(nil), d.DefaultArgs...)
		if args == nil {
			args = []string{}
		}
		command := d.DefaultCommand
		if d.SupportsRelay && d.ResolveLaunch != nil {
			home, _ := os.UserHomeDir()
			if cmd, params, _, ok := d.ResolveLaunch(home, false); ok {
				command, args = cmd, params
			} else if d.ID == "claude" {
				// PATH may point at a Codex-specific npx wrapper.
				if info, err := os.Stat("/usr/bin/npx"); err == nil && info.Mode()&0111 != 0 {
					command = "/usr/bin/npx"
				}
			}
		}
		var sandboxIDs []string
		for _, profile := range profiles {
			if SandboxProvider(profile) == d.ID {
				sandboxIDs = append(sandboxIDs, profile.ID)
			}
		}
		out = append(out, ProviderTemplate{
			SandboxIDs:           sandboxIDs,
			ID:                   d.ID,
			Name:                 d.Name,
			Icon:                 d.Icon,
			Specialty:            d.Specialty,
			DefaultCommand:       command,
			DefaultArgs:          args,
			DefaultEffort:        d.DefaultEffort,
			SupportsRelay:        d.SupportsRelay,
			SupportsQuota:        d.SupportsQuota,
			SupportsIsolatedHome: d.SupportsIsolatedHome,
			Hint:                 d.Hint,
		})
	}
	return out
}

// ScanHostAgents scans the host environment for installed ACP-compatible CLIs and cross-references
// them against already-registered agents in ctrl.
func ScanHostAgents(ctrl *store.ControlStore) []DiscoveredAgent {
	home, _ := os.UserHomeDir()
	var existing []*store.AgentRecord
	if ctrl != nil {
		existing, _ = ctrl.ListAgents()
	}

	matchExisting := func(d *ProviderDescriptor, cmd string) (bool, string) {
		cleanCmd := filepath.Clean(strings.TrimSpace(cmd))
		baseCmd := strings.ToLower(filepath.Base(cleanCmd))
		for _, ag := range existing {
			if ag == nil {
				continue
			}
			if strings.EqualFold(ag.ID, d.ID) || strings.EqualFold(ag.Backend, d.ID) {
				return true, ag.ID
			}
			if d.Match != nil && d.Match(
				strings.ToLower(strings.TrimSpace(ag.Backend)),
				strings.ToLower(filepath.Base(strings.TrimSpace(ag.Command))),
				strings.ToLower(strings.TrimSpace(ag.Name)),
				ag.Args,
			) {
				return true, ag.ID
			}
			if cleanCmd != "" && filepath.Clean(strings.TrimSpace(ag.Command)) == cleanCmd && baseCmd != "npx" {
				return true, ag.ID
			}
		}
		return false, ""
	}

	out := make([]DiscoveredAgent, 0, len(providerDescriptors))
	for i := range providerDescriptors {
		d := &providerDescriptors[i]
		if d.ResolveLaunch == nil {
			continue
		}
		cmd, args, env, ok := d.ResolveLaunch(home, false)
		if !ok || strings.TrimSpace(cmd) == "" {
			continue
		}
		if args == nil {
			args = []string{}
		}
		registered, existingID := matchExisting(d, cmd)
		out = append(out, DiscoveredAgent{
			ID:                d.ID,
			Name:              d.Name,
			Backend:           d.ID,
			Command:           cmd,
			Args:              args,
			Env:               env,
			Icon:              d.Icon,
			Specialty:         d.Specialty,
			DefaultEffort:     d.DefaultEffort,
			AlreadyRegistered: registered,
			ExistingAgentID:   existingID,
		})
	}
	return out
}

// ResolveExecutable checks whether an agent's command is executable on the host.
// Returns (resolvedPath, true) when found.
func ResolveExecutable(command string) (string, bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	if strings.ContainsRune(cmd, os.PathSeparator) {
		st, err := os.Stat(cmd)
		if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			return "", false
		}
		return cmd, true
	}
	resolved, err := exec.LookPath(cmd)
	if err != nil {
		return "", false
	}
	return resolved, true
}
