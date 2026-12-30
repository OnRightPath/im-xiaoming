package sandbox_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestTenantAndSandbox_ScopedSharedWorkspaceIsolation(t *testing.T) {
	tmp := t.TempDir()
	ownerProj := filepath.Join(tmp, "alice-ws", "shared-project")
	ownerPrivate := filepath.Join(tmp, "alice-ws", "private-project")
	bobWS := filepath.Join(tmp, "bob-ws")
	bobSkills := filepath.Join(tmp, "bob-skills")
	bobRuntime := filepath.Join(tmp, "bob-runtime")

	require.NoError(t, os.MkdirAll(ownerProj, 0o755))
	require.NoError(t, os.MkdirAll(ownerPrivate, 0o755))
	require.NoError(t, os.MkdirAll(bobWS, 0o755))
	require.NoError(t, os.MkdirAll(bobSkills, 0o755))
	require.NoError(t, os.MkdirAll(bobRuntime, 0o755))

	// 1. Even an admin with WithSharedWorkspace is strictly pinned to ScopedWorkspaceRoot.
	adminTC := &tenant.Context{
		UserID:        1,
		Username:      "alice",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: filepath.Join(tmp, "alice-ws"),
		SkillsRoot:    filepath.Join(tmp, "alice-skills"),
		RuntimeRoot:   filepath.Join(tmp, "alice-rt"),
	}
	adminScoped := adminTC.WithSharedWorkspace(ownerProj, true)
	disabled := sandbox.NewEngine(sandbox.ModeDisabled, true)
	require.Equal(t, "admin-direct", disabled.Posture(adminTC))
	require.Equal(t, "blocked", disabled.Posture(adminScoped))
	require.Equal(t, "blocked", disabled.Posture(adminTC.WithSharedWorkspace(ownerProj, false)))
	require.Contains(t, adminScoped.SubprocessEnv(nil), "HOME="+filepath.Join(adminTC.RuntimeRoot, "home"))
	got, err := adminScoped.ResolveWorkspacePath(filepath.Join(ownerProj, "notes.md"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(ownerProj, "notes.md"), got)
	_, err = adminScoped.ResolveWorkspacePath(filepath.Join(ownerPrivate, "secret.md"))
	require.ErrorIs(t, err, tenant.ErrPathEscape)
	_, err = adminScoped.ResolveWorkspacePath("/etc/passwd")
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// 2. Non-admin collaborator bwrap spec binds ONLY ScopedWorkspaceRoot (ro or rw)
	// plus Bob's own skills/runtime — NEVER Bob's WorkspaceRoot or Alice's other dirs.
	bobTC := &tenant.Context{
		UserID:        2,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: bobWS,
		SkillsRoot:    bobSkills,
		RuntimeRoot:   bobRuntime,
	}
	require.NoError(t, bobTC.EnsureDirs())

	bobRO := bobTC.WithSharedWorkspace(ownerProj, true)
	roEnv := strings.Join(bobRO.SubprocessEnv(nil), "\n")
	require.Contains(t, roEnv, "IM_XIAOMING_WORKSPACE_ROOT="+ownerProj)
	require.NotContains(t, roEnv, "IM_XIAOMING_WORKSPACE_ROOT="+bobWS)

	roSpec := sandbox.BuildBwrapSpec("/usr/bin/bwrap", bobRO, ownerProj, "/bin/sh", []string{"-c", "ls"}, nil)
	roArgs := strings.Join(roSpec.Args, "\n")
	require.Contains(t, roArgs, "--ro-bind\n"+ownerProj+"\n"+ownerProj)
	require.NotContains(t, roArgs, "--bind\n"+ownerProj+"\n"+ownerProj)
	require.NotContains(t, roArgs, bobWS)
	require.NotContains(t, roArgs, ownerPrivate)
	require.Contains(t, roArgs, "--bind\n"+bobRuntime+"\n"+bobRuntime)
	require.Contains(t, roArgs, "--bind\n"+bobSkills+"\n"+bobSkills)

	// Writable shared workspace switches ScopedWorkspaceRoot to --bind while still hiding bobWS & ownerPrivate.
	bobRW := bobTC.WithSharedWorkspace(ownerProj, false)
	rwSpec := sandbox.BuildBwrapSpec("/usr/bin/bwrap", bobRW, ownerProj, "/bin/sh", []string{"-c", "ls"}, nil)
	rwArgs := strings.Join(rwSpec.Args, "\n")
	require.Contains(t, rwArgs, "--bind\n"+ownerProj+"\n"+ownerProj)
	require.NotContains(t, rwArgs, bobWS)
	require.NotContains(t, rwArgs, ownerPrivate)
}
