package acp

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	// AuthPolicyIsolated (default) gives non-admin tenants zero access to host
	// agent credential/config files. Tenants authenticate solely inside their
	// own isolated RuntimeRoot/home directories.
	AuthPolicyIsolated = "isolated"

	// AuthPolicySharedRO explicitly opts into sharing minimal host auth/config
	// leaf files with non-admin tenants without EVER mounting host config dirs
	// read-write into the sandbox. Allowlisted minimal leaf files are staged
	// (copied with 0600 perms) into the tenant's private RuntimeRoot/home so
	// agents can freely lock or refresh OAuth tokens locally while host hooks,
	// MCP configs, skills, and chat histories remain completely unreachable and
	// host files remain strictly immutable from inside the sandbox.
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

// stageHostFileToTenant atomically copies a single regular host file into dst
// (strictly inside tc.RuntimeRoot) when dst does not exist or src has a newer
// modification time. Atomic temp+rename prevents following tenant-planted symlinks.
func stageHostFileToTenant(tc *tenant.Context, src, dst string) {
	if tc == nil || tc.RuntimeRoot == "" || src == "" || dst == "" {
		return
	}
	if isManagedAccountPath(src) {
		return
	}
	srcInfo, err := os.Stat(src)
	if err != nil || !srcInfo.Mode().IsRegular() {
		return
	}
	safeDst, err := tenant.ResolveInside(tc.RuntimeRoot, dst)
	if err != nil {
		return
	}
	if dstInfo, err := os.Lstat(safeDst); err == nil && dstInfo.Mode().IsRegular() {
		if !srcInfo.ModTime().After(dstInfo.ModTime()) && dstInfo.Size() > 0 {
			return
		}
	}
	parent := filepath.Dir(safeDst)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return
	}
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()

	tmp, err := os.CreateTemp(parent, ".stage-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return
	}
	if _, err := io.Copy(tmp, io.LimitReader(in, 4<<20)); err != nil {
		cleanup()
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Chtimes(tmpPath, srcInfo.ModTime(), srcInfo.ModTime())
	if err := os.Rename(tmpPath, safeDst); err != nil {
		_ = os.Remove(tmpPath)
	}
}

// stageHostDirLeafFiles stages regular files inside a dedicated credentials-only
// directory (non-recursive) into the tenant's private runtime directory.
func stageHostDirLeafFiles(tc *tenant.Context, srcDir, dstDir string) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		stageHostFileToTenant(tc, filepath.Join(srcDir, e.Name()), filepath.Join(dstDir, e.Name()))
	}
}

// buildAgentSandboxMounts computes strictly READ-ONLY host runtime/toolchain mounts
// (and, in explicit "shared-ro" mode, stages allowlisted minimal auth leaf files
// into the tenant's isolated RuntimeRoot) for a managed ACP agent running inside
// bubblewrap for a non-admin tenant.
//
// Security invariants:
//   - NEVER returns a ReadOnly==false mount for any host path (prevents hook/MCP
//     config tampering and host admin privilege escalation).
//   - NEVER exposes host hooks, MCP configs, skills, admin histories, or agent-accounts.
//   - In default "isolated" mode, ZERO host credential/config files are mounted or staged.
func buildAgentSandboxMounts(tc *tenant.Context, ag *store.AgentRecord, extraEnv map[string]string, authPolicy string) []sandbox.MountSpec {
	if tc == nil || tc.IsAdmin() || ag == nil {
		return nil
	}
	hostHome, err := os.UserHomeDir()
	if err != nil || hostHome == "" {
		return nil
	}
	policy := normalizeAuthPolicy(authPolicy)
	tenantHome := filepath.Join(tc.RuntimeRoot, "home")
	tenantXDGConfig := filepath.Join(tc.RuntimeRoot, "xdg-config")
	tenantXDGData := filepath.Join(tc.RuntimeRoot, "xdg-data")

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
	stageAuth := func(src, dst string) {
		if policy != AuthPolicySharedRO {
			return
		}
		stageHostFileToTenant(tc, src, dst)
	}
	stageAuthDir := func(srcDir, dstDir string) {
		if policy != AuthPolicySharedRO {
			return
		}
		stageHostDirLeafFiles(tc, srcDir, dstDir)
	}

	// Read-only host CLI/npm toolchains under ~/.local (never exposes user projects or secrets).
	addRODir(filepath.Join(hostHome, ".local", "bin"))
	addRODir(filepath.Join(hostHome, ".local", "lib", "node_modules"))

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

	if desc.ID == "codex" {
		tenantCodex := nonAdminCodexHome(tc)
		safeTenantCodex := ""
		if tenantCodex != "" && tc.RuntimeRoot != "" {
			if resolved, err := tenant.ResolveInside(tc.RuntimeRoot, tenantCodex); err == nil {
				safeTenantCodex = resolved
				_ = os.MkdirAll(safeTenantCodex, 0o700)
			}
		}
		if policy == AuthPolicySharedRO && safeTenantCodex != "" {
			hostCodex := strings.TrimSpace(extraEnv["IM_XIAOMING_HOST_CODEX_HOME"])
			if hostCodex == "" {
				hostCodex = filepath.Join(hostHome, ".codex")
			}
			if !isManagedAccountPath(hostCodex) {
				for _, f := range []string{"auth.json", "config.toml"} {
					stageAuth(filepath.Join(hostCodex, f), filepath.Join(safeTenantCodex, f))
				}
			}
		}
		return mounts
	}

	if policy == AuthPolicySharedRO {
		for _, rel := range desc.SharedHomeFiles {
			stageAuth(filepath.Join(hostHome, rel), filepath.Join(tenantHome, rel))
		}
		for _, rel := range desc.SharedHomeDirs {
			stageAuthDir(filepath.Join(hostHome, rel), filepath.Join(tenantHome, rel))
		}
		for _, rel := range desc.SharedXDGConfigFiles {
			stageAuth(filepath.Join(hostHome, ".config", rel), filepath.Join(tenantXDGConfig, rel))
		}
		for _, rel := range desc.SharedXDGConfigBoth {
			src := filepath.Join(hostHome, ".config", rel)
			stageAuth(src, filepath.Join(tenantXDGConfig, rel))
			stageAuth(src, filepath.Join(tenantHome, ".config", rel))
		}
		for _, rel := range desc.SharedXDGDataFiles {
			stageAuth(filepath.Join(hostHome, ".local", "share", rel), filepath.Join(tenantXDGData, rel))
		}
	}

	return mounts
}
