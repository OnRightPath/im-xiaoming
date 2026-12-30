package acp

import (
	"os"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	// AuthPolicyIsolated (default) gives non-admin tenants zero access to host
	// admin credentials. Personal Codex logins live outside RuntimeRoot,
	// which receives only the member's own access-only projection.
	AuthPolicyIsolated = "isolated"

	// AuthPolicySharedRO publishes access-only snapshots under a separate
	// tenant home. Only host CLIs may rotate the shared OAuth login.
	AuthPolicySharedRO = "shared-ro"
)

func normalizeAuthPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AuthPolicySharedRO:
		return AuthPolicySharedRO
	default:
		return AuthPolicyIsolated
	}
}

// nonAdminCodexHome returns the isolated per-tenant CODEX_HOME directory.
func nonAdminCodexHome(tc *tenant.Context) string {
	if tc == nil || tc.RuntimeRoot == "" {
		return ""
	}
	return filepath.Join(tc.RuntimeRoot, "home", ".codex")
}

func isManagedAccountPath(p string) bool {
	return strings.Contains(p, "agent-accounts") || strings.Contains(p, "agent-homes")
}

func codexACPRuntimeRoot(command string) string {
	command = strings.TrimSpace(command)
	if command == "" || !filepath.IsAbs(command) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(command); err == nil {
		command = resolved
	}
	launcherDir := filepath.Dir(command)
	if filepath.Base(launcherDir) != "codex-acp-bin" {
		return ""
	}
	root := filepath.Dir(launcherDir)
	home, err := os.UserHomeDir()
	if err != nil || filepath.Dir(root) != filepath.Join(home, ".local", "share") || isManagedAccountPath(root) {
		return ""
	}
	return root
}

// buildAgentSandboxMounts exposes toolchains only. Credentials are prepared
// separately so a failed publication cannot silently run with stale tokens.
func buildAgentSandboxMounts(tc *tenant.Context, ag *store.AgentRecord, authPolicy string) []sandbox.MountSpec {
	if tc == nil || tc.DirectAdmin() || ag == nil {
		return nil
	}
	hostHome, err := os.UserHomeDir()
	if err != nil || hostHome == "" {
		return nil
	}

	tenantHome := filepath.Join(tc.RuntimeRoot, "home")
	if d := sharedProvider(tc, ag, authPolicy); d != nil && !(d.ID == "codex" && personalCodex(tc, authPolicy)) {
		tenantHome = filepath.Join(tc.RuntimeRoot, chatAuthDir(tc, d, ag), "home")
	}

	var mounts []sandbox.MountSpec
	addRODir := func(p string) {
		if p != "" {
			mounts = append(mounts, sandbox.MountSpec{Src: p, Dst: p, ReadOnly: true})
		}
	}
	addROMapped := func(src, dst string) {
		if src == "" || dst == "" || isManagedAccountPath(src) {
			return
		}
		if tc.RuntimeRoot != "" {
			safeDst, err := tenant.ResolveInside(tc.RuntimeRoot, dst)
			if err != nil {
				return
			}
			dst = safeDst
			if _, statErr := os.Stat(src); statErr == nil {
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
			}
		}
		mounts = append(mounts, sandbox.MountSpec{
			Src:      src,
			Dst:      dst,
			ReadOnly: true,
			Override: true,
		})
	}
	// Read-only host CLI/npm toolchains under ~/.local (never exposes user projects or secrets).
	addRODir(filepath.Join(hostHome, ".local", "bin"))
	addRODir(filepath.Join(hostHome, ".local", "lib", "node_modules"))
	if root := codexACPRuntimeRoot(ag.Command); root != "" {
		addRODir(root)
	}

	desc := LookupProvider(ag)
	if desc == nil {
		return mounts
	}

	for _, rel := range desc.SandboxRODirs {
		addRODir(filepath.Join(hostHome, rel))
	}
	for _, rel := range desc.SandboxROMapped {
		addROMapped(filepath.Join(hostHome, rel), filepath.Join(tenantHome, rel))
	}

	return mounts
}
