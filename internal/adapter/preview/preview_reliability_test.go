package preview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func writeFakeSofficeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-soffice.sh")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return p
}

// [T-23] Converter must bound diagnostics, kill process groups on timeout with finite WaitDelay,
// release semaphore slots, and reject oversized generated PDFs before caching.
func TestConverter_BoundsDiagnosticsTimeoutAndPDFSize(t *testing.T) {
	t.Run("excessive diagnostics stay bounded", func(t *testing.T) {
		script := writeFakeSofficeScript(t, `
i=0
while [ $i -lt 500 ]; do
  printf 'NOISY_LOG_LINE_0123456789_0123456789_0123456789_0123456789\n' >&2
  i=$((i + 1))
done
exit 1
`)
		wsDir := t.TempDir()
		docPath := filepath.Join(wsDir, "sample.docx")
		require.NoError(t, os.WriteFile(docPath, []byte("fake-docx"), 0o644))
		info, err := os.Stat(docPath)
		require.NoError(t, err)

		conv := &Converter{
			sofficePath: script,
			cacheDir:    t.TempDir(),
			timeout:     5 * time.Second,
			waitDelay:   500 * time.Millisecond,
			inflight:    make(map[string]*inflightCall),
			sem:         make(chan struct{}, 2),
		}
		_, err = conv.RenderPDFRoot(context.Background(), wsDir, "sample.docx", info.ModTime(), info.Size())
		require.Error(t, err)
		require.LessOrEqual(t, len(err.Error()), 400)
		require.Equal(t, 0, len(conv.sem), "semaphore slot must be released on failure")
	})

	t.Run("timeout kills process group and WaitDelay bounds leaked pipe child", func(t *testing.T) {
		script := writeFakeSofficeScript(t, `
# Spawn a grandchild that inherits stdout/stderr and sleeps long past timeout.
(sleep 30) &
sleep 30
`)
		wsDir := t.TempDir()
		docPath := filepath.Join(wsDir, "hang.docx")
		require.NoError(t, os.WriteFile(docPath, []byte("fake-docx"), 0o644))
		info, err := os.Stat(docPath)
		require.NoError(t, err)

		conv := &Converter{
			sofficePath: script,
			cacheDir:    t.TempDir(),
			timeout:     150 * time.Millisecond,
			waitDelay:   250 * time.Millisecond,
			inflight:    make(map[string]*inflightCall),
			sem:         make(chan struct{}, 2),
		}
		start := time.Now()
		_, err = conv.RenderPDFRoot(context.Background(), wsDir, "hang.docx", info.ModTime(), info.Size())
		elapsed := time.Since(start)
		require.Error(t, err)
		require.Less(t, elapsed, 3*time.Second, "conversion must respect timeout + WaitDelay even with child holding pipes")
		require.Equal(t, 0, len(conv.sem), "semaphore slot must be released after timeout")
	})

	t.Run("oversized generated PDF is rejected before caching", func(t *testing.T) {
		script := writeFakeSofficeScript(t, `
outdir=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--outdir" ]; then
    outdir="$2"
    shift 2
    continue
  fi
  shift
done
dd if=/dev/zero bs=1024 count=16 2>/dev/null | tr '\0' 'A' > "$outdir/source.pdf"
`)
		wsDir := t.TempDir()
		cacheDir := t.TempDir()
		docPath := filepath.Join(wsDir, "big.docx")
		require.NoError(t, os.WriteFile(docPath, []byte("fake-docx"), 0o644))
		info, err := os.Stat(docPath)
		require.NoError(t, err)

		conv := &Converter{
			sofficePath: script,
			cacheDir:    cacheDir,
			timeout:     5 * time.Second,
			waitDelay:   500 * time.Millisecond,
			maxPDFBytes: 4096, // 4 KiB cap; fake converter writes 16 KiB
			inflight:    make(map[string]*inflightCall),
			sem:         make(chan struct{}, 2),
		}
		_, err = conv.RenderPDFRoot(context.Background(), wsDir, "big.docx", info.ModTime(), info.Size())
		require.Error(t, err)
		require.ErrorIs(t, err, ErrPreviewOutputTooLarge)
		require.Equal(t, 0, len(conv.sem))

		entries, readErr := os.ReadDir(cacheDir)
		require.NoError(t, readErr)
		for _, e := range entries {
			require.False(t, strings.HasSuffix(e.Name(), ".pdf"), "oversized PDF must not be cached")
		}
	})
}
