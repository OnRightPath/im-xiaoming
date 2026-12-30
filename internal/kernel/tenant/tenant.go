package tenant

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrForbidden       = errors.New("forbidden")
	ErrPathEscape      = errors.New("path escapes tenant sandbox")
)

const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

type User struct {
	ID            int64     `json:"id"`
	Username      string    `json:"username"`
	DisplayName   string    `json:"displayName"`
	Role          string    `json:"role"`
	Disabled      bool      `json:"disabled"`
	WorkspaceRoot string    `json:"workspaceRoot"`
	SkillsRoot    string    `json:"skillsRoot"`
	AllowedAgents []string  `json:"allowedAgents"`
	AllowedModels []string  `json:"allowedModels"`
	QuotaLimit2h  float64   `json:"quotaLimit2h"`
	QuotaLimitDay float64   `json:"quotaLimitDay"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (u *User) IsAdmin() bool {
	return u != nil && strings.EqualFold(u.Role, RoleAdmin)
}

// Context is the immutable security capability token required to access any
// tenant Journal, Snapshot Workspace, or Actor Capability.
type Context struct {
	UserID        int64
	Username      string
	DisplayName   string
	Role          string
	WorkspaceRoot string
	SkillsRoot    string
	RuntimeRoot   string
	AllowedAgents []string
	AllowedModels []string
	QuotaLimit2h  float64
	QuotaLimitDay float64

	// ScopedWorkspaceRoot pins filesystem/sandbox access to a single shared or
	// ephemeral directory instead of the tenant's own WorkspaceRoot.
	ScopedWorkspaceRoot     string `json:"-"`
	ScopedWorkspaceReadOnly bool   `json:"-"`
}

// WithSharedWorkspace returns a copy of c strictly pinned to safeOwnerDir.
func (c *Context) WithSharedWorkspace(safeOwnerDir string, readOnly bool) *Context {
	if c == nil {
		return nil
	}
	cp := *c
	cp.ScopedWorkspaceRoot = filepath.Clean(safeOwnerDir)
	cp.ScopedWorkspaceReadOnly = readOnly
	return &cp
}

// DirectAdmin allows host execution only outside a shared or ephemeral scope.
func (c *Context) DirectAdmin() bool {
	return c.IsAdmin() && c.ScopedWorkspaceRoot == "" && !c.ScopedWorkspaceReadOnly
}

func (c *Context) IsAdmin() bool {
	return c != nil && strings.EqualFold(c.Role, RoleAdmin)
}

func (c *Context) AllowsAgent(agentID string) bool {
	if c == nil {
		return false
	}
	if c.IsAdmin() || len(c.AllowedAgents) == 0 {
		return true
	}
	for _, a := range c.AllowedAgents {
		if a == "*" || strings.EqualFold(a, agentID) {
			return true
		}
	}
	return false
}

func (c *Context) AllowsModel(model string) bool {
	if c == nil {
		return false
	}
	if c.IsAdmin() || len(c.AllowedModels) == 0 {
		return true
	}
	for _, m := range c.AllowedModels {
		if m == "*" {
			return true
		}
	}
	// Non-admin with explicit model allowlist: empty model does NOT bypass.
	if strings.TrimSpace(model) == "" {
		return false
	}
	for _, m := range c.AllowedModels {
		if strings.EqualFold(m, model) {
			return true
		}
		if strings.HasSuffix(m, "*") && strings.HasPrefix(strings.ToLower(model), strings.ToLower(strings.TrimSuffix(m, "*"))) {
			return true
		}
	}
	return false
}

// IsPathWithin reports whether target lies within or equals base after lexical cleaning.
func IsPathWithin(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	cleanBase := filepath.Clean(base)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func resolveExistingAncestor(absPath string) (string, error) {
	probe := absPath
	for {
		info, err := os.Lstat(probe)
		if err == nil {
			evalProbe, evalErr := filepath.EvalSymlinks(probe)
			if evalErr != nil {
				// Dangling symlink or unreadable link target: ALWAYS fail closed!
				if info.Mode()&os.ModeSymlink != 0 {
					return "", ErrPathEscape
				}
				return "", ErrPathEscape
			}
			suffix, relErr := filepath.Rel(probe, absPath)
			if relErr != nil {
				return "", ErrPathEscape
			}
			return filepath.Clean(filepath.Join(evalProbe, suffix)), nil
		}
		if !os.IsNotExist(err) {
			return "", ErrPathEscape
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return absPath, nil
		}
		probe = parent
	}
}

// ResolveInside guarantees target stays strictly inside baseDir even across symlinks
// and dangling symlinks (fail-closed if any existing symlink cannot be resolved inside baseDir).
func ResolveInside(baseDir, relOrAbs string) (string, error) {
	if strings.TrimSpace(baseDir) == "" || strings.ContainsRune(baseDir, 0) || strings.ContainsRune(relOrAbs, 0) {
		return "", ErrPathEscape
	}
	absBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return "", fmt.Errorf("invalid base: %w", err)
	}
	absBase, err = resolveExistingAncestor(absBase)
	if err != nil {
		return "", err
	}
	target := relOrAbs
	if !filepath.IsAbs(target) {
		target = filepath.Join(absBase, target)
	}
	absTarget, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return "", fmt.Errorf("invalid target: %w", err)
	}
	absTarget, err = resolveExistingAncestor(absTarget)
	if err != nil {
		return "", err
	}

	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", ErrPathEscape
	}
	return absTarget, nil
}

// ResolveWorkspacePath enforces tenant filesystem containment.
func (c *Context) ResolveWorkspacePath(path string) (string, error) {
	if c == nil {
		return "", ErrUnauthenticated
	}
	trimmed := strings.TrimSpace(path)
	if strings.TrimSpace(c.ScopedWorkspaceRoot) != "" {
		if trimmed == "" {
			return ResolveInside(c.ScopedWorkspaceRoot, ".")
		}
		return ResolveInside(c.ScopedWorkspaceRoot, trimmed)
	}
	if c.IsAdmin() && filepath.IsAbs(trimmed) {
		if strings.ContainsRune(trimmed, 0) {
			return "", ErrPathEscape
		}
		return filepath.Abs(filepath.Clean(trimmed))
	}
	if strings.TrimSpace(c.WorkspaceRoot) == "" {
		return "", ErrPathEscape
	}
	if trimmed == "" {
		return ResolveInside(c.WorkspaceRoot, ".")
	}
	return ResolveInside(c.WorkspaceRoot, trimmed)
}

func (c *Context) EnsureDirs() error {
	for _, dir := range []string{c.WorkspaceRoot, c.SkillsRoot, c.RuntimeRoot} {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if c.RuntimeRoot != "" {
		root, err := os.OpenRoot(c.RuntimeRoot)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, sub := range []string{"home", "tmp", "xdg-config", "xdg-cache", "xdg-data"} {
			info, err := root.Lstat(sub)
			if err == nil {
				if !info.IsDir() {
					return ErrPathEscape
				}
				continue
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if mkErr := root.Mkdir(sub, 0o755); mkErr != nil {
				if errors.Is(mkErr, os.ErrExist) {
					info2, statErr := root.Lstat(sub)
					if statErr != nil || !info2.IsDir() {
						return ErrPathEscape
					}
					continue
				}
				return mkErr
			}
		}
	}
	return nil
}

// safeHostEnvAllowlist prevents server secrets (IM_XIAOMING_*, API keys, tokens)
// from leaking into tenant PTY shells, git commands, or ACP agent subprocesses.
var safeHostEnvAllowlist = map[string]bool{
	"PATH":          true,
	"LANG":          true,
	"LC_ALL":        true,
	"LC_CTYPE":      true,
	"TERM":          true,
	"TZ":            true,
	"SSL_CERT_FILE": true,
	"SSL_CERT_DIR":  true,
	"HTTP_PROXY":    true,
	"HTTPS_PROXY":   true,
	"NO_PROXY":      true,
	"http_proxy":    true,
	"https_proxy":   true,
	"no_proxy":      true,
}

// SubprocessEnv builds a strictly scrubbed environment for tenant subprocesses.
// Host secrets are never inherited unless explicitly supplied via extra (e.g. AgentRecord.Env).
func (c *Context) SubprocessEnv(extra map[string]string) []string {
	envMap := map[string]string{
		"PATH": "/usr/local/bin:/usr/bin:/bin",
		"LANG": "C.UTF-8",
		"TERM": "xterm-256color",
	}
	for _, kv := range os.Environ() {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			k, v := kv[:idx], kv[idx+1:]
			if safeHostEnvAllowlist[k] {
				envMap[k] = v
			}
		}
	}
	if c != nil {
		envMap["IM_XIAOMING_USER"] = c.Username
		envMap["IM_XIAOMING_SKILLS_ROOT"] = c.SkillsRoot
		if strings.TrimSpace(c.ScopedWorkspaceRoot) != "" {
			envMap["IM_XIAOMING_WORKSPACE_ROOT"] = c.ScopedWorkspaceRoot
		} else {
			envMap["IM_XIAOMING_WORKSPACE_ROOT"] = c.WorkspaceRoot
		}
		if c.DirectAdmin() {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				envMap["HOME"] = home
			}
		} else if c.RuntimeRoot != "" {
			tenantHome := filepath.Join(c.RuntimeRoot, "home")
			tenantTmp := filepath.Join(c.RuntimeRoot, "tmp")
			envMap["HOME"] = tenantHome
			envMap["TMPDIR"] = tenantTmp
			envMap["STATATMP"] = tenantTmp
			envMap["XDG_CONFIG_HOME"] = filepath.Join(c.RuntimeRoot, "xdg-config")
			envMap["XDG_CACHE_HOME"] = filepath.Join(c.RuntimeRoot, "xdg-cache")
			envMap["XDG_DATA_HOME"] = filepath.Join(c.RuntimeRoot, "xdg-data")

			// Prepend tenant-writable ~/.local/bin and include host read-only toolchains (Stata, Go, Python).
			pathParts := []string{filepath.Join(tenantHome, ".local", "bin")}
			if cur := envMap["PATH"]; cur != "" {
				pathParts = append(pathParts, cur)
			}
			if st, err := os.Stat("/usr/local/stata19"); err == nil && st.IsDir() {
				pathParts = append(pathParts, "/usr/local/stata19")
			}
			if hostHome, err := os.UserHomeDir(); err == nil && hostHome != "" {
				if goBin := filepath.Join(hostHome, "go-toolchain", "go", "bin"); dirExists(goBin) {
					pathParts = append(pathParts, goBin)
				}
				// Expose host preinstalled user Python site-packages (mounted read-only in bwrap)
				// while keeping tenant ~/.local writable for per-user `pip install --user`.
				if pyDirs, err := filepath.Glob(filepath.Join(hostHome, ".local", "lib", "python*", "site-packages")); err == nil && len(pyDirs) > 0 {
					sort.Strings(pyDirs)
					if prev := envMap["PYTHONPATH"]; prev != "" {
						pyDirs = append([]string{prev}, pyDirs...)
					}
					envMap["PYTHONPATH"] = strings.Join(pyDirs, string(os.PathListSeparator))
				}
				// Expose host Stata ado/plus read-only while keeping tenant ~/ado/plus writable for `ssc install`.
				if adoPlus := filepath.Join(hostHome, "ado", "plus"); dirExists(adoPlus) {
					envMap["S_ADO"] = "BASE;" + adoPlus + ";.;PERSONAL;PLUS;OLDPLACE"
				}
			}
			envMap["PATH"] = strings.Join(pathParts, string(os.PathListSeparator))
		}
	}
	for k, v := range extra {
		envMap[k] = v
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
