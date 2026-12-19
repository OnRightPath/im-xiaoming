package sandbox

import (
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/tenant"
	"os"
	"path/filepath"
	"testing"
)

func TestApprovalProfiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, "outside")))
	require.Equal(t, Strict, Profile("", false))
	require.Equal(t, Automatic, Profile("", true))
	require.True(t, AllowOnce(Automatic, "execute", "", nil))
	require.Equal(t, Strict, Profile("typo", true))
	for _, p := range []string{Strict, Daily, Trusted} {
		require.Equal(t, p != Strict, AllowOnce(p, "read", root, []string{"main.go"}))
		require.Equal(t, p == Trusted, AllowOnce(p, "edit", root, []string{"main.go"}))
		for _, kind := range []string{"execute", "delete", "move", "fetch", "other"} {
			require.False(t, AllowOnce(p, kind, root, []string{"main.go"}))
		}
		for _, path := range []string{"", "../secret", "outside/key", ".env", "a/.git/config", "key.pem"} {
			require.False(t, AllowOnce(p, "read", root, []string{"main.go", path}), path)
		}
	}
	t.Setenv("PATH", root)
	tc := &tenant.Context{Role: tenant.RoleUser}
	require.Equal(t, "blocked", NewEngine("typo", true).Posture(tc))
	require.Equal(t, "blocked", NewEngine(ModeStrict, true).Posture(tc))
	require.Equal(t, "development-fallback", NewEngine(ModeAuto, true).Posture(tc))
}
