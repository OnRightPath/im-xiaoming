// Package preview provides safe, cached Office-to-PDF rendering via headless
// LibreOffice and bounded read-only archive inspection for the universal file viewer.
package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/tenant"
)

const (
	maxPreviewSourceBytes       = 32 * 1024 * 1024  // 32 MiB source cap for Office conversion
	maxPreviewPDFBytes          = 64 * 1024 * 1024  // 64 MiB generated PDF output cap
	maxConverterOutputBytes     = 64 * 1024         // 64 KiB cap for converter stdout/stderr diagnostics
	maxArchiveInspectBytes      = 64 * 1024 * 1024  // 64 MiB cap for sequential tar/tar.gz inspection
	maxZipInspectBytes          = 1 << 30           // 1 GiB cap for random-access ZIP central directory inspection
	maxArchiveDecompressedBytes = 256 * 1024 * 1024 // 256 MiB cap for decompressed tar.gz stream
	maxArchiveEntries           = 2000
	convertTimeout              = 45 * time.Second
	converterWaitDelay          = 2 * time.Second
	maxCacheEntries             = 120
	pruneCacheTarget            = 80
)

var (
	ErrConverterUnavailable  = errors.New("document preview converter (LibreOffice) is not installed")
	ErrUnsupportedFormat     = errors.New("unsupported preview format")
	ErrPreviewOutputTooLarge = errors.New("generated preview pdf exceeds size limit")
)

type inflightCall struct {
	done chan struct{}
	path string
	err  error
}

// Converter manages cached LibreOffice PDF rendering with singleflight deduplication.
type Converter struct {
	sofficePath string
	cacheDir    string
	timeout     time.Duration
	waitDelay   time.Duration
	maxPDFBytes int64

	mu       sync.Mutex
	inflight map[string]*inflightCall
	sem      chan struct{}
	pruning  atomic.Bool
}

// NewConverter creates a Converter using cacheDir for converted PDF previews.
func NewConverter(cacheDir string) *Converter {
	bin := ""
	for _, cand := range []string{"soffice", "libreoffice"} {
		if p, err := exec.LookPath(cand); err == nil && p != "" {
			bin = p
			break
		}
	}
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	return &Converter{
		sofficePath: bin,
		cacheDir:    cacheDir,
		inflight:    make(map[string]*inflightCall),
		sem:         make(chan struct{}, 2),
	}
}

// Available reports whether headless LibreOffice is installed on this host.
func (c *Converter) Available() bool {
	return c != nil && c.sofficePath != ""
}

// CanConvertToPDF reports whether path has an Office/rich-doc extension supported by LibreOffice.
func CanConvertToPDF(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".doc", ".docx", ".odt", ".rtf", ".wps",
		".ppt", ".pptx", ".odp",
		".xls", ".xlsx", ".ods":
		return true
	default:
		return false
	}
}

// IsOfficeDocExt reports whether path is an Office document/presentation that relies on PDF conversion.
func IsOfficeDocExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".doc", ".odt", ".rtf", ".wps", ".ppt", ".pptx", ".odp":
		return true
	default:
		return false
	}
}

// IsSpreadsheetExt reports whether path is a spreadsheet or tabular delimited file.
func IsSpreadsheetExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx", ".xls", ".ods", ".csv", ".tsv":
		return true
	default:
		return false
	}
}

// IsArchiveExt reports whether path is a supported archive format for read-only listing.
func IsArchiveExt(path string) bool {
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".tar.gz") {
		return true
	}
	switch filepath.Ext(lower) {
	case ".zip", ".tar", ".tgz":
		return true
	default:
		return false
	}
}

// IsBinaryContent inspects a prefix of raw bytes and reports whether the payload appears binary.
func IsBinaryContent(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	// Trim up to 3 trailing bytes in case the 8KB slice cut a multi-byte UTF-8 rune.
	check := sample
	for i := 0; i < 3 && len(check) > 0 && !utf8.Valid(check); i++ {
		check = check[:len(check)-1]
	}
	if utf8.Valid(check) {
		return false
	}
	nonText := 0
	for _, b := range sample {
		if b < 0x09 || (b > 0x0d && b < 0x20) || b == 0x7f {
			nonText++
		}
	}
	return nonText*100 > len(sample)*15
}

// RenderPDFRoot safely converts a workspace file inside safeRoot to a cached PDF and returns the PDF file path.
func (c *Converter) RenderPDFRoot(ctx context.Context, safeRoot, relInside string, modTime time.Time, size int64) (string, error) {
	if !c.Available() {
		return "", ErrConverterUnavailable
	}
	if !CanConvertToPDF(relInside) {
		return "", ErrUnsupportedFormat
	}
	if size > maxPreviewSourceBytes {
		return "", fmt.Errorf("file exceeds %d MB preview conversion limit", maxPreviewSourceBytes/(1024*1024))
	}
	if c.cacheDir == "" {
		return "", errors.New("preview cache directory unavailable")
	}

	key := cacheKey(safeRoot, relInside, modTime, size)
	cachedPDF := filepath.Join(c.cacheDir, key+".pdf")
	if st, err := os.Stat(cachedPDF); err == nil && !st.IsDir() && st.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(cachedPDF, now, now)
		return cachedPDF, nil
	}

	c.mu.Lock()
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return "", err
	}
	call := &inflightCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	go c.runRenderPDF(context.WithoutCancel(ctx), key, call, safeRoot, relInside, cachedPDF)

	select {
	case <-call.done:
		return call.path, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Converter) runRenderPDF(baseCtx context.Context, key string, call *inflightCall, safeRoot, relInside, cachedPDF string) {
	defer func() {
		c.mu.Lock()
		delete(c.inflight, key)
		c.mu.Unlock()
		close(call.done)
	}()

	timeout := c.timeout
	if timeout <= 0 {
		timeout = convertTimeout
	}
	semCtx, semCancel := context.WithTimeout(baseCtx, timeout)
	defer semCancel()

	// Acquire conversion concurrency slot.
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-semCtx.Done():
		call.err = semCtx.Err()
		return
	}

	// Double-check cache after acquiring semaphore.
	if st, err := os.Stat(cachedPDF); err == nil && !st.IsDir() && st.Size() > 0 {
		call.path = cachedPDF
		return
	}

	raw, _, err := tenant.ReadRegularFileInRoot(safeRoot, relInside, maxPreviewSourceBytes)
	if err != nil {
		call.err = err
		return
	}

	pdfBytes, err := c.convertBytesToPDF(baseCtx, filepath.Ext(relInside), raw)
	if err != nil {
		call.err = err
		return
	}

	if err := os.MkdirAll(c.cacheDir, 0o755); err != nil {
		call.err = err
		return
	}
	tmp, err := os.CreateTemp(c.cacheDir, ".preview-*.pdf.tmp")
	if err != nil {
		call.err = err
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(pdfBytes); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		call.err = err
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		call.err = err
		return
	}
	if err := os.Rename(tmpName, cachedPDF); err != nil {
		_ = os.Remove(tmpName)
		call.err = err
		return
	}

	if c.pruning.CompareAndSwap(false, true) {
		go func() {
			defer c.pruning.Store(false)
			c.pruneCache()
		}()
	}
	call.path = cachedPDF
}

type cappedOutputBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *cappedOutputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rem := b.limit - len(b.buf); rem > 0 {
		if len(p) <= rem {
			b.buf = append(b.buf, p...)
		} else {
			b.buf = append(b.buf, p[:rem]...)
		}
	}
	return len(p), nil
}

func (b *cappedOutputBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func readBoundedPDF(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, os.ErrNotExist
	}
	if st.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes > %d bytes", ErrPreviewOutputTooLarge, st.Size(), maxBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%w: > %d bytes", ErrPreviewOutputTooLarge, maxBytes)
	}
	return b, nil
}

func (c *Converter) convertBytesToPDF(ctx context.Context, ext string, raw []byte) ([]byte, error) {
	workDir, err := os.MkdirTemp("", "cb-preview-work-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	profileDir := filepath.Join(workDir, "lo-profile")
	outDir := filepath.Join(workDir, "out")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, err
	}

	cleanExt := strings.ToLower(strings.TrimSpace(ext))
	if cleanExt == "" {
		cleanExt = ".bin"
	}
	inputPath := filepath.Join(workDir, "source"+cleanExt)
	if err := os.WriteFile(inputPath, raw, 0o600); err != nil {
		return nil, err
	}

	timeout := c.timeout
	if timeout <= 0 {
		timeout = convertTimeout
	}
	waitDelay := c.waitDelay
	if waitDelay <= 0 {
		waitDelay = converterWaitDelay
	}
	maxPDF := c.maxPDFBytes
	if maxPDF <= 0 {
		maxPDF = maxPreviewPDFBytes
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	profileURL := (&url.URL{Scheme: "file", Path: profileDir}).String()
	cmd := exec.CommandContext(
		runCtx,
		c.sofficePath,
		"--headless",
		"--nologo",
		"--nodefault",
		"--nofirststartwizard",
		"--norestore",
		"-env:UserInstallation="+profileURL,
		"--convert-to", "pdf",
		"--outdir", outDir,
		inputPath,
	)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = waitDelay

	stderr := &cappedOutputBuffer{limit: maxConverterOutputBytes}
	cmd.Stderr = stderr
	cmd.Stdout = stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			if len(msg) > 280 {
				msg = msg[:280]
			}
			return nil, fmt.Errorf("libreoffice convert failed: %w (%s)", err, msg)
		}
		return nil, fmt.Errorf("libreoffice convert failed: %w", err)
	}

	outPDF := filepath.Join(outDir, "source.pdf")
	pdfBytes, err := readBoundedPDF(outPDF, maxPDF)
	if errors.Is(err, ErrPreviewOutputTooLarge) {
		return nil, err
	}
	if err != nil || len(pdfBytes) == 0 {
		// Fallback: locate any .pdf produced in outDir
		if entries, rErr := os.ReadDir(outDir); rErr == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".pdf") {
					b, readErr := readBoundedPDF(filepath.Join(outDir, e.Name()), maxPDF)
					if errors.Is(readErr, ErrPreviewOutputTooLarge) {
						return nil, readErr
					}
					if readErr == nil && len(b) > 0 {
						return b, nil
					}
				}
			}
		}
		return nil, fmt.Errorf("libreoffice produced no pdf output")
	}
	return pdfBytes, nil
}

func (c *Converter) pruneCache() {
	entries, err := os.ReadDir(c.cacheDir)
	if err != nil || len(entries) <= maxCacheEntries {
		return
	}
	type item struct {
		path string
		mod  time.Time
	}
	var files []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pdf") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, item{path: filepath.Join(c.cacheDir, e.Name()), mod: info.ModTime()})
		}
	}
	if len(files) <= maxCacheEntries {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	toRemove := len(files) - pruneCacheTarget
	for i := 0; i < toRemove && i < len(files); i++ {
		_ = os.Remove(files[i].path)
	}
}

func cacheKey(safeRoot, relInside string, modTime time.Time, size int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v1\x00%s\x00%s\x00%d\x00%d", safeRoot, relInside, modTime.UnixNano(), size)
	return hex.EncodeToString(h.Sum(nil))
}

// ArchiveEntry describes one item inside a ZIP or TAR archive.
type ArchiveEntry struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	IsDir   bool   `json:"isDir"`
	ModTime string `json:"modTime,omitempty"`
}

// ArchiveListing summarizes a read-only archive inspection.
type ArchiveListing struct {
	Format    string         `json:"format"`
	Total     int            `json:"total"`
	Truncated bool           `json:"truncated,omitempty"`
	Entries   []ArchiveEntry `json:"entries"`
}

// InspectArchiveRoot safely lists entries inside a ZIP/TAR/TGZ archive without extracting to disk.
func InspectArchiveRoot(safeRoot, relInside string) (*ArchiveListing, error) {
	root, err := os.OpenRoot(safeRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.OpenFile(relInside, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}

	lower := strings.ToLower(relInside)
	if strings.HasSuffix(lower, ".zip") {
		if info.Size() > maxZipInspectBytes {
			return nil, fmt.Errorf("archive exceeds %d MB inspect limit", maxZipInspectBytes/(1024*1024))
		}
		return inspectZipReader(io.NewSectionReader(f, 0, info.Size()), info.Size())
	}
	if info.Size() > maxArchiveInspectBytes {
		return nil, fmt.Errorf("archive exceeds %d MB inspect limit", maxArchiveInspectBytes/(1024*1024))
	}
	limited := io.LimitReader(f, maxArchiveInspectBytes)
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return inspectTarGzReader(limited)
	}
	if strings.HasSuffix(lower, ".tar") {
		return inspectTar(limited, "tar")
	}
	return nil, ErrUnsupportedFormat
}

func inspectZipReader(r io.ReaderAt, size int64) (*ArchiveListing, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	out := &ArchiveListing{
		Format:  "zip",
		Total:   len(zr.File),
		Entries: make([]ArchiveEntry, 0, min(len(zr.File), maxArchiveEntries)),
	}
	for i, f := range zr.File {
		if i >= maxArchiveEntries {
			out.Truncated = true
			break
		}
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/")
		mod := ""
		if !f.Modified.IsZero() {
			mod = f.Modified.UTC().Format(time.RFC3339)
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Name:    f.Name,
			Size:    int64(f.UncompressedSize64),
			IsDir:   isDir,
			ModTime: mod,
		})
	}
	return out, nil
}

func inspectTarGzReader(r io.Reader) (*ArchiveListing, error) {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	return inspectTar(io.LimitReader(gr, maxArchiveDecompressedBytes), "tar.gz")
}

func inspectTar(r io.Reader, format string) (*ArchiveListing, error) {
	tr := tar.NewReader(r)
	out := &ArchiveListing{
		Format:  format,
		Entries: []ArchiveEntry{},
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(out.Entries) >= maxArchiveEntries {
			out.Truncated = true
			break
		}
		out.Total++
		isDir := hdr.Typeflag == tar.TypeDir || strings.HasSuffix(hdr.Name, "/")
		mod := ""
		if !hdr.ModTime.IsZero() {
			mod = hdr.ModTime.UTC().Format(time.RFC3339)
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Name:    hdr.Name,
			Size:    hdr.Size,
			IsDir:   isDir,
			ModTime: mod,
		})
	}
	return out, nil
}
