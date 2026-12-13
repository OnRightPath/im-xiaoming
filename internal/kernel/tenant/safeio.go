package tenant

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	ErrNotRegularFile = errors.New("target is not a regular file")
	ErrFileTooLarge   = errors.New("file exceeds size limit")
)

// ReadRegularFileInRoot safely reads relPath inside rootDir using Go 1.25 os.OpenRoot.
// Opening with O_NONBLOCK and verifying f.Stat().Mode().IsRegular() eliminates both
// symlink-escape TOCTOU and named-pipe (FIFO) blocking DoS.
func ReadRegularFileInRoot(rootDir, relPath string, maxBytes int64) ([]byte, int64, error) {
	rel, err := sanitizeRelPath(relPath)
	if err != nil {
		return nil, 0, err
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	return ReadRegularFileFromRoot(root, rel, maxBytes)
}

// ReadRegularFileFromRoot reads relPath from an already-opened *os.Root with FIFO and size guards.
func ReadRegularFileFromRoot(root *os.Root, relPath string, maxBytes int64) ([]byte, int64, error) {
	if root == nil {
		return nil, 0, ErrPathEscape
	}
	rel, err := sanitizeRelPath(relPath)
	if err != nil {
		return nil, 0, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, ErrNotRegularFile
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, info.Size(), fmt.Errorf("%w (%d > %d bytes)", ErrFileTooLarge, info.Size(), maxBytes)
	}
	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes+1)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, 0, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, int64(len(data)), fmt.Errorf("%w (> %d bytes)", ErrFileTooLarge, maxBytes)
	}
	return data, int64(len(data)), nil
}

// WriteFileInRoot atomically writes relPath strictly inside rootDir using os.OpenRoot.
// Using atomic rename avoids blocking if a tenant previously created a FIFO at relPath.
func WriteFileInRoot(rootDir, relPath string, data []byte, perm os.FileMode) error {
	return AtomicWriteFileInRoot(rootDir, relPath, data, perm)
}

// AtomicWriteFileInRoot writes data to a temporary sibling file inside rootDir and atomically
// renames it onto relPath, preserving kernel-level root containment throughout.
func AtomicWriteFileInRoot(rootDir, relPath string, data []byte, perm os.FileMode) error {
	_, err := AtomicWriteReaderInRoot(rootDir, relPath, bytes.NewReader(data), 0, perm)
	return err
}

// AtomicWriteReaderInRoot streams up to maxBytes from r into a temporary sibling file inside
// rootDir and atomically renames it onto relPath, preserving kernel-level root containment.
func AtomicWriteReaderInRoot(rootDir, relPath string, r io.Reader, maxBytes int64, perm os.FileMode) (int64, error) {
	rel, err := sanitizeRelPath(relPath)
	if err != nil || rel == "." {
		return 0, ErrPathEscape
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return 0, err
	}
	defer root.Close()

	parent := filepath.Dir(rel)
	if parent != "." && parent != "" {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return 0, err
		}
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return 0, err
	}
	// Keep temp filename short and fixed-length so valid long target filenames (up to NAME_MAX) never fail with ENAMETOOLONG.
	tmpName := ".cb-tmp-" + hex.EncodeToString(rnd[:])
	tmpRel := tmpName
	if parent != "." && parent != "" {
		tmpRel = filepath.Join(parent, tmpName)
	}

	f, err := root.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return 0, err
	}
	src := r
	if maxBytes > 0 {
		src = io.LimitReader(r, maxBytes+1)
	}
	written, err := io.Copy(f, src)
	if err != nil {
		_ = f.Close()
		_ = root.Remove(tmpRel)
		return 0, err
	}
	if maxBytes > 0 && written > maxBytes {
		_ = f.Close()
		_ = root.Remove(tmpRel)
		return written, fmt.Errorf("%w (> %d bytes)", ErrFileTooLarge, maxBytes)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpRel)
		return 0, err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpRel)
		return 0, err
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		_ = root.Remove(tmpRel)
		return 0, err
	}
	return written, nil
}

func sanitizeRelPath(relPath string) (string, error) {
	if strings.ContainsRune(relPath, 0) {
		return "", ErrPathEscape
	}
	clean := filepath.Clean(relPath)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", ErrPathEscape
	}
	return clean, nil
}
