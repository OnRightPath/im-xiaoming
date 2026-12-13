package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestControlStore_SpecialCharsPathUsesDistinctDatabase(t *testing.T) {
	base := t.TempDir()
	dir1 := filepath.Join(base, "claw#prod?a=1&b=%23 space 中文")
	dir2 := filepath.Join(base, "claw#staging?a=2&b=%23 space 中文")

	c1, err := NewControlStore(dir1)
	require.NoError(t, err)
	defer c1.Close()

	c2, err := NewControlStore(dir2)
	require.NoError(t, err)
	defer c2.Close()

	require.NoError(t, c1.SetSystemSetting("k", "from-prod"))
	require.NoError(t, c2.SetSystemSetting("k", "from-staging"))

	v1, ok1, err := c1.GetSystemSetting("k")
	require.NoError(t, err)
	require.True(t, ok1)
	require.Equal(t, "from-prod", v1)

	v2, ok2, err := c2.GetSystemSetting("k")
	require.NoError(t, err)
	require.True(t, ok2)
	require.Equal(t, "from-staging", v2)

	var fk int
	require.NoError(t, c1.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk))
	require.Equal(t, 1, fk)

	var mode string
	require.NoError(t, c1.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode))
	require.Equal(t, "wal", mode)
}
