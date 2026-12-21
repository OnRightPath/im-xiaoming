package sqliteutil_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"im-xiaoming/internal/pkg/sqliteutil"
)

func TestFileDSNAndVerifyDatabasePath_SpecialChars(t *testing.T) {
	base := t.TempDir()
	p1 := filepath.Join(base, "dir#prod?a=1&b=%23 space 中文", "test.db")
	p2 := filepath.Join(base, "dir#staging?a=2&b=%23 space 中文", "test.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(p1), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(p2), 0o755))

	dsn1, abs1, err := sqliteutil.FileDSN(p1, "journal_mode(WAL)", "busy_timeout(3000)")
	require.NoError(t, err)
	dsn2, abs2, err := sqliteutil.FileDSN(p2, "journal_mode(WAL)", "busy_timeout(3000)")
	require.NoError(t, err)
	require.NotEqual(t, dsn1, dsn2)

	db1, err := sql.Open("sqlite", dsn1)
	require.NoError(t, err)
	defer db1.Close()
	require.NoError(t, sqliteutil.VerifyDatabasePath(db1, abs1))

	db2, err := sql.Open("sqlite", dsn2)
	require.NoError(t, err)
	defer db2.Close()
	require.NoError(t, sqliteutil.VerifyDatabasePath(db2, abs2))

	// Cross-checking against the wrong path must fail.
	require.Error(t, sqliteutil.VerifyDatabasePath(db1, abs2))

	// In-memory DB resolves to an empty file path and must fail VerifyDatabasePath.
	memDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer memDB.Close()
	require.Error(t, sqliteutil.VerifyDatabasePath(memDB, abs1))

	// Verify pragmas were applied properly.
	var mode string
	require.NoError(t, db1.QueryRow(`PRAGMA journal_mode`).Scan(&mode))
	require.Equal(t, "wal", mode)
}

func TestFileDSN_NoPragmas(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plain.db")
	dsn, abs, err := sqliteutil.FileDSN(p)
	require.NoError(t, err)
	require.NotContains(t, dsn, "?")
	require.True(t, filepath.IsAbs(abs))
}

func TestSameCanonicalPathAndResolvePathForCompare(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	linkDir := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(realDir, linkDir))

	realFile := filepath.Join(realDir, "future.db")
	linkFile := filepath.Join(linkDir, "future.db")
	require.True(t, sqliteutil.SameCanonicalPath(realFile, linkFile))
	require.Equal(t, sqliteutil.ResolvePathForCompare(realFile), sqliteutil.ResolvePathForCompare(linkFile))

	otherFile := filepath.Join(realDir, "other.db")
	require.False(t, sqliteutil.SameCanonicalPath(realFile, otherFile))
}

func TestEnsureColumn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cols.db")
	dsn, _, err := sqliteutil.FileDSN(p)
	require.NoError(t, err)
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)

	// First addition succeeds.
	require.NoError(t, sqliteutil.EnsureColumn(db, `ALTER TABLE items ADD COLUMN label TEXT NOT NULL DEFAULT ''`))
	// Second addition (duplicate column name) is ignored.
	require.NoError(t, sqliteutil.EnsureColumn(db, `ALTER TABLE items ADD COLUMN label TEXT NOT NULL DEFAULT ''`))
	// Non-duplicate error (missing table) must be returned.
	require.Error(t, sqliteutil.EnsureColumn(db, `ALTER TABLE nonexistent ADD COLUMN label TEXT`))
}
