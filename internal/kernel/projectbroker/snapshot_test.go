package projectbroker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCatalogSelectBindsBytesModeAndDirectory(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "selected", "first")
	put(t, dir, "another", "unchanged")
	var scanner Scanner
	catalog, err := scanner.Scan(t.Context(), dir, nil)
	require.NoError(t, err)
	require.Len(t, catalog.Files, 2)
	snap, err := catalog.Select(t.Context(), dir, nil)
	require.NoError(t, err)
	require.NotNil(t, snap.Files)
	require.Empty(t, snap.Files)
	_, err = catalog.Select(t.Context(), dir, []string{"outside"})
	require.ErrorIs(t, err, os.ErrPermission)
	put(t, dir, "selected", "other")
	_, err = catalog.Select(t.Context(), dir, []string{"selected"})
	require.ErrorIs(t, err, ErrConflict)
	snap, err = catalog.Select(t.Context(), dir, []string{"another"})
	require.NoError(t, err)
	require.Len(t, snap.Files, 1)
	require.NoError(t, os.Chmod(filepath.Join(dir, "another"), 0700))
	_, err = catalog.Select(t.Context(), dir, []string{"another"})
	require.ErrorIs(t, err, ErrConflict)
	_, err = catalog.Select(t.Context(), t.TempDir(), nil)
	require.ErrorIs(t, err, ErrConflict)
}

func TestScannerRechecksContentAndPaths(t *testing.T) {
	var scanner Scanner
	dir := t.TempDir()
	put(t, dir, "a", "public")
	put(t, dir, "credentials.txt", "public")
	for _, body := range []string{"public", "sk-" + strings.Repeat("a", 28), "public"} {
		put(t, dir, "a", body)
		catalog, err := scanner.Scan(t.Context(), dir, nil)
		require.NoError(t, err)
		require.NotContains(t, catalog.Files, "credentials.txt")
		_, found := catalog.Files["a"]
		require.Equal(t, body == "public", found)
	}
	require.Len(t, scanner.decisions, 2)
	catalog, err := scanner.Scan(t.Context(), dir, []string{})
	require.NoError(t, err)
	require.Empty(t, catalog.Files)
}

// One typical 4 MiB project. Unique file bodies prevent accidental deduplication.
func BenchmarkProjectCatalog(b *testing.B) {
	dir := b.TempDir()
	for i := 0; i < 512; i++ {
		buf := fmt.Sprintf("// file %d\n", i) + strings.Repeat("const ok = true\n", 512)
		require.NoError(b, os.WriteFile(filepath.Join(dir, fmt.Sprintf("file%d.js", i)), []byte(buf), 0600))
	}
	for _, warm := range []bool{false, true} {
		b.Run(fmt.Sprintf("warm=%t", warm), func(b *testing.B) {
			scanner := new(Scanner)
			if warm {
				_, err := scanner.Scan(b.Context(), dir, nil)
				require.NoError(b, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if !warm {
					scanner = new(Scanner)
				}
				catalog, err := scanner.Scan(b.Context(), dir, nil)
				require.NoError(b, err)
				require.Len(b, catalog.Files, 512)
			}
		})
	}
}
