package sqliteutil

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// FileDSN builds a percent-encoded SQLite file: URI for path with optional
// _pragma query parameters, returning the DSN and the cleaned absolute path.
func FileDSN(path string, pragmas ...string) (dsn string, absPath string, err error) {
	absPath, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	absPath = filepath.Clean(absPath)
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := url.URL{
		Scheme: "file",
		Path:   slashPath,
	}
	if len(pragmas) > 0 {
		q := url.Values{}
		for _, p := range pragmas {
			q.Add("_pragma", p)
		}
		u.RawQuery = q.Encode()
	}
	return u.String(), absPath, nil
}

// VerifyDatabasePath queries PRAGMA database_list and verifies that the main
// database file matches expectedPath after canonicalization.
func VerifyDatabasePath(db *sql.DB, expectedPath string) error {
	rows, err := db.Query(`PRAGMA database_list`)
	if err != nil {
		return fmt.Errorf("verify sqlite database path: %w", err)
	}
	defer rows.Close()
	var actual string
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			return fmt.Errorf("scan sqlite database_list: %w", err)
		}
		if name == "main" {
			actual = file
			break
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate sqlite database_list: %w", err)
	}
	if actual == "" {
		return fmt.Errorf("sqlite main database resolved to empty path (expected %q)", expectedPath)
	}
	if SameCanonicalPath(actual, expectedPath) {
		return nil
	}
	return fmt.Errorf("sqlite database path mismatch: opened %q, expected %q", actual, expectedPath)
}

// SameCanonicalPath reports whether paths a and b refer to the same file path
// after lexical cleaning and symlink resolution.
func SameCanonicalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	return ResolvePathForCompare(ca) == ResolvePathForCompare(cb)
}

// ResolvePathForCompare canonicalizes p by resolving symlinks on p or, if p
// does not exist yet, on its parent directory.
func ResolvePathForCompare(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Clean(filepath.Join(dir, filepath.Base(p)))
	}
	return filepath.Clean(p)
}

// EnsureColumn executes an ALTER TABLE ADD COLUMN statement and ignores only
// SQLite's "duplicate column name" error, returning any other database error.
func EnsureColumn(db *sql.DB, alterSQL string) error {
	if _, err := db.Exec(alterSQL); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
		return err
	}
	return nil
}
