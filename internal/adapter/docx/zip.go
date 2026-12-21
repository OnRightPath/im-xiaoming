package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"im-xiaoming/internal/kernel/tenant"
)

var errArchiveTooLarge = fmt.Errorf("%w: compressed archive exceeds size limit", ErrNotDocx)

type boundedBufferWriter struct {
	buf   *bytes.Buffer
	limit int64
}

func (w *boundedBufferWriter) Write(p []byte) (int, error) {
	if int64(w.buf.Len())+int64(len(p)) > w.limit {
		return 0, errArchiveTooLarge
	}
	return w.buf.Write(p)
}

func readBoundedFile(path string) ([]byte, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, _, err := tenant.ReadRegularFileInRoot(filepath.Dir(abs), filepath.Base(abs), maxDocxArchiveBytes)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func readZipEntry(rawZip []byte, entryName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotDocx, err)
	}
	if len(zr.File) > maxDocxEntries {
		return nil, fmt.Errorf("%w: archive exceeds max entry count", ErrNotDocx)
	}
	for _, f := range zr.File {
		if f.Name == entryName {
			rc, openErr := f.Open()
			if openErr != nil {
				return nil, openErr
			}
			defer rc.Close()
			data, readErr := io.ReadAll(io.LimitReader(rc, maxDocxEntryBytes+1))
			if readErr != nil {
				return nil, readErr
			}
			if int64(len(data)) > maxDocxEntryBytes {
				return nil, fmt.Errorf("%w: decompressed entry exceeds size limit", ErrNotDocx)
			}
			return data, nil
		}
	}
	return nil, ErrNotDocx
}

func validateDocumentXML(docXML []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(docXML))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("%w: invalid document XML: %v", ErrInvalidOperation, err)
		}
	}
}

func replaceZipEntry(rawZip []byte, entryName string, newContent []byte) ([]byte, error) {
	return replaceZipEntryWithLimits(rawZip, entryName, newContent, maxDocxEntryBytes, maxDocxTotalBytes, maxDocxArchiveBytes)
}

func replaceZipEntryWithLimits(rawZip []byte, entryName string, newContent []byte, maxEntry, maxTotal, maxArchive int64) ([]byte, error) {
	if int64(len(newContent)) > maxEntry {
		return nil, fmt.Errorf("%w: decompressed entry exceeds size limit", ErrNotDocx)
	}
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > maxDocxEntries {
		return nil, fmt.Errorf("%w: archive exceeds max entry count", ErrNotDocx)
	}
	var out bytes.Buffer
	bw := &boundedBufferWriter{buf: &out, limit: maxArchive}
	zw := zip.NewWriter(bw)
	replaced := false
	var totalBytes int64

	for _, f := range zr.File {
		hdr := f.FileHeader
		hdr.Method = zip.Deflate
		w, createErr := zw.CreateHeader(&hdr)
		if createErr != nil {
			_ = zw.Close()
			return nil, createErr
		}
		if f.Name == entryName {
			totalBytes += int64(len(newContent))
			if totalBytes > maxTotal {
				_ = zw.Close()
				return nil, fmt.Errorf("%w: cumulative decompressed size exceeds limit", ErrNotDocx)
			}
			if _, wErr := w.Write(newContent); wErr != nil {
				_ = zw.Close()
				return nil, wErr
			}
			replaced = true
			continue
		}
		rc, openErr := f.Open()
		if openErr != nil {
			_ = zw.Close()
			return nil, openErr
		}
		remaining := maxTotal - totalBytes
		entryLimit := maxEntry
		if remaining < entryLimit {
			entryLimit = remaining
		}
		n, copyErr := io.Copy(w, io.LimitReader(rc, entryLimit+1))
		_ = rc.Close()
		if copyErr != nil {
			_ = zw.Close()
			return nil, copyErr
		}
		if n > entryLimit {
			_ = zw.Close()
			return nil, fmt.Errorf("%w: decompressed size exceeds limit", ErrNotDocx)
		}
		totalBytes += n
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	if !replaced {
		return nil, ErrNotDocx
	}
	if int64(out.Len()) > maxArchive {
		return nil, errArchiveTooLarge
	}
	return out.Bytes(), nil
}

func atomicWriteFile(targetPath string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(targetPath); err == nil {
		mode = st.Mode()
	}
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".im-xiaoming-docx-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
