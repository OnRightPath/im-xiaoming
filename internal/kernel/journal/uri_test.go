package journal

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/pkg/sqliteutil"
)

func queryMainDBFile(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`PRAGMA database_list`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, file string
		require.NoError(t, rows.Scan(&seq, &name, &file))
		if name == "main" {
			return file
		}
	}
	require.NoError(t, rows.Err())
	t.Fatal("main database not found in PRAGMA database_list")
	return ""
}

func TestJournal_SpecialCharsPathIsolatesTenants(t *testing.T) {
	base := t.TempDir()
	cases := []string{
		"claw#production",
		"claw#prod?mode=1&x=%23 space 中文",
	}
	for _, sub := range cases {
		t.Run(sub, func(t *testing.T) {
			dataDir := filepath.Join(base, sub)
			eng := NewEngine(dataDir)
			defer eng.Close()

			ev1, err := eng.AppendForUser(1, EventTurnUserMessage, "ws-1", "th-1", "t1", "u1", map[string]string{"content": "tenant-1-secret"})
			require.NoError(t, err)
			require.Equal(t, uint64(1), ev1.Seq)

			ev2, err := eng.AppendForUser(2, EventTurnUserMessage, "ws-2", "th-2", "t2", "u2", map[string]string{"content": "tenant-2-secret"})
			require.NoError(t, err)
			require.Equal(t, uint64(1), ev2.Seq, "tenant 2 must have independent seq starting at 1")

			tl1, err := eng.acquireLog(1)
			require.NoError(t, err)
			defer eng.releaseLog(tl1)
			tl2, err := eng.acquireLog(2)
			require.NoError(t, err)
			defer eng.releaseLog(tl2)

			file1 := queryMainDBFile(t, tl1.db)
			file2 := queryMainDBFile(t, tl2.db)
			require.NotEqual(t, file1, file2, "tenants must resolve to distinct SQLite database files")
			require.True(t, sqliteutil.SameCanonicalPath(file1, filepath.Join(dataDir, "tenants", "u1", "journal.db")), "unexpected u1 db path: %s", file1)
			require.True(t, sqliteutil.SameCanonicalPath(file2, filepath.Join(dataDir, "tenants", "u2", "journal.db")), "unexpected u2 db path: %s", file2)

			// Verify pragmas were applied properly through the escaped URI.
			var mode string
			require.NoError(t, tl1.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode))
			require.Equal(t, "wal", mode)

			// Verify completely independent event replay.
			evs1, err := eng.Replay(1, 0, 100)
			require.NoError(t, err)
			require.Len(t, evs1, 1)
			require.Contains(t, string(evs1[0].Payload), "tenant-1-secret")

			evs2, err := eng.Replay(2, 0, 100)
			require.NoError(t, err)
			require.Len(t, evs2, 1)
			require.Contains(t, string(evs2[0].Payload), "tenant-2-secret")
		})
	}
}
