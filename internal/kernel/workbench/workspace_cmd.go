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
	"im-xiaoming/internal/kernel/tenant"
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
	if _, ok := st.GetWorkspace(p.ID); !ok {
		return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceDeleted, p.ID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) fileWrite(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
		Content     string `json:"content"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.WriteFile(tc, dir, p.Path, p.Content); err != nil {
		return nil, err
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, map[string]any{
		"op":   "write",
		"path": p.Path,
		"size": len(p.Content),
	})
	if err != nil {
		return nil, fmt.Errorf("file written to workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"ok": true, "path": p.Path, "seq": ev.Seq}, nil
}

func (s *Service) dirCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	cleanPath := strings.TrimSpace(p.Path)
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.MakeDir(tc, dir, cleanPath); err != nil {
		return nil, err
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, map[string]any{
		"op":   "mkdir",
		"path": cleanPath,
	})
	if err != nil {
		return nil, fmt.Errorf("directory created in workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"ok": true, "path": cleanPath, "seq": ev.Seq}, nil
}

func (s *Service) fileDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.DeletePath(tc, dir, p.Path); err != nil {
		return nil, err
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, map[string]any{
		"op":   "delete",
		"path": p.Path,
	})
	if err != nil {
		return nil, fmt.Errorf("path deleted from workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) gitCommit(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string   `json:"workspaceId"`
		Message     string   `json:"message"`
		Files       []string `json:"files"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	oid, err := s.workspace.GitCommit(ctx, tc, dir, p.Message, p.Files)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	return map[string]any{"ok": true, "oid": oid}, nil
}

func (s *Service) snapshotCapture(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Label       string `json:"label"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Label) == "" {
		p.Label = "手动快照"
	}
	snap, err := s.workspace.CaptureSnapshot(ctx, tc, dir, p.Label)
	if err != nil {
		return nil, err
	}
	if snap == nil || strings.TrimSpace(snap.OID) == "" {
		reason := "snapshot unavailable for this workspace"
		if snap != nil && strings.TrimSpace(snap.SkipReason) != "" {
			reason = snap.SkipReason
		}
		return nil, fmt.Errorf("%w: %s", policy.ErrInvalidInput, reason)
	}
	view := projection.SnapshotView{
		ID: uuid.NewString(), WorkspaceID: p.WorkspaceID,
		BeforeOID: snap.OID, AfterOID: snap.OID, Branch: snap.Branch,
		ChangedFiles: []string{}, Label: p.Label,
	}
	ev, err := s.journal.Append(tc, journal.EventSnapshotCreated, p.WorkspaceID, "", "", tc.Username, view)
	if err != nil {
		return nil, err
	}
	return map[string]any{"snapshot": view, "seq": ev.Seq}, nil
}

func (s *Service) snapshotRestore(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		TargetOID   string `json:"targetOid"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.TargetOID) == "" {
		return nil, fmt.Errorf("%w: targetOid required", policy.ErrInvalidInput)
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := s.workspace.RestoreSnapshot(ctx, tc, dir, p.TargetOID); err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	ev, err := s.journal.Append(tc, journal.EventSnapshotRestored, p.WorkspaceID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) docxApplyEdits(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string           `json:"workspaceId"`
		Path        string           `json:"path"`
		Redline     bool             `json:"redline"`
		Edits       []docx.BlockEdit `json:"edits"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	safeRoot, target, err := s.policy.AuthorizeWorkspacePath(tc, dir, p.Path)
	if err != nil {
		return nil, err
	}
	relInside, err := filepath.Rel(safeRoot, target)
	if err != nil {
		return nil, tenant.ErrPathEscape
	}
	doc, err := docx.ApplyEditsRoot(safeRoot, relInside, p.Edits, p.Redline, tc.DisplayName)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, map[string]any{
		"op":      "docx.apply_edits",
		"path":    p.Path,
		"redline": p.Redline,
		"edits":   len(p.Edits),
	})
	if err != nil {
		return nil, fmt.Errorf("docx edits applied to workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"document": doc, "seq": ev.Seq}, nil
}

func (s *Service) docxResolveRevisions(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string   `json:"workspaceId"`
		Path        string   `json:"path"`
		Action      string   `json:"action"`
		RevIDs      []string `json:"revIds"`
		All         bool     `json:"all"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w: path required", policy.ErrInvalidInput)
	}
	dir, err := s.ResolveWorkspaceDir(tc, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	safeRoot, target, err := s.policy.AuthorizeWorkspacePath(tc, dir, p.Path)
	if err != nil {
		return nil, err
	}
	relInside, err := filepath.Rel(safeRoot, target)
	if err != nil {
		return nil, tenant.ErrPathEscape
	}
	doc, err := docx.ResolveRevisionsRoot(safeRoot, relInside, p.Action, p.RevIDs, p.All)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	ev, err := s.journal.Append(tc, journal.EventWorkspaceFileMutated, p.WorkspaceID, "", "", tc.Username, map[string]any{
		"op":     "docx.resolve_revisions",
		"path":   p.Path,
		"action": p.Action,
	})
	if err != nil {
		return nil, fmt.Errorf("docx revisions resolved in workspace but journal persistence failed: %w", err)
	}
	return map[string]any{"document": doc, "seq": ev.Seq}, nil
}
