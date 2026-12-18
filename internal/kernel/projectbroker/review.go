package projectbroker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
)

const ReviewTTL = 24 * time.Hour

type Scope struct {
	User                           int64
	Workspace, Thread, Turn, Agent string
}

// View is the only patch metadata in the append-only journal. Private text
// lives in a short-lived file with its digest bound to that journal entry.
type View struct {
	ID        string    `json:"id"`
	Digest    string    `json:"digest"`
	Count     int       `json:"count"`
	Status    string    `json:"status"`
	Expires   time.Time `json:"expires"`
	BeforeOID string    `json:"beforeOid,omitempty"`
	AfterOID  string    `json:"afterOid,omitempty"`
	Added     []string  `json:"added,omitempty"`
}

type Patch struct {
	Scope Scope
	Root  Identity
	Edits []Edit
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (p Patch) Save(dir string) (View, error) {
	if len(p.Edits) == 0 {
		return View{}, errors.New("empty patch")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return View{}, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return View{}, err
	}
	view := View{ID: uuid.NewString(), Digest: digest(b), Count: len(p.Edits), Status: "pending", Expires: time.Now().UTC().Add(ReviewTTL)}
	err = tenant.AtomicWriteFileInRoot(dir, view.ID, b, 0600)
	if err == nil {
		if f, e := os.Open(dir); e == nil {
			err = f.Sync()
			f.Close()
		} else {
			err = e
		}
	}
	return view, err
}

func Load(dir string, scope Scope, view View) (*Patch, error) {
	if uuid.Validate(view.ID) != nil {
		return nil, tenant.ErrForbidden
	}
	b, _, err := tenant.ReadRegularFileInRoot(dir, view.ID, runner.MaxPatch*6+1<<20)
	if err != nil {
		return nil, err
	}
	var p Patch
	if digest(b) != view.Digest || json.Unmarshal(b, &p) != nil || p.Scope != scope || len(p.Edits) != view.Count {
		return nil, tenant.ErrForbidden
	}
	return &p, nil
}

// Expire unreferenced payloads as well (e.g. a crash before journal append).
// Never expire the only preimages of an interrupted write or rollback.
func Sweep(dir string, recovering func(Scope, string) bool) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if uuid.Validate(e.Name()) != nil || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) <= ReviewTTL+time.Hour {
			continue
		}
		var header struct{ Scope Scope }
		b, _, err := tenant.ReadRegularFileInRoot(dir, e.Name(), runner.MaxPatch*6+1<<20)
		if err != nil || json.Unmarshal(b, &header) != nil || recovering(header.Scope, e.Name()) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

func (p Patch) plan(root *project, reverse, recovering bool) ([]Edit, error) {
	var edits []Edit
	base, next, host := Manifest{}, Manifest{}, Manifest{}
	for _, edit := range p.Edits {
		if !allowed(edit.Path) {
			return nil, tenant.ErrForbidden
		}
		if reverse {
			edit.Before, edit.After = edit.After, edit.Before
		}
		current, err := root.read(edit.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrConflict, edit.Path)
		}
		if recovering && equal(current, edit.After) {
			continue
		}
		if edit.Before != nil {
			base[edit.Path] = fingerprint(*edit.Before)
		}
		if edit.After != nil {
			next[edit.Path] = fingerprint(*edit.After)
		}
		if current != nil {
			host[edit.Path] = fingerprint(*current)
		}
		edits = append(edits, edit)
	}
	diff, err := Compare(base, next, host)
	if err != nil {
		return nil, err
	}
	if err = CheckConflicts(diff); err != nil {
		return nil, err
	}
	return edits, nil
}

func (p Patch) Check(dir string, reverse, recovering bool) error {
	root, err := openProject(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if root.identity != p.Root {
		return ErrConflict
	}
	_, err = p.plan(root, reverse, recovering)
	return err
}

// Apply must run under the workspace write lock after journaling the intent.
// Failed batches compensate completed entries only while their bytes match.
// A recovered transaction can only move towards the original preimages.
func (p Patch) Apply(dir string, reverse, recovering bool, commit func() error) error {
	root, err := openProject(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if root.identity != p.Root {
		return ErrConflict
	}
	edits, err := p.plan(root, reverse, recovering)
	if err != nil {
		return err
	}
	// Completion includes Git snapshots and the final journal append. Never
	// undo somebody else's intervening change or reapply during crash recovery.
	completed := 0
	for _, edit := range edits {
		if err = root.replace(edit.Path, edit.Before, edit.After); err != nil {
			break
		}
		completed++
	}
	if err == nil && commit != nil {
		err = commit()
	}
	if err != nil && !recovering {
		for j := completed - 1; j >= 0; j-- {
			prev := edits[j]
			err = errors.Join(err, root.replace(prev.Path, prev.After, prev.Before))
		}
	}
	return err
}
