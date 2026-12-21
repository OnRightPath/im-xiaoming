package tenant_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/tenant"
)

func TestResolveInside_EdgeCasesAndSymlinkedNonExistentBase(t *testing.T) {
	tmp := t.TempDir()

	// Empty baseDir and NUL bytes fail closed.
	_, err := tenant.ResolveInside("", "foo.txt")
	require.ErrorIs(t, err, tenant.ErrPathEscape)
	_, err = tenant.ResolveInside(tmp, "bad\x00name")
	require.ErrorIs(t, err, tenant.ErrPathEscape)
	_, err = tenant.ResolveInside(tmp+"\x00x", "ok.txt")
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Non-existent baseDir under a symlinked parent must canonicalize cleanly without false ErrPathEscape.
	realParent := filepath.Join(tmp, "real-parent")
	require.NoError(t, os.MkdirAll(realParent, 0o755))
	linkParent := filepath.Join(tmp, "link-parent")
	require.NoError(t, os.Symlink(realParent, linkParent))

	futureBase := filepath.Join(linkParent, "future-ws")
	resolved, err := tenant.ResolveInside(futureBase, "nested/file.txt")
	require.NoError(t, err)
	expectedReal, err := filepath.EvalSymlinks(realParent)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(expectedReal, "future-ws", "nested", "file.txt"), resolved)

	// Traversal out of non-existent symlinked base is still rejected.
	_, err = tenant.ResolveInside(futureBase, "../escape.txt")
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Dangling symlink baseDir fails closed.
	danglingBase := filepath.Join(tmp, "dangling-base")
	require.NoError(t, os.Symlink(filepath.Join(tmp, "does-not-exist"), danglingBase))
	_, err = tenant.ResolveInside(danglingBase, "a.txt")
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Empty WorkspaceRoot on Context must fail closed (never fall back to process CWD).
	tc := &tenant.Context{UserID: 5, Username: "alice", Role: tenant.RoleUser, WorkspaceRoot: ""}
	_, err = tc.ResolveWorkspacePath("")
	require.ErrorIs(t, err, tenant.ErrPathEscape)
	_, err = tc.ResolveWorkspacePath("notes.txt")
	require.ErrorIs(t, err, tenant.ErrPathEscape)
}

func TestEnsureDirs_RejectsSymlinkedRuntimeSubdir(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside")
	rt := filepath.Join(tmp, "runtime")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.MkdirAll(rt, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(rt, "home")))

	tc := &tenant.Context{
		UserID:        8,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   rt,
	}
	err := tc.EnsureDirs()
	require.ErrorIs(t, err, tenant.ErrPathEscape)
}

func TestSafeIO_LongFilenameNilRootAndFIFO(t *testing.T) {
	tmp := t.TempDir()

	// Nil *os.Root returns ErrPathEscape instead of panicking.
	_, _, err := tenant.ReadRegularFileFromRoot(nil, "a.txt", 1024)
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Long valid filename (245 bytes) succeeds with AtomicWriteFileInRoot (no ENAMETOOLONG on temp file).
	longName := strings.Repeat("a", 241) + ".txt"
	require.NoError(t, tenant.AtomicWriteFileInRoot(tmp, longName, []byte("long-name-ok"), 0o644))
	got, n, err := tenant.ReadRegularFileInRoot(tmp, longName, 1024)
	require.NoError(t, err)
	require.EqualValues(t, len("long-name-ok"), n)
	require.Equal(t, "long-name-ok", string(got))

	// FIFO fails immediately with ErrNotRegularFile.
	fifoPath := filepath.Join(tmp, "pipe.fifo")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o644))
	_, _, err = tenant.ReadRegularFileInRoot(tmp, "pipe.fifo", 1024)
	require.ErrorIs(t, err, tenant.ErrNotRegularFile)
}

func TestIsPathWithin(t *testing.T) {
	require.False(t, tenant.IsPathWithin("", "/a/b"))
	require.False(t, tenant.IsPathWithin("/a", ""))
	require.True(t, tenant.IsPathWithin("/a/b", "/a/b"))
	require.True(t, tenant.IsPathWithin("/a/b", "/a/b/c/d"))
	require.True(t, tenant.IsPathWithin("/a/b/", "/a/b/c/../d"))
	require.False(t, tenant.IsPathWithin("/a/b", "/a/bc"))
	require.False(t, tenant.IsPathWithin("/a/b", "/a"))
	require.False(t, tenant.IsPathWithin("/a/b", "/a/b/../c"))
}
