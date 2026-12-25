package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/docx"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

func (s *Service) defaultAdminProjectRoot(fallback string) string {
	if cand := strings.TrimSpace(s.cfg.AdminProjectsDir); cand != "" {
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return fallback
}

func (s *Service) workspaceRegister(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		ParentDir string `json:"parentDir"`
		CreateNew bool   `json:"createNew"`
		InitGit   bool   `json:"initGit"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	rawPath := strings.TrimSpace(p.Path)
	parentDir := strings.TrimSpace(p.ParentDir)
	if name == "" && rawPath == "" {
		return nil, fmt.Errorf("%w: workspace name or path required", policy.ErrInvalidInput)
	}
	if tc.IsAdmin() {
		if strings.HasPrefix(rawPath, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				rawPath = filepath.Join(home, strings.TrimPrefix(rawPath, "~/"))
			}
		}
		if strings.HasPrefix(parentDir, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				parentDir = filepath.Join(home, strings.TrimPrefix(parentDir, "~/"))
			}
		}
	}

	// When creating a new project/workspace by name (CreateNew or empty path),
	// build a dedicated child folder instead of mounting the entire parent root.
	if p.CreateNew || rawPath == "" {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
			return nil, fmt.Errorf("%w: invalid workspace name %q", policy.ErrInvalidInput, name)
		}
		if tc.IsAdmin() {
			base := parentDir
			if base == "" && p.CreateNew {
				base = s.defaultAdminProjectRoot(tc.WorkspaceRoot)
			}
			if base != "" {
				rawPath = filepath.Join(base, name)
			} else {
				rawPath = name
			}
		} else {
			rawPath = name
		}
	}

	safePath, _, err := s.policy.AuthorizeWorkspacePath(tc, rawPath, "")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(safePath, 0o755); err != nil {
		return nil, err
	}
	if p.InitGit && s.workspace != nil {
		_ = s.workspace.InitGit(ctx, tc, safePath)
	}
	if name == "" {
		name = filepath.Base(safePath)
	}

	// Deduplicate by resolved path: if already registered (possibly archived), restore & reuse it.
	if st, stErr := s.proj.StateFor(tc.UserID); stErr == nil {
		boot := st.Bootstrap()
		cleanTarget := filepath.Clean(safePath)
		for _, existing := range boot.Workspaces {
			if filepath.Clean(existing.Path) == cleanTarget {
				patch := map[string]any{}
				if existing.Archived {
					patch["archived"] = false
				}
				if name != "" && name != existing.Name {
					patch["name"] = name
				}
				var seq uint64
				if len(patch) > 0 {
					ev, err := s.journal.Append(tc, journal.EventWorkspaceUpdated, existing.ID, "", "", tc.Username, patch)
					if err != nil {
						return nil, err
					}
					seq = ev.Seq
				}
				return map[string]any{
					"id":         existing.ID,
					"name":       name,
					"path":       existing.Path,
					"reused":     true,
					"unarchived": existing.Archived,
					"seq":        seq,
				}, nil
			}
		}
	}

	id := uuid.NewString()
	ev, err := s.journal.Append(tc, journal.EventWorkspaceRegistered, id, "", "", tc.Username, map[string]any{
		"id": id, "name": name, "path": safePath, "archived": false,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "name": name, "path": safePath, "seq": ev.Seq}, nil
}

func (s *Service) workspaceUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID       string  `json:"id"`
		Name     *string `json:"name,omitempty"`
		Archived *bool   `json:"archived,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: workspace id required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	if _, ok := st.GetWorkspace(p.ID); !ok {
		return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
	}
	patch := map[string]any{}
	if p.Name != nil {
		trimmed := strings.TrimSpace(*p.Name)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: workspace name cannot be empty", policy.ErrInvalidInput)
		}
		patch["name"] = trimmed
	}
	if p.Archived != nil {
		patch["archived"] = *p.Archived
	}
	if len(patch) == 0 {
		return map[string]any{"ok": true}, nil
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceUpdated, p.ID, "", "", tc.Username, patch)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "id": p.ID, "seq": ev.Seq}, nil
}

func (s *Service) workspaceArchiveBatch(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		IDs      []string `json:"ids"`
		Archived bool     `json:"archived"`
	}
	if err := decodePayload(raw, &p); err != nil || len(p.IDs) == 0 {
		return nil, fmt.Errorf("%w: workspace ids required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(p.IDs))
	updated := make([]string, 0, len(p.IDs))
	var lastSeq uint64
	for _, rawID := range p.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ws, ok := st.GetWorkspace(id)
		if !ok {
			continue
		}
		if ws.Archived == p.Archived {
			continue
		}
		ev, err := s.journal.Append(tc, journal.EventWorkspaceUpdated, id, "", "", tc.Username, map[string]any{
			"archived": p.Archived,
		})
		if err != nil {
			return nil, err
		}
		lastSeq = ev.Seq
		updated = append(updated, id)
	}
	return map[string]any{"ok": true, "updated": updated, "count": len(updated), "seq": lastSeq}, nil
}

func (s *Service) workspaceDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: workspace id required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	wsView, ok := st.GetWorkspace(p.ID)
	if !ok {
		return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceDeleted, p.ID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	if s.control != nil {
		_ = s.control.DeleteWorkspaceSharesByWorkspace(tc.UserID, p.ID)
	}
	var affected []int64
	if s.shares != nil {
		affected = s.shares.DeleteWorkspace(tc.UserID, p.ID)
	}
	for _, uid := range affected {
		if s.shareNotifier != nil {
			s.shareNotifier.RevokeWorkspaceAccess(tc.UserID, p.ID, uid)
		}
		s.cancelRevokedWorkspaceTurns(tc.UserID, p.ID, uid)
	}
	if s.shareNotifier != nil && len(affected) > 0 {
		s.shareNotifier.NotifyShareControl(affected, share.ControlEvent{
			Kind:          journal.EventShareRevoked,
			TargetType:    store.ShareTargetWorkspace,
			TargetID:      p.ID,
			OwnerUserID:   tc.UserID,
			OwnerUsername: tc.Username,
			OwnerName:     share.ContextDisplayName(tc),
			Title:         wsView.Name,
		})
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) fileWrite(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		EpisodeID   string `json:"episodeId"`
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
		Content     string `json:"content"`
		Version     string `json:"version"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.WriteFile(scopedTC, dir, p.Path, p.Content, p.Version); err != nil {
		return nil, err
	}
	size := int64(len(p.Content))
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: "write", Path: p.Path, Size: &size})
	if err != nil {
		return nil, fmt.Errorf("file written to workspace but journal persistence failed: %w", err)
	}
	result := map[string]any{"ok": true, "path": p.Path, "seq": ev.Seq, "version": tenant.FileVersion([]byte(p.Content))}
	if p.EpisodeID != "" && ownerUserID == tc.UserID {
		result["episode"] = s.observeEpisodeWrite(tc, ev, p.EpisodeID, p.Path, p.Version, p.Content)
	}
	return result, nil
}

func (s *Service) dirCreate(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	cleanPath := strings.TrimSpace(p.Path)
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.MakeDir(scopedTC, dir, cleanPath); err != nil {
		return nil, err
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: "mkdir", Path: cleanPath})
	if err != nil {
		return nil, fmt.Errorf("directory created in workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"ok": true, "path": cleanPath, "seq": ev.Seq}, nil
}

func (s *Service) fileDelete(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.DeletePath(scopedTC, dir, p.Path); err != nil {
		return nil, err
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: "delete", Path: p.Path})
	if err != nil {
		return nil, fmt.Errorf("path deleted from workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) gitCommit(ctx context.Context, ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string   `json:"workspaceId"`
		Message     string   `json:"message"`
		Files       []string `json:"files"`
		Version     string   `json:"version"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	oid, err := s.workspace.GitCommit(ctx, scopedTC, dir, p.Message, p.Version, p.Files...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", policy.ErrInvalidInput, err)
	}
	return map[string]any{"ok": true, "oid": oid}, nil
}

func (s *Service) snapshotCapture(ctx context.Context, ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Label       string `json:"label"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Label) == "" {
		p.Label = "手动快照"
	}
	view, seq, err := s.checkpointForOwner(ctx, ownerUserID, scopedTC, dir, p.WorkspaceID, p.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"snapshot": view, "seq": seq}, nil
}

func (s *Service) checkpoint(ctx context.Context, tc *tenant.Context, dir, workspaceID, label string) (*projection.SnapshotView, uint64, error) {
	return s.checkpointForOwner(ctx, tc.UserID, tc, dir, workspaceID, label)
}

func (s *Service) checkpointForOwner(ctx context.Context, ownerUserID int64, scopedTC *tenant.Context, dir, workspaceID, label string) (*projection.SnapshotView, uint64, error) {
	snap, err := s.workspace.CaptureSnapshot(ctx, scopedTC, dir, label)
	if err != nil {
		return nil, 0, err
	}
	if snap == nil || strings.TrimSpace(snap.OID) == "" {
		reason := "snapshot unavailable for this workspace"
		if snap != nil && strings.TrimSpace(snap.SkipReason) != "" {
			reason = snap.SkipReason
		}
		return nil, 0, fmt.Errorf("%w: %s", policy.ErrInvalidInput, reason)
	}
	view := projection.SnapshotView{
		ID: uuid.NewString(), WorkspaceID: workspaceID,
		BeforeOID: snap.OID, AfterOID: snap.OID, Branch: snap.Branch,
		ChangedFiles: []string{}, Label: label,
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventSnapshotCreated, workspaceID, "", "", scopedTC.Username, view)
	if err != nil {
		return nil, 0, err
	}
	return &view, ev.Seq, nil
}

func (s *Service) snapshotRestore(ctx context.Context, ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID    string   `json:"workspaceId"`
		SnapshotID     string   `json:"snapshotId,omitempty"`
		TargetOID      string   `json:"targetOid"`
		WholeWorkspace bool     `json:"wholeWorkspace,omitempty"`
		Files          []string `json:"files,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.TargetOID) == "" {
		return nil, fmt.Errorf("%w: targetOid required", policy.ErrInvalidInput)
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	state, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return nil, err
	}
	snap := state.FindSnapshot(p.WorkspaceID, p.SnapshotID, p.TargetOID)
	if snap == nil || p.WholeWorkspace != (snap.BeforeOID == snap.AfterOID) {
		return nil, fmt.Errorf("%w: 请重新选择快照并确认恢复范围", policy.ErrInvalidInput)
	}
	after := snap.AfterOID
	if snap.TreeID != "" {
		if ownerUserID != tc.UserID || !tc.IsAdmin() || s.isolatedRuntime == nil || !runner.ValidID(snap.TreeID) || snap.DirectoryKey == "" {
			return nil, tenant.ErrForbidden
		}
		var linked string
		profileID := snap.Agent
		if ag, err := s.control.GetAgent(snap.Agent); err == nil {
			profileID = ag.SandboxID()
		}
		for _, profile := range s.isolatedRuntime.IsolatedProfiles() {
			if profile.ID != profileID || profile.KVM == nil {
				continue
			}
			for _, project := range profile.KVM.Projects {
				if project.ID == snap.Share && project.Root == dir && project.Trees != "" {
					linked = filepath.Join(project.Trees, snap.TreeID)
				}
			}
		}
		if linked == "" {
			return nil, tenant.ErrForbidden
		}
		dir = linked
	}
	if p.WholeWorkspace {
		backup, _, err := s.checkpointForOwner(ctx, ownerUserID, scopedTC, dir, p.WorkspaceID, "恢复前自动备份")
		if err != nil {
			return nil, err
		}
		after = backup.AfterOID
	}
	if err := s.workspace.UndoDirectoryChanges(ctx, scopedTC, dir, snap.BeforeOID, after, snap.DirectoryKey, snap.TreeID != "", p.Files...); err != nil {
		return nil, fmt.Errorf("%w: %w", policy.ErrInvalidInput, err)
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventSnapshotRestored, p.WorkspaceID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) docxApplyEdits(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string           `json:"workspaceId"`
		Path        string           `json:"path"`
		Version     string           `json:"version"`
		Redline     bool             `json:"redline"`
		Edits       []docx.BlockEdit `json:"edits"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	safeRoot, target, err := s.policy.AuthorizeWorkspacePath(scopedTC, dir, p.Path)
	if err != nil {
		return nil, err
	}
	relInside, err := filepath.Rel(safeRoot, target)
	if err != nil {
		return nil, tenant.ErrPathEscape
	}
	defer s.workspace.LockWrites(safeRoot)()
	doc, err := docx.ApplyEditsRoot(safeRoot, relInside, p.Version, p.Edits, p.Redline, tc.DisplayName)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", policy.ErrInvalidInput, err)
	}
	count := len(p.Edits)
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: "docx.apply_edits", Path: p.Path, Redline: &p.Redline, Edits: &count})
	if err != nil {
		return nil, fmt.Errorf("docx edits applied to workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"document": doc, "seq": ev.Seq}, nil
}

func (s *Service) docxResolveRevisions(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string   `json:"workspaceId"`
		Path        string   `json:"path"`
		Action      string   `json:"action"`
		Version     string   `json:"version"`
		RevIDs      []string `json:"revIds"`
		All         bool     `json:"all"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, scopedTC, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	safeRoot, target, err := s.policy.AuthorizeWorkspacePath(scopedTC, dir, p.Path)
	if err != nil {
		return nil, err
	}
	relInside, err := filepath.Rel(safeRoot, target)
	if err != nil {
		return nil, tenant.ErrPathEscape
	}
	defer s.workspace.LockWrites(safeRoot)()
	doc, err := docx.ResolveRevisionsRoot(safeRoot, relInside, p.Version, p.Action, p.RevIDs, p.All)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", policy.ErrInvalidInput, err)
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, journal.FileMutation{Op: "docx.resolve_revisions", Path: p.Path, Action: p.Action})
	if err != nil {
		return nil, fmt.Errorf("docx revisions resolved in workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"document": doc, "seq": ev.Seq}, nil
}
