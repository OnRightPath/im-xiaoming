package preview_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/preview"
)

func TestIsBinaryContent(t *testing.T) {
	require.False(t, preview.IsBinaryContent([]byte("Hello 世界\nLine 2\tOK")))
	require.False(t, preview.IsBinaryContent([]byte("")))
	require.True(t, preview.IsBinaryContent([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}))
	require.True(t, preview.IsBinaryContent([]byte("abc\x00def")))
}

func TestInspectArchiveRoot_ZipAndTarGz(t *testing.T) {
	dir := t.TempDir()

	// Create ZIP
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, err := zw.Create("docs/readme.txt")
	require.NoError(t, err)
	_, err = f.Write([]byte("hello zip"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.zip"), zipBuf.Bytes(), 0o644))

	zipList, err := preview.InspectArchiveRoot(dir, "sample.zip")
	require.NoError(t, err)
	require.Equal(t, "zip", zipList.Format)
	require.Equal(t, 1, zipList.Total)
	require.Len(t, zipList.Entries, 1)
	require.Equal(t, "docs/readme.txt", zipList.Entries[0].Name)
	require.Equal(t, int64(9), zipList.Entries[0].Size)

	// Create TAR.GZ
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(gw)
	payload := []byte("hello tar")
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "a/b.txt", Mode: 0o644, Size: int64(len(payload))}))
	_, err = tw.Write(payload)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.tar.gz"), gzBuf.Bytes(), 0o644))

	tarList, err := preview.InspectArchiveRoot(dir, "sample.tar.gz")
	require.NoError(t, err)
	require.Equal(t, "tar.gz", tarList.Format)
	require.Equal(t, 1, tarList.Total)
	require.Equal(t, "a/b.txt", tarList.Entries[0].Name)

	// Reject non-regular files (FIFO) without blocking.
	fifoPath := filepath.Join(dir, "pipe.zip")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o600))
	_, err = preview.InspectArchiveRoot(dir, "pipe.zip")
	require.Error(t, err)
}

func TestConverter_RenderPDFRoot(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	conv := preview.NewConverter(cacheDir)
	if !conv.Available() {
		t.Skip("LibreOffice not installed")
	}

	wsDir := t.TempDir()
	rtfPath := filepath.Join(wsDir, "hello.rtf")
	rtfContent := `{\rtf1\ansi{\fonttbl\f0\fswiss Helvetica;}\f0\pard Hello im 小明 Preview!\par}`
	require.NoError(t, os.WriteFile(rtfPath, []byte(rtfContent), 0o644))
	info, err := os.Stat(rtfPath)
	require.NoError(t, err)

	pdfPath, err := conv.RenderPDFRoot(context.Background(), wsDir, "hello.rtf", info.ModTime(), info.Size())
	require.NoError(t, err)
	rawPDF, err := os.ReadFile(pdfPath)
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(rawPDF, []byte("%PDF-")), "expected valid PDF header")

	// Second call hits cache cleanly
	pdfPath2, err := conv.RenderPDFRoot(context.Background(), wsDir, "hello.rtf", info.ModTime(), info.Size())
	require.NoError(t, err)
	require.Equal(t, pdfPath, pdfPath2)
}
