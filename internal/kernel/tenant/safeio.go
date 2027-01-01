package tenant

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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
	ErrFileChanged    = errors.New("file changed since it was opened")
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
	return atomicWrite(rootDir, relPath, r, maxBytes, perm, nil)
}

func isLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.EXDEV) ||
		errors.Is(err, syscall.ENOSYS)
}

// AtomicCreateUniqueReaderInRoot streams up to maxBytes from r into a temporary sibling file
// inside rootDir and links it to initialRelPath or the first unused sibling leaf returned by
// nextFilename, never overwriting an existing file.
func AtomicCreateUniqueReaderInRoot(
	rootDir, initialRelPath string,
	r io.Reader,
	maxBytes int64,
	perm os.FileMode,
	nextFilename func(attempt int) string,
) (string, int64, error) {
	rel, err := sanitizeRelPath(initialRelPath)
	if err != nil || rel == "." {
		return "", 0, ErrPathEscape
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", 0, err
	}
	defer root.Close()

	parent := filepath.Dir(rel)
	if parent != "." && parent != "" {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return "", 0, err
		}
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", 0, err
	}
	tmpName := ".cb-tmp-" + hex.EncodeToString(rnd[:])
	tmpRel := tmpName
	if parent != "." && parent != "" {
		tmpRel = filepath.Join(parent, tmpName)
	}

	f, err := root.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return "", 0, err
	}
	defer root.Remove(tmpRel)

	src := r
	if maxBytes > 0 {
		src = io.LimitReader(r, maxBytes+1)
	}
	written, err := io.Copy(f, src)
	if err != nil {
		_ = f.Close()
		return "", 0, err
	}
	if maxBytes > 0 && written > maxBytes {
		_ = f.Close()
		return "", written, fmt.Errorf("%w (> %d bytes)", ErrFileTooLarge, maxBytes)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}

	const maxAttempts = 32
	for attempt := 0; attempt < maxAttempts; attempt++ {
		cand := rel
		if attempt > 0 {
			if nextFilename == nil {
				return "", 0, os.ErrExist
			}
			leaf := strings.TrimSpace(nextFilename(attempt))
			if leaf == "" || leaf == "." || leaf == ".." || strings.ContainsAny(leaf, `/\`) || strings.ContainsRune(leaf, 0) {
				return "", 0, ErrPathEscape
			}
			if parent != "." && parent != "" {
				cand = filepath.Join(parent, leaf)
			} else {
				cand = leaf
			}
		}
		if err := root.Link(tmpRel, cand); err == nil {
			return cand, written, nil
		} else if errors.Is(err, os.ErrExist) {
			continue
		} else if isLinkUnsupported(err) {
			if _, statErr := root.Lstat(cand); statErr == nil {
				continue
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return "", 0, statErr
			}
			if rErr := root.Rename(tmpRel, cand); rErr != nil {
				return "", 0, rErr
			}
			return cand, written, nil
		} else {
			return "", 0, err
		}
	}
	return "", 0, os.ErrExist
}

func FileVersion(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func SaveVersionInRoot(rootDir, relPath string, data []byte, version string) error {
	perm := os.FileMode(0o600)
	if version == "" {
		perm = 0o644
	}
	_, err := atomicWrite(rootDir, relPath, bytes.NewReader(data), 0, perm, &version)
	return err
}

func checkVersion(root *os.Root, rel, version string) (os.FileMode, error) {
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return 0, ErrFileChanged
	}
	current, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer current.Close()
	actual, err := current.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return 0, ErrFileChanged
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, current); err != nil {
		return 0, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != version {
		return 0, ErrFileChanged
	}
	return actual.Mode().Perm(), nil
}

func atomicWrite(rootDir, relPath string, r io.Reader, maxBytes int64, perm os.FileMode, version *string) (int64, error) {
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
	if version != nil && *version != "" {
		mode, err := checkVersion(root, rel, *version)
		if err == nil {
			err = f.Chmod(mode)
		}
		if err != nil {
			_ = f.Close()
			_ = root.Remove(tmpRel)
			return 0, err
		}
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
	if version != nil && *version == "" {
		defer root.Remove(tmpRel)
		if err := root.Link(tmpRel, rel); err != nil {
			if errors.Is(err, os.ErrExist) {
				return 0, ErrFileChanged
			}
			return 0, err
		}
		return written, nil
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
