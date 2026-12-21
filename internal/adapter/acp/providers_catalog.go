package acp

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"im-xiaoming/internal/store"
)

const (
	agyUnifiedToken   = "antigravity-oauth-token-unified"
	agyUnifiedSession = agyUnifiedToken + "-session"
)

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
			filepath.Join(".gemini", "antigravity-cli", agyUnifiedToken),
			filepath.Join(".gemini", "antigravity-cli", agyUnifiedSession),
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
			filepath.Join(".gemini", "antigravity-cli", agyUnifiedToken),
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
