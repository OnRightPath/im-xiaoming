package projectbroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/pkg/sensitive"
)

var (
	sensitiveName = regexp.MustCompile(`(?i)(^|[._-])(env|secret[s]?|credential[s]?|password[s]?|passwd|token[s]?|private|id_rsa|id_ed25519|auth|key[s]?|keystore|pem|p12|pfx|jks|kubeconfig|netrc|npmrc|db|sqlite[0-9]*|log|bak)([._-]|$)`)
	credential    = regexp.MustCompile(`(?i)(-----BEGIN [A-Z0-9 ]*PRIVATE KEY|(?:password|passwd|api[_-]?key|secret|token|authorization)["']?\s*[:=]\s*["']?[^\s"']{4,}|://[^\s/:]+:[^\s/@]+@)`)
)

func allowed(name string) bool {
	if !validPath(name) || len(name) > 1024 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || sensitiveName.MatchString(part) || strings.TrimSpace(part) != part {
			return false
		}
		switch strings.ToLower(part) {
		case "node_modules", "vendor", "__pycache__", "uploads", "target", "dist", "build":
			return false
		}
	}
	return len(sensitive.DetectDeterministic(name)) == 0
}

func safeText(text string) bool {
	return len(text) <= runner.MaxFile && utf8.ValidString(text) && !strings.ContainsRune(text, 0) && !credential.MatchString(text) && len(sensitive.DetectDeterministic(text)) == 0
}

// Scanner caches only deterministic content decisions. Its lifetime is the
// running binary's rule set. Paths, permissions and bytes are checked on every scan.
type Scanner struct {
	mu        sync.Mutex
	decisions map[[32]byte]bool
}

func (s *Scanner) safe(hash [32]byte, text string) bool {
	s.mu.Lock()
	safe, found := s.decisions[hash]
	s.mu.Unlock()
	if found {
		return safe
	}
	safe = safeText(text)
	s.mu.Lock()
	if s.decisions == nil || len(s.decisions) >= 2*runner.MaxFiles {
		s.decisions = make(map[[32]byte]bool)
	}
	s.decisions[hash] = safe
	s.mu.Unlock()
	return safe
}

// Catalog holds hashes, never file bodies, while the approval is on screen.
type Catalog struct {
	Root    Identity
	Files   Manifest
	Omitted int
}

type Snapshot struct {
	Root  Identity
	Files map[string]runner.File
}

// A nil list denotes a non-Git project. Never expand an empty Git index.
func (s *Scanner) Scan(ctx context.Context, dir string, tracked []string) (*Catalog, error) {
	home, _ := os.UserHomeDir()
	if dir == "/" || dir == home || !filepath.IsAbs(dir) {
		return nil, errors.New("请绑定具体项目目录")
	}
	root, err := openProject(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	result := &Catalog{Root: root.identity, Files: Manifest{}}
	var total int
	add := func(name string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, exists := result.Files[name]; exists {
			return nil
		}
		if !allowed(name) {
			result.Omitted++
			return nil
		}
		f, err := root.read(name)
		if errors.Is(err, errUnsafe) || err == nil && f == nil {
			result.Omitted++
			return nil
		}
		if err != nil {
			return err
		}
		fp := fingerprint(*f)
		if !s.safe(fp.Hash, f.Text) {
			result.Omitted++
			return nil
		}
		total += len(f.Text)
		if total > runner.MaxTotal || len(result.Files) >= runner.MaxFiles {
			return errors.New("项目超出隔离副本上限，请绑定更小的子目录")
		}
		result.Files[name] = fp
		return nil
	}
	if tracked != nil {
		for _, name := range tracked {
			if err = add(name); err != nil {
				return nil, err
			}
		}
	} else {
		err = filepath.WalkDir(dir, func(file string, d fs.DirEntry, e error) error {
			if e != nil || dir == file {
				return e
			}
			name, err := filepath.Rel(dir, file)
			if err != nil {
				return err
			}
			if d.IsDir() {
				if !allowed(name) {
					return fs.SkipDir
				}
				return nil
			}
			return add(name)
		})
	}
	return result, err
}

// Select re-opens only the chosen files. A change to a selected file or
// the project directory invalidates the approval instead of sending new data.
func (c *Catalog) Select(ctx context.Context, dir string, names []string) (*Snapshot, error) {
	root, err := openProject(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if root.identity != c.Root {
		return nil, ErrConflict
	}
	snap := &Snapshot{Root: c.Root, Files: make(map[string]runner.File, len(names))}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fp, ok := c.Files[name]
		if !ok {
			return nil, fs.ErrPermission
		}
		file, err := root.read(name)
		if err != nil || file == nil || fingerprint(*file) != fp {
			return nil, fmt.Errorf("%w: %s", ErrConflict, name)
		}
		snap.Files[name] = *file
	}
	return snap, nil
}

type Edit struct {
	Path   string       `json:"path"`
	Before *runner.File `json:"before"`
	After  *runner.File `json:"after"`
}

func fingerprint(f runner.File) File { return File{Hash: sha256.Sum256([]byte(f.Text)), Mode: f.Mode} }

// Prepare only accepts explicit edits. The guest cannot supply before-images
// or erase an excluded host file by omitting it from the response.
func (s *Snapshot) Prepare(changes map[string]*runner.File) ([]Edit, error) {
	if len(changes) > runner.MaxChanges {
		return nil, errors.New("too many edits")
	}
	var total int
	var edits []Edit
	for name, after := range changes {
		if !allowed(name) {
			return nil, errors.New("非法或敏感的补丁路径")
		}
		edit := Edit{Path: name}
		old, exists := s.Files[name]
		if exists {
			edit.Before = &old
			total += len(old.Text)
		}
		if after == nil {
			if !exists {
				return nil, errors.New("cannot delete a file outside the snapshot")
			}
		} else {
			if !safeText(after.Text) || after.Mode&^0777 != 0 {
				return nil, fmt.Errorf("不支持的内容或权限 %q", name)
			}
			// Preserve read/write bits. Only the executable flag is reviewable.
			rw := fs.FileMode(0644)
			if exists {
				rw = old.Mode & 0666
			}
			f := runner.File{Text: after.Text, Mode: rw | after.Mode&0111}
			if exists && f == old {
				continue
			}
			edit.After = &f
			total += len(f.Text)
		}
		if total > runner.MaxPatch {
			return nil, errors.New("patch too large")
		}
		edits = append(edits, edit)
	}
	slices.SortFunc(edits, func(a, b Edit) int { return strings.Compare(a.Path, b.Path) })
	for _, edit := range edits {
		for parent := path.Dir(edit.Path); parent != "."; parent = path.Dir(parent) {
			if _, ok := changes[parent]; ok {
				return nil, errors.New("overlapping patch paths")
			}
		}
	}
	return edits, nil
}
