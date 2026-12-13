package sandbox_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestSandbox_ScrubsHostSecretsFromSubprocessEnv(t *testing.T) {
	t.Setenv("IM_XIAOMING_ADMIN_PASS", "super-secret-pass")
	t.Setenv("OPENAI_API_KEY", "sk-secret-host-key")

	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        2,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
	}
	env := tc.SubprocessEnv(map[string]string{"AGENT_CUSTOM": "ok"})
	joined := strings.Join(env, "\n")
	require.NotContains(t, joined, "super-secret-pass")
	require.NotContains(t, joined, "sk-secret-host-key")
	require.Contains(t, joined, "AGENT_CUSTOM=ok")
	require.Contains(t, joined, "HOME="+filepath.Join(tmp, "runtime", "home"))
}

func TestSandbox_NonAdminFailClosedWhenStrictAndNoUserNS(t *testing.T) {
	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        2,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
	}
	eng := sandbox.NewEngine(sandbox.ModeStrict, false)
	_, bwrapOK := eng.Probe()

	spec, err := eng.WrapCommand(tc, tc.WorkspaceRoot, "/bin/sh", []string{"-c", "echo hi"}, nil)
	if bwrapOK {
		require.NoError(t, err)
		require.True(t, spec.Sandboxed)
		require.Contains(t, spec.Binary, "bwrap")
		require.Contains(t, spec.Args, "--unshare-pid")
		require.Contains(t, spec.Args, "--new-session")

		ptySpec, err := eng.WrapInteractivePTY(tc, tc.WorkspaceRoot, "/bin/bash", nil, nil)
		require.NoError(t, err)
		require.True(t, ptySpec.Sandboxed)
		require.NotContains(t, ptySpec.Args, "--new-session")
	} else {
		require.ErrorIs(t, err, sandbox.ErrSandboxUnavailable)
	}
}

func TestSandbox_AdminRunsDirectlyWithScrubbedEnv(t *testing.T) {
	t.Setenv("IM_XIAOMING_ADMIN_PASS", "never-leak")
	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
	}
	eng := sandbox.NewEngine(sandbox.ModeStrict, false)
	spec, err := eng.WrapCommand(tc, tc.WorkspaceRoot, "/bin/sh", nil, nil)
	require.NoError(t, err)
	require.Equal(t, "/bin/sh", spec.Binary)
	require.NotContains(t, strings.Join(spec.Env, "\n"), "never-leak")
}

func TestSandbox_NonAdminCanRunPythonAndStata(t *testing.T) {
	eng := sandbox.NewEngine(sandbox.ModeStrict, false)
	_, ok := eng.Probe()
	if !ok {
		t.Skip("bwrap unavailable")
	}

	tmp := t.TempDir()
	tc := &tenant.Context{
		UserID:        5,
		Username:      "researcher",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}

	// Verify Python3 + preinstalled site-packages inside bwrap.
	if _, err := exec.LookPath("python3"); err == nil {
		spec, err := eng.WrapCommand(tc, tc.WorkspaceRoot, "/bin/sh", []string{
			"-c", "python3 -c 'import sys; print(\"PY_OK\", sys.version_info[0])'",
		}, nil)
		require.NoError(t, err)
		cmd := exec.Command(spec.Binary, spec.Args...)
		cmd.Dir = spec.Dir
		cmd.Env = spec.Env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "python3 output: %s", string(out))
		require.Contains(t, string(out), "PY_OK 3")
	}

	// Verify Stata batch execution inside bwrap if installed on host.
	if _, err := exec.LookPath("stata-mp"); err == nil {
		spec, err := eng.WrapCommand(tc, tc.WorkspaceRoot, "/bin/sh", []string{
			"-c", `echo 'display "STATA_OK " 21*2' > test.do && stata-mp -q -b do test.do && cat test.log`,
		}, nil)
		require.NoError(t, err)
		cmd := exec.Command(spec.Binary, spec.Args...)
		cmd.Dir = spec.Dir
		cmd.Env = spec.Env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "stata-mp output: %s", string(out))
		require.Contains(t, string(out), "STATA_OK 42")
	}
}

func TestSandbox_RejectsEscapingTenantBinarySymlinkAndInvalidMounts(t *testing.T) {
	tmp := t.TempDir()
	outsideBin := filepath.Join(tmp, "host-secret-tool.sh")
	require.NoError(t, os.WriteFile(outsideBin, []byte("#!/bin/sh\necho SECRET\n"), 0o755))

	ws := filepath.Join(tmp, "ws")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	escapeLink := filepath.Join(ws, "escape-tool")
	require.NoError(t, os.Symlink(outsideBin, escapeLink))

	tc := &tenant.Context{
		UserID:        11,
		Username:      "mallory",
		Role:          tenant.RoleUser,
		WorkspaceRoot: ws,
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}
	require.NoError(t, tc.EnsureDirs())

	// BuildBwrapSpec must never auto-bind an escaping symlink target from inside tenant roots,
	// and must ignore relative, NUL, or root-overriding extraMounts.
	spec := sandbox.BuildBwrapSpec("/usr/bin/bwrap", tc, ws, escapeLink, nil, nil,
		sandbox.MountSpec{Src: outsideBin, Dst: "/", ReadOnly: true, Override: true},
		sandbox.MountSpec{Src: "relative/path", Dst: "/tmp/x", ReadOnly: true},
		sandbox.MountSpec{Src: outsideBin, Dst: "/tmp/bad\x00path", ReadOnly: true},
	)
	joined := strings.Join(spec.Args, "\n")
	require.NotContains(t, joined, outsideBin)

	eng := sandbox.NewEngine(sandbox.ModeStrict, false)
	_, bwrapOK := eng.Probe()
	if bwrapOK {
		_, err := eng.WrapCommand(tc, ws, escapeLink, nil, nil)
		require.ErrorIs(t, err, tenant.ErrPathEscape)

		// WrapOverlay must refuse root-path or relative targets.
		_, ok := eng.WrapOverlay(ws, ws, "/", "/bin/true", nil, nil)
		require.False(t, ok)
		_, ok = eng.WrapOverlay(ws, "relative", ws, "/bin/true", nil, nil)
		require.False(t, ok)
	}
}
