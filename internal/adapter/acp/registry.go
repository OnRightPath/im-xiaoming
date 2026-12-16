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
	codexNpx := filepath.Join(home, ".local", "share", "im-xiaoming", "codex-acp-bin", "npx")

	for i := range providerDescriptors {
		d := &providerDescriptors[i]
		if !d.SeedOnBoot || d.ResolveLaunch == nil {
			continue
		}
		cmd, args, env, ok := d.ResolveLaunch(home, true)
		if !ok || strings.TrimSpace(cmd) == "" {
			continue
		}
		upsertIfMissing(ctrl, &store.AgentRecord{
			ID: d.ID, Name: d.Name, Backend: d.ID,
			Command: cmd, Args: args, Env: env,
			Icon: d.Icon, Specialty: d.Specialty,
			DefaultEffort: d.DefaultEffort, Enabled: true, Builtin: false,
		})

		// Optional admin-only managed Codex team accounts discovered from configured directory.
		if d.ID == "codex" && len(managedCodexAccountsDir) > 0 {
			managedAccountsRoot := strings.TrimSpace(managedCodexAccountsDir[0])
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
							Icon: "codex", Specialty: "管理员专属 OpenAI Codex Team 账号",
							DefaultEffort: "high",
							Enabled: true, Builtin: false, AdminOnly: true,
						})
					}
				}
			}
		}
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

// SeedDefaultMCPServers performs a one-time migration of host-installed default MCP plugins
// (such as self-evolve) into the managed mcp_servers table so admins can toggle or edit them.
func SeedDefaultMCPServers(ctrl *store.ControlStore) {
	if ctrl == nil {
		return
	}
	if seeded, ok, err := ctrl.GetSystemSetting(store.SettingMCPSeeded); err == nil && ok && seeded == "1" {
		return
	}
	if existing, err := ctrl.ListMCPServers(); err == nil && len(existing) > 0 {
		_ = ctrl.SetSystemSetting(store.SettingMCPSeeded, "1")
		return
	}
	home, _ := os.UserHomeDir()
	sePath := filepath.Join(home, ".dsh", "plugins", "self-evolve", "dist", "adapters", "mcp-server.js")
	if st, err := os.Stat(sePath); err == nil && !st.IsDir() {
		_ = ctrl.UpsertMCPServer(&store.MCPServerRecord{
			ID:         "self-evolve",
			Name:       "Self-Evolve",
			Transport:  "stdio",
			Command:    "node",
			Args:       []string{sePath},
			Env:        map[string]string{"SELF_EVOLVE_HOME": filepath.Join(home, ".dsh", "self-evolve")},
			Enabled:    true,
			ApplyToAll: true,
		})
	}
	_ = ctrl.SetSystemSetting(store.SettingMCPSeeded, "1")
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
