package workspace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
)

func TestPreviewChanges_ReadOnlyScopedWorkspaceNeverWritesGitObjects(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "shared-repo")
	require.NoError(t, os.MkdirAll(repoDir, 0o755))

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@local",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@local",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("line1\n"), 0o644))
	runGit("add", "tracked.txt")
	runGit("commit", "-m", "initial")

	// Modify tracked file AND add untracked file.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("line1\nline2\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "untracked.txt"), []byte("new file\n"), 0o644))

	// Lock .git/objects read-only so any write-tree/hash-object/add -A would fail immediately!
	objDir := filepath.Join(repoDir, ".git", "objects")
	require.NoError(t, os.Chmod(objDir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(objDir, 0o755) })

	bobTC := (&tenant.Context{
		UserID:        2,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "bob-ws"),
		SkillsRoot:    filepath.Join(tmp, "bob-skills"),
		RuntimeRoot:   filepath.Join(tmp, "bob-rt"),
	}).WithSharedWorkspace(repoDir, true)

	sb := sandbox.NewEngine(sandbox.ModeStrict, false)
	if !sb.CanIsolate() {
		t.Skip("scoped Git preview requires bwrap")
	}
	mgr := workspace.NewManager(policy.NewGate(nil), sb)
	preview, err := mgr.PreviewChanges(t.Context(), bobTC, repoDir, "", "")
	require.NoError(t, err)
	require.Empty(t, preview.Version, "read-only working tree preview must not return a committable version")
	require.Contains(t, preview.Files, "tracked.txt")
	require.Contains(t, preview.Files, "untracked.txt")
	require.Contains(t, preview.Diff, "+line2")
	require.Contains(t, preview.Diff, "+new file")
}
