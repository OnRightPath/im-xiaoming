package sandbox

import (
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/tenant"
)

// Approval profiles only decide individual ACP requests. They cannot change
// OS isolation, grant a directory or override the agent's own sandbox.
const (
	Automatic = "auto"
	Strict    = "strict"
	Daily     = "daily"
	Trusted   = "trusted"
)

func ValidProfile(p string) bool { return p == Automatic || p == Strict || p == Daily || p == Trusted }

func Profile(p string, legacyAuto bool) string {
	if ValidProfile(p) {
		return p
	}
	if p == "" && legacyAuto {
		return Automatic
	}
	return Strict
}

// Daily and Trusted only recognize file requests scoped to the workspace.
func AllowOnce(profile, kind, cwd string, paths []string) bool {
	if profile == Automatic {
		return true
	}
	if !ValidProfile(profile) || profile == Strict || !filepath.IsAbs(cwd) || filepath.Clean(cwd) == "/" || len(paths) == 0 {
		return false
	}
	switch kind {
	case "read", "search":
	case "edit":
		if profile != Trusted {
			return false
		}
	default:
		return false
	}
	root, err := tenant.ResolveInside(cwd, ".")
	if err != nil {
		return false
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return false
		}
		target, err := tenant.ResolveInside(root, path)
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == "." {
			return false
		}
		for _, part := range strings.Split(strings.ToLower(rel), string(filepath.Separator)) {
			if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || part == "credentials" || part == "id_rsa" || part == "id_ed25519" {
				return false
			}
		}
	}
	return true
}
