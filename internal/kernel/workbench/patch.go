package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/tenant"
)

// All decisions name a previously journaled review. No request can supply
// file contents, a host path, preimages or a caller-selected Git revision.
func (s *Service) reviewPatch(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct{ WorkspaceID, ThreadID, TurnID, ID, Digest, Action string }
	if err := decodePayload(raw, &req); err != nil || req.ID == "" || req.WorkspaceID == "" || req.ThreadID == "" || req.TurnID == "" {
		return nil, policy.ErrInvalidInput
	}
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	dir, err := s.ResolveWorkspaceDir(tc, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	unlock := s.workspace.LockWrites(dir)
	defer unlock()
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	view, agent, ok := st.PatchForTurn(req.WorkspaceID, req.ThreadID, req.TurnID)
	if !ok || view.ID != req.ID || req.Digest != view.Digest {
		return nil, policy.ErrNotFound
	}
	scope := projectbroker.Scope{User: tc.UserID, Workspace: req.WorkspaceID, Thread: req.ThreadID, Turn: req.TurnID, Agent: agent}
	patchDir := filepath.Join(s.cfg.DataDir, "private-patches")
	record := func(status string) error {
		view.Status = status
		_, err := s.journal.Append(tc, journal.EventTurnPatch, scope.Workspace, scope.Thread, scope.Turn, tc.Username, view)
		return err
	}
	if req.Action == "reject" && view.Status == "pending" {
		if err = record("rejected"); err != nil {
			return nil, err
		}
		_ = os.Remove(filepath.Join(patchDir, view.ID))
		return map[string]any{"review": view}, nil
	}
	recovery := view.Status == "applying" || view.Status == "reverting"
	reverse := recovery || view.Status == "applied"
	if !recovery && time.Now().After(view.Expires) {
		return nil, errors.New("审阅时限已过，未写入文件")
	}
	if !reverse && view.Status != "pending" {
		return nil, policy.ErrInvalidInput
	}
	patch, err := projectbroker.Load(patchDir, scope, view)
	if err != nil {
		return nil, err
	}
	check := patch.Check(dir, reverse, recovery)
	if req.Action == "preview" {
		return map[string]any{"review": view, "edits": patch.Edits, "conflict": check != nil}, nil
	}
	if req.Action != "accept" && req.Action != "rollback" || reverse != (req.Action == "rollback") {
		return nil, policy.ErrInvalidInput
	}
	if check != nil {
		return nil, check
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if !reverse {
		ag, e := s.control.GetAgent(scope.Agent)
		if e != nil || !ag.Enabled || !ag.IsIsolated() || !tc.AllowsAgent(scope.Agent) {
			return nil, tenant.ErrForbidden
		}
	}
	// The private, hash-bound preimages also cover untracked files and non-Git
	// projects. For Git repositories, additionally pin both full trees.
	git := false
	var before string
	if info, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, tenant.ErrForbidden
		}
		git = true
		tree, e := s.workspace.CaptureTree(ctx, tc, dir)
		if e != nil {
			return nil, e
		}
		if tree == nil || tree.TreeOID == "" {
			return nil, errors.New("无法保存写入前的 Git 快照")
		}
		before = tree.TreeOID
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	intent, complete := "applying", "applied"
	if reverse {
		intent, complete = "reverting", "reverted"
	}
	previous := view
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = record(intent); err != nil {
		return nil, err
	}
	// Once the intent is durable a disconnected browser cannot interrupt commit.
	commit := func() error {
		if git {
			snapCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			after, e := s.workspace.CaptureTree(snapCtx, tc, dir)
			if e != nil {
				return e
			}
			snap, e := s.workspace.FinalizeTurnSnapshot(snapCtx, tc, dir, before, after.TreeOID, "before-patch", "after-patch")
			if e != nil {
				return e
			}
			if snap != nil {
				view.BeforeOID, view.AfterOID = snap.BeforeOID, snap.AfterOID
			}
		}
		if !reverse {
			for _, edit := range patch.Edits {
				if edit.Before == nil {
					view.Added = append(view.Added, edit.Path)
				}
			}
		}
		return record(complete)
	}
	if err = patch.Apply(dir, reverse, recovery, commit); err != nil {
		if !recovery && patch.Check(dir, reverse, false) == nil {
			view = previous
			err = errors.Join(err, record(previous.Status))
		}
		return nil, err
	}
	if reverse {
		_ = os.Remove(filepath.Join(patchDir, view.ID))
	}
	return map[string]any{"review": view}, nil
}
