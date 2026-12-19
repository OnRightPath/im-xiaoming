package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"im-xiaoming/internal/kernel/tenant"
)

var (
	ErrSandboxUnavailable = errors.New("OS sandbox unavailable for non-admin tenant (fail-closed)")
)

const (
	ModeAuto     = "auto"
	ModeStrict   = "strict"
	ModeDisabled = "disabled"
)

// Engine enforces OS-level process, IPC, and filesystem isolation (via bubblewrap)
// for tenant subprocesses (PTY shells, git commands, ACP agents, and ACP-created terminals).
type Engine struct {
	mode                     string
	allowUnsandboxedNonAdmin bool

	probeOnce sync.Once
	bwrapPath string
	bwrapOK   bool
}

func NewEngine(mode string, allowUnsandboxedNonAdmin bool) *Engine {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = ModeAuto
	} else if m != ModeAuto && m != ModeStrict && m != ModeDisabled {
		m = ModeStrict
	}
	return &Engine{
		mode:                     m,
		allowUnsandboxedNonAdmin: allowUnsandboxedNonAdmin,
	}
}

// Probe checks once whether bubblewrap can create isolated namespaces in the current kernel.
func (e *Engine) Probe() (string, bool) {
	e.probeOnce.Do(func() {
		p, err := exec.LookPath("bwrap")
		if err != nil {
			return
		}
		e.bwrapPath = p
		cmd := exec.Command(p,
			"--ro-bind", "/usr", "/usr",
			"--ro-bind-try", "/bin", "/bin",
			"--ro-bind-try", "/lib", "/lib",
			"--ro-bind-try", "/lib64", "/lib64",
			"--proc", "/proc",
			"--dev", "/dev",
			"--tmpfs", "/tmp",
			"--unshare-pid",
			"--unshare-ipc",
			"/bin/true",
		)
		if err := cmd.Run(); err == nil {
			e.bwrapOK = true
		}
	})
	return e.bwrapPath, e.bwrapOK
}

// CanIsolate reports whether a non-admin command will actually run under bubblewrap.
func (e *Engine) CanIsolate() bool {
	if e == nil || e.mode == ModeDisabled {
		return false
	}
	_, ok := e.Probe()
	return ok
}

// Posture describes tenant isolation, independently of any PrivacyFS overlay.
func (e *Engine) Posture(tc *tenant.Context) string {
	if tc == nil {
		return "blocked"
	}
	if tc.IsAdmin() {
		return "admin-direct"
	}
	if e == nil {
		return "blocked"
	}
	if e.mode == ModeDisabled {
		return "disabled"
	}
	if e.CanIsolate() {
		return "bwrap"
	}
	if e.mode == ModeAuto && e.allowUnsandboxedNonAdmin {
		return "development-fallback"
	}
	return "blocked"
}

// Status reports the active isolation posture for diagnostics/telemetry.
func (e *Engine) Status() map[string]any {
	p, ok := e.Probe()
	return map[string]any{
		"mode":                     e.mode,
		"bwrapPath":                p,
		"nonAdminPosture":          e.Posture(&tenant.Context{Role: tenant.RoleUser}),
		"networkNamespace":         "inherited",
		"bwrapAvailable":           ok,
		"allowUnsandboxedNonAdmin": e.allowUnsandboxedNonAdmin,
	}
}

// MountSpec defines an explicit bind mount injected into the bwrap sandbox for
// managed host runtimes (e.g. ACP agents), while keeping tenant workspace isolation intact.
type MountSpec struct {
	Src      string
	Dst      string
	ReadOnly bool
	Override bool // When true, shadows an earlier mount at the same Dst (e.g., FUSE privacy overlay).
}

// CommandSpec is the concrete OS invocation produced by WrapCommand.
type CommandSpec struct {
	Binary    string
	Args      []string
	Dir       string
	Env       []string
	Sandboxed bool
}

// WrapCommand builds a safe OS CommandSpec for tc with strict default tenant isolation.
// Non-admin tenants are wrapped in bubblewrap when available, and fail-closed BEFORE
// touching the filesystem when OS isolation cannot be established.
func (e *Engine) WrapCommand(tc *tenant.Context, cwd, bin string, args []string, extraEnv map[string]string) (*CommandSpec, error) {
	return e.WrapCommandWithMounts(tc, cwd, bin, args, extraEnv, nil)
}

// WrapCommandWithMounts builds a safe OS CommandSpec for tc with optional scoped bind mounts
// (used by managed ACP agents to access their host toolchains/auth while remaining isolated to tc's workspace).
func (e *Engine) WrapCommandWithMounts(tc *tenant.Context, cwd, bin string, args []string, extraEnv map[string]string, mounts []MountSpec) (*CommandSpec, error) {
	return e.wrapCommandInternal(tc, cwd, bin, args, extraEnv, mounts, true)
}

// WrapInteractivePTY builds a sandboxed CommandSpec for an interactive shell attached to a
// freshly allocated PTY (which already runs in its own session via Setsid+Setctty, so bwrap
// omits --new-session to preserve controlling-terminal job control and Ctrl+C).
func (e *Engine) WrapInteractivePTY(tc *tenant.Context, cwd, bin string, args []string, extraEnv map[string]string) (*CommandSpec, error) {
	return e.wrapCommandInternal(tc, cwd, bin, args, extraEnv, nil, false)
}

// WrapInteractivePTYWithMounts adds runtime mounts for a dedicated login command.
func (e *Engine) WrapInteractivePTYWithMounts(tc *tenant.Context, cwd, bin string, args []string, extraEnv map[string]string, mounts []MountSpec) (*CommandSpec, error) {
	return e.wrapCommandInternal(tc, cwd, bin, args, extraEnv, mounts, false)
}

func (e *Engine) wrapCommandInternal(tc *tenant.Context, cwd, bin string, args []string, extraEnv map[string]string, mounts []MountSpec, newSession bool) (*CommandSpec, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	safeCWD, err := tc.ResolveWorkspacePath(cwd)
	if err != nil {
		return nil, err
	}

	// Decide before creating directories. Diagnostics use this same decision.
	posture := e.Posture(tc)
	if posture == "blocked" {
		return nil, fmt.Errorf("%w: bwrap or user namespaces unavailable", ErrSandboxUnavailable)
	}
	for _, m := range mounts {
		if m.Override && posture == "bwrap" {
			if !filepath.IsAbs(m.Src) || !filepath.IsAbs(m.Dst) || filepath.Clean(m.Dst) == "/" {
				return nil, fmt.Errorf("invalid overlay mount")
			}
			if _, err := os.Stat(m.Src); err != nil {
				return nil, fmt.Errorf("overlay unavailable: %w", err)
			}
		}
	}
	if err := tc.EnsureDirs(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(safeCWD, 0o755); err != nil {
		return nil, err
	}

	env := tc.SubprocessEnv(extraEnv)
	if posture == "bwrap" {
		if absBin, err := exec.LookPath(bin); err == nil {
			if realBin, err := filepath.EvalSymlinks(absBin); err == nil && isEscapingTenantBinary(tc, absBin, realBin) {
				return nil, tenant.ErrPathEscape
			}
		}
		return buildBwrapSpecInternal(e.bwrapPath, tc, safeCWD, bin, args, env, newSession, mounts...), nil
	}
	return &CommandSpec{
		Binary:    bin,
		Args:      append([]string(nil), args...),
		Dir:       safeCWD,
		Env:       env,
		Sandboxed: false,
	}, nil
}

// BuildBwrapSpec constructs deterministic bubblewrap argv with PID/IPC isolation,
// read-only system mounts, tenant-only writable binds, optional scoped runtime mounts,
// and symlink-safe binary resolution.
func BuildBwrapSpec(bwrapBin string, tc *tenant.Context, safeCWD, bin string, args, env []string, extraMounts ...MountSpec) *CommandSpec {
	return buildBwrapSpecInternal(bwrapBin, tc, safeCWD, bin, args, env, true, extraMounts...)
}

func buildBwrapSpecInternal(bwrapBin string, tc *tenant.Context, safeCWD, bin string, args, env []string, newSession bool, extraMounts ...MountSpec) *CommandSpec {
	bargs := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--unshare-ipc",
	}
	if newSession {
		bargs = append(bargs, "--new-session")
	}
	bargs = append(bargs,
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/sbin", "/sbin",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/etc/alternatives", "/etc/alternatives",
		"--ro-bind-try", "/etc/ssl", "/etc/ssl",
		"--ro-bind-try", "/etc/pki", "/etc/pki",
		"--ro-bind-try", "/etc/crypto-policies", "/etc/crypto-policies",
		"--ro-bind-try", "/etc/ca-certificates", "/etc/ca-certificates",
		"--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf",
		"--ro-bind-try", "/run/systemd/resolve", "/run/systemd/resolve",
		"--ro-bind-try", "/etc/nsswitch.conf", "/etc/nsswitch.conf",
		"--ro-bind-try", "/etc/authselect", "/etc/authselect",
		"--ro-bind-try", "/etc/localtime", "/etc/localtime",
		"--ro-bind-try", "/etc/fonts", "/etc/fonts",
		"--ro-bind-try", "/etc/hosts", "/etc/hosts",
		"--ro-bind-try", "/etc/passwd", "/etc/passwd",
		"--ro-bind-try", "/etc/group", "/etc/group",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
	)

	seenBinds := map[string]bool{}
	addBind := func(src, dst string, ro bool) {
		src = strings.TrimSpace(src)
		dst = strings.TrimSpace(dst)
		if src == "" || dst == "" || strings.ContainsRune(src, 0) || strings.ContainsRune(dst, 0) {
			return
		}
		cleanSrc := filepath.Clean(src)
		cleanDst := filepath.Clean(dst)
		if !filepath.IsAbs(cleanSrc) || !filepath.IsAbs(cleanDst) || cleanDst == "/" || seenBinds[cleanDst] {
			return
		}
		seenBinds[cleanDst] = true
		if ro {
			bargs = append(bargs, "--ro-bind", cleanSrc, cleanDst)
		} else {
			bargs = append(bargs, "--bind", cleanSrc, cleanDst)
		}
	}
	for _, rwDir := range []string{tc.WorkspaceRoot, tc.SkillsRoot, tc.RuntimeRoot} {
		if rwDir == "" {
			continue
		}
		if absDir, err := filepath.Abs(rwDir); err == nil && filepath.Clean(absDir) != "/" {
			if realDir, err := filepath.EvalSymlinks(absDir); err == nil && filepath.Clean(realDir) != "/" {
				addBind(realDir, realDir, false)
			}
			addBind(absDir, absDir, false)
		}
	}

	// Mount shared read-only scientific/data toolchains (Python site-packages, Stata ado, fonts, Go)
	// so non-admin tenants can use Stata, Python scientific libraries, etc. inside bwrap without
	// exposing admin projects, credentials, or other tenants' files.
	if hostHome, err := os.UserHomeDir(); err == nil && hostHome != "" {
		if pyLibs, err := filepath.Glob(filepath.Join(hostHome, ".local", "lib", "python*")); err == nil {
			for _, p := range pyLibs {
				addBind(p, p, true)
			}
		}
		if adoPlus := filepath.Join(hostHome, "ado", "plus"); statExists(adoPlus) {
			addBind(adoPlus, adoPlus, true)
		}
		if goToolchain := filepath.Join(hostHome, "go-toolchain"); statExists(goToolchain) {
			addBind(goToolchain, goToolchain, true)
		}
		if hostFonts := filepath.Join(hostHome, ".fonts"); statExists(hostFonts) && tc.RuntimeRoot != "" {
			if safeFontsDst, err := tenant.ResolveInside(tc.RuntimeRoot, filepath.Join("home", ".fonts")); err == nil {
				addBind(hostFonts, safeFontsDst, true)
			}
		}
	}

	// Apply explicit scoped runtime/auth mounts (used by managed ACP agents).
	for _, m := range extraMounts {
		src := strings.TrimSpace(m.Src)
		dst := strings.TrimSpace(m.Dst)
		if src == "" || strings.ContainsRune(src, 0) || strings.ContainsRune(dst, 0) {
			continue
		}
		if dst == "" {
			dst = src
		}
		cleanSrc := filepath.Clean(src)
		cleanDst := filepath.Clean(dst)
		if !filepath.IsAbs(cleanSrc) || !filepath.IsAbs(cleanDst) || cleanDst == "/" {
			continue
		}
		if _, err := os.Stat(cleanSrc); err != nil {
			continue
		}
		if m.Override {
			seenBinds[cleanDst] = true
			if m.ReadOnly {
				bargs = append(bargs, "--ro-bind", cleanSrc, cleanDst)
			} else {
				bargs = append(bargs, "--bind", cleanSrc, cleanDst)
			}
			continue
		}
		addBind(cleanSrc, cleanDst, m.ReadOnly)
	}

	// Resolve symlinks on the target binary so both the bind mount and executed path match inside bwrap.
	execBin := bin
	if absBin, err := exec.LookPath(bin); err == nil {
		realBin := absBin
		if resolved, err := filepath.EvalSymlinks(absBin); err == nil {
			realBin = resolved
		}
		if !isEscapingTenantBinary(tc, absBin, realBin) &&
			!strings.HasPrefix(realBin, "/usr/") && !strings.HasPrefix(realBin, "/bin/") && !strings.HasPrefix(realBin, "/sbin/") {
			if !seenBinds[realBin] {
				bargs = append(bargs, "--ro-bind", realBin, realBin)
			}
			execBin = realBin
		}
	}

	bargs = append(bargs, "--chdir", safeCWD, "--", execBin)
	bargs = append(bargs, args...)

	return &CommandSpec{
		Binary:    bwrapBin,
		Args:      bargs,
		Dir:       safeCWD,
		Env:       env,
		Sandboxed: true,
	}
}

// WrapOverlay runs bin inside a lightweight host-transparent bwrap mount namespace
// (--dev-bind / /) where ONLY overlayDst is shadowed by overlaySrc (e.g., a FUSE
// privacyfs view). Host auth, CLI binaries, network, PID, and IPC remain untouched.
func (e *Engine) WrapOverlay(cwd, overlaySrc, overlayDst, bin string, args, env []string) (*CommandSpec, bool) {
	if e == nil || e.mode == ModeDisabled {
		return nil, false
	}
	bwrapBin, ok := e.Probe()
	if !ok || bwrapBin == "" || overlaySrc == "" || overlayDst == "" ||
		strings.ContainsRune(overlaySrc, 0) || strings.ContainsRune(overlayDst, 0) {
		return nil, false
	}
	cleanSrc := filepath.Clean(overlaySrc)
	cleanDst := filepath.Clean(overlayDst)
	if !filepath.IsAbs(cleanSrc) || !filepath.IsAbs(cleanDst) || cleanDst == "/" {
		return nil, false
	}
	bargs := []string{
		"--die-with-parent",
		"--dev-bind", "/", "/",
		"--bind", cleanSrc, cleanDst,
	}
	if realDst, err := filepath.EvalSymlinks(cleanDst); err == nil && realDst != "" && realDst != cleanDst && realDst != "/" {
		bargs = append(bargs, "--bind", cleanSrc, realDst)
	}
	if cwd != "" {
		bargs = append(bargs, "--chdir", cwd)
	}
	bargs = append(bargs, "--", bin)
	bargs = append(bargs, args...)
	return &CommandSpec{
		Binary:    bwrapBin,
		Args:      bargs,
		Dir:       cwd,
		Env:       env,
		Sandboxed: false,
	}, true
}

func isPathWithin(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	cleanRoot := filepath.Clean(root)
	cleanP := filepath.Clean(p)
	rel, err := filepath.Rel(cleanRoot, cleanP)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// isEscapingTenantBinary detects a symlink placed inside any tenant-writable directory
// whose resolved target lies outside all tenant-writable directories, preventing bwrap
// from auto-binding arbitrary host files into the sandbox.
func isEscapingTenantBinary(tc *tenant.Context, absBin, realBin string) bool {
	if tc == nil || tc.IsAdmin() {
		return false
	}
	roots := make([]string, 0, 6)
	for _, r := range []string{tc.WorkspaceRoot, tc.SkillsRoot, tc.RuntimeRoot} {
		if r == "" {
			continue
		}
		if absR, err := filepath.Abs(filepath.Clean(r)); err == nil {
			roots = append(roots, absR)
			if evalR, err := filepath.EvalSymlinks(absR); err == nil && evalR != absR {
				roots = append(roots, evalR)
			}
		}
	}
	inTenant := false
	for _, r := range roots {
		if isPathWithin(r, absBin) {
			inTenant = true
			break
		}
	}
	if !inTenant {
		return false
	}
	for _, r := range roots {
		if isPathWithin(r, realBin) {
			return false
		}
	}
	return true
}

func statExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
