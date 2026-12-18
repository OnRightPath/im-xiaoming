// Package projectbroker contains the host-side snapshot and reviewed patch boundary.
package projectbroker

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// File identifies file contents and permissions at a point in time.
type File struct {
	Hash [32]byte
	Mode fs.FileMode
}

type Manifest map[string]File

// Capture records regular files without following symlinks. It rejects special
// files so a caller cannot accidentally approve changes it cannot represent.
func Capture(dir string) (Manifest, error) {
	root, err := openProject(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(Manifest)
	err = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		f, err := root.read(name)
		if err != nil {
			return err
		}
		if f == nil {
			return fs.ErrNotExist
		}
		files[name] = fingerprint(*f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

type Change struct {
	Path     string
	Before   *File
	After    *File
	Conflict bool
}

// Compare lists candidate changes and reports when the host differs from the
// baseline for a changed path. It never modifies either workspace.
func Compare(base, candidate, host Manifest) ([]Change, error) {
	keys := make(map[string]struct{}, len(base)+len(candidate))
	for path := range base {
		keys[path] = struct{}{}
	}
	for path := range candidate {
		keys[path] = struct{}{}
	}
	paths := make([]string, 0, len(keys))
	for path := range keys {
		if !validPath(path) {
			return nil, fmt.Errorf("invalid path %q", path)
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	changes := make([]Change, 0)
	for _, path := range paths {
		before, hasBefore := base[path]
		after, hasAfter := candidate[path]
		current, hasCurrent := host[path]
		if hasBefore == hasAfter && (!hasBefore || before == after) {
			continue
		}
		c := Change{Path: path, Conflict: hasBefore != hasCurrent || (hasBefore && before != current)}
		if hasBefore {
			c.Before = &before
		}
		if hasAfter {
			c.After = &after
		}
		changes = append(changes, c)
	}
	return changes, nil
}

func validPath(path string) bool {
	return path != "" && !strings.Contains(path, "\\") && fs.ValidPath(path) && path != "." && !strings.ContainsRune(path, 0)
}

var ErrConflict = errors.New("workspace changed since snapshot")

// CheckConflicts prevents a caller from accepting a review containing conflicts.
// Applying changes still requires rechecking under the caller's write lock.
func CheckConflicts(changes []Change) error {
	for _, change := range changes {
		if change.Conflict {
			return fmt.Errorf("%w: %s", ErrConflict, change.Path)
		}
	}
	return nil
}
