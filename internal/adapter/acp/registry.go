package acp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"im-xiaoming/internal/store"
)

// SeedAgents discovers and registers ONLY verified real host ACP agents.
// Test/demo studio agent is registered exclusively when studioAgentBin is explicitly provided.
// Admin-only managed Codex team accounts are dynamically discovered when managedCodexAccountsDir is configured.
func SeedAgents(ctrl *store.ControlStore, studioAgentBin string, managedCodexAccountsDir ...string) {
	home, _ := os.UserHomeDir()
	localBin := filepath.Join(home, ".local", "bin")
	kimiBin := filepath.Join(home, ".kimi-code", "bin")
	codexNpx := filepath.Join(home, ".local", "share", "im-xiaoming", "codex-acp-bin", "npx")

	// 1. Antigravity (agy acp — verified 20 real models)
	if bin := findBin([]string{"agy"}, []string{localBin}); bin != "" {
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: "antigravity", Name: "Antigravity", Backend: "antigravity",
			Command: bin, Args: []string{"acp"},
			Icon: "sparkles", Specialty: "Google Antigravity 深度推理与全栈工程代理",
			DefaultEffort: "high", Enabled: true, Builtin: false,
		})
	}

	// 2. Codex (@agentclientprotocol/codex-acp — verified real GPT/Codex models)
	if st, err := os.Stat(codexNpx); err == nil && !st.IsDir() {
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: "codex", Name: "Codex", Backend: "codex",
			Command: codexNpx, Args: []string{"-y", "@agentclientprotocol/codex-acp@latest"},
			Env: map[string]string{"CODEX_HOME": filepath.Join(home, ".codex")},
			Icon: "terminal", Specialty: "OpenAI Codex 编码与自动测试修复",
			DefaultEffort: "medium", Enabled: true, Builtin: false,
		})

		// 2b. Optional admin-only managed Codex team accounts discovered from configured directory.
		managedAccountsRoot := ""
		if len(managedCodexAccountsDir) > 0 {
			managedAccountsRoot = strings.TrimSpace(managedCodexAccountsDir[0])
		}
		if managedAccountsRoot != "" {
			if entries, err := os.ReadDir(managedAccountsRoot); err == nil {
				var dirs []string
				for _, e := range entries {
					if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
						dirs = append(dirs, e.Name())
					}
				}
				sort.Strings(dirs)
				for idx, id := range dirs {
					acctDir := filepath.Join(managedAccountsRoot, id)
					upsertIfMissing(ctrl, &store.AgentRecord{
						ID: id, Name: fmt.Sprintf("Codex team %d", idx+1), Backend: "codex",
						Command: codexNpx, Args: []string{"-y", "@agentclientprotocol/codex-acp@latest"},
						Env: map[string]string{"CODEX_HOME": acctDir},
						Icon: "terminal", Specialty: "管理员专属 OpenAI Codex Team 账号",
						DefaultEffort: "high",
						Enabled: true, Builtin: false, AdminOnly: true,
					})
				}
			}
		}
	}

	// 3. Kimi Code (kimi acp — verified K2.8 / K3 models)
	if bin := findBin([]string{"kimi"}, []string{kimiBin, localBin}); bin != "" {
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: "kimi", Name: "Kimi Code", Backend: "kimi",
			Command: bin, Args: []string{"acp"},
			Icon: "moon", Specialty: "Kimi 长上下文分析与中文工程代理",
			DefaultEffort: "on", Enabled: true, Builtin: false,
		})
	}

	// 4. Pi Agent (npx -y pi-acp@latest — verified 18 real models)
	if _, err := exec.LookPath("pi"); err == nil {
		if npxBin, err := exec.LookPath("npx"); err == nil {
			upsertIfMissing(ctrl, &store.AgentRecord{
				ID: "pi", Name: "Pi Agent", Backend: "pi",
				Command: npxBin, Args: []string{"-y", "pi-acp@latest"},
				Icon: "compass", Specialty: "轻量极速多模型编码代理",
				DefaultEffort: "medium", Enabled: true, Builtin: false,
			})
		}
	}

	// 5. Claude Code / OpenCode / Copilot if installed on host
	if bin := findBin([]string{"claude-code-acp", "claude"}, []string{localBin}); bin != "" {
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: "claude", Name: "Claude Code", Backend: "claude",
			Command: bin, Args: []string{"--acp"},
			Icon: "cpu", Specialty: "架构重构与深度代码审阅",
			DefaultEffort: "high", Enabled: true, Builtin: false,
		})
	}
	if bin := findBin([]string{"opencode"}, []string{localBin}); bin != "" {
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: "opencode", Name: "OpenCode", Backend: "opencode",
			Command: bin, Args: []string{"acp"},
			Icon: "code", Specialty: "开源多模型编码代理",
			Enabled: true, Builtin: false,
		})
	}

	// Optional explicit test mock agent (ONLY used in integration tests, never in production service!)
	if studioAgentBin != "" {
		if _, err := os.Stat(studioAgentBin); err == nil {
			_ = ctrl.UpsertAgent(&store.AgentRecord{
				ID: "studio-pilot", Name: "Studio Pilot (Test)", Backend: "acp-studio",
				Command: studioAgentBin, Args: []string{"--persona=pilot"},
				Icon: "sparkles", Specialty: "集成测试代理",
				DefaultModel: "studio-pro", DefaultEffort: "high", Models: []string{"studio-pro"},
				Enabled: true, Builtin: true,
			})
		}
	}
}

func upsertIfMissing(ctrl *store.ControlStore, a *store.AgentRecord) {
	if _, err := ctrl.GetAgent(a.ID); err == nil {
		return
	}
	_ = ctrl.UpsertAgent(a)
}

func findBin(names, dirs []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
		for _, dir := range dirs {
			c := filepath.Join(dir, n)
			if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return c
			}
		}
	}
	return ""
}
