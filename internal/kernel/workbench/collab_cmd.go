package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

func (s *Service) artifactUpsert(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var a projection.ArtifactView
	if err := decodePayload(raw, &a); err != nil {
		return nil, err
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, a.WorkspaceID, true); err != nil {
			return nil, err
		}
		if a.ID != "" {
			st, err := s.proj.StateFor(ownerUserID)
			if err != nil {
				return nil, err
			}
			if existing, ok := st.GetArtifact(a.ID); ok && existing.WorkspaceID != a.WorkspaceID {
				return nil, tenant.ErrForbidden
			}
		}
	}
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventArtifactUpserted, a.WorkspaceID, "", "", tc.Username, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"artifact": a, "seq": ev.Seq}, nil
}

func (s *Service) anchorCreate(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var a projection.AnchorView
	if err := decodePayload(raw, &a); err != nil {
		return nil, err
	}
	wsID := ""
	if ownerUserID != tc.UserID {
		st, err := s.proj.StateFor(ownerUserID)
		if err != nil {
			return nil, err
		}
		if a.ID != "" {
			if _, exists := st.GetAnchor(a.ID); exists {
				return nil, tenant.ErrForbidden
			}
		}
		art, ok := st.GetArtifact(a.ArtifactID)
		if !ok {
			return nil, fmt.Errorf("%w: artifact not found", policy.ErrNotFound)
		}
		if _, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, art.WorkspaceID, true); err != nil {
			return nil, err
		}
		wsID = art.WorkspaceID
	}
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.Status == "" {
		a.Status = "open"
	}
	if a.Kind == "" {
		a.Kind = "annotation"
	}
	if a.Messages == nil {
		a.Messages = []projection.SideMessage{}
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventAnchorCreated, wsID, "", "", tc.Username, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"anchor": a, "seq": ev.Seq}, nil
}

func (s *Service) resolveAnchorWorkspace(ownerUserID int64, anchorID string) (string, error) {
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return "", err
	}
	anc, ok := st.GetAnchor(anchorID)
	if !ok {
		return "", fmt.Errorf("%w: anchor not found", policy.ErrNotFound)
	}
	art, ok := st.GetArtifact(anc.ArtifactID)
	if !ok {
		return "", fmt.Errorf("%w: artifact not found", policy.ErrNotFound)
	}
	return art.WorkspaceID, nil
}

func (s *Service) anchorUpdate(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		Note       string `json:"note"`
		Intent     string `json:"intent,omitempty"`
		SnapshotID string `json:"snapshotId,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: anchor id required", policy.ErrInvalidInput)
	}
	wsID := ""
	if ownerUserID != tc.UserID {
		var err error
		wsID, err = s.resolveAnchorWorkspace(ownerUserID, p.ID)
		if err != nil {
			return nil, err
		}
		if _, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, true); err != nil {
			return nil, err
		}
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventAnchorUpdated, wsID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) anchorReply(ctx context.Context, ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		AnchorID string `json:"anchorId"`
		Question string `json:"question"`
		AgentID  string `json:"agentId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	safeDir := ""
	if ownerUserID != tc.UserID {
		wsID, err := s.resolveAnchorWorkspace(ownerUserID, p.AnchorID)
		if err != nil {
			return nil, err
		}
		dir, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, true)
		if err != nil {
			return nil, err
		}
		safeDir = dir
	}
	ans, err := s.actor.ReplyAnchorForOwner(ctx, ownerUserID, tc, safeDir, p.AnchorID, p.Question, p.AgentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"reply": ans}, nil
}

func (s *Service) anchorDelete(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: anchor id required", policy.ErrInvalidInput)
	}
	wsID := ""
	if ownerUserID != tc.UserID {
		var err error
		wsID, err = s.resolveAnchorWorkspace(ownerUserID, p.ID)
		if err != nil {
			return nil, err
		}
		if _, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, true); err != nil {
			return nil, err
		}
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventAnchorDeleted, wsID, "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

// Ignore unrelated journal activity, but never commit across a change to this note.
func (s *Service) appendScratch(tc *tenant.Context, id string, version uint64, event journal.BatchEvent) (journal.Event, error) {
	event.ActorID = tc.Username
	for attempt := 0; attempt < 12; attempt++ {
		state, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return journal.Event{}, err
		}
		current, seq := state.ScratchVersion(id)
		if current == 0 && event.Kind != journal.EventScratchCreated {
			return journal.Event{}, policy.ErrNotFound
		}
		if current != version {
			return journal.Event{}, journal.ErrSequenceChanged
		}
		ev, err := s.journal.AppendAtSeq(tc.UserID, seq, event)
		if !errors.Is(err, journal.ErrSequenceChanged) {
			return ev, err
		}
	}
	return journal.Event{}, journal.ErrSequenceChanged
}

func (s *Service) scratchCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var sc projection.ScratchView
	if err := decodePayload(raw, &sc); err != nil {
		return nil, err
	}
	sc.Content = strings.TrimSpace(sc.Content)
	sc.Title = strings.TrimSpace(sc.Title)
	if sc.Content == "" && sc.Title == "" {
		return nil, fmt.Errorf("%w: scratch content required", policy.ErrInvalidInput)
	}
	if sc.ID == "" {
		sc.ID = uuid.NewString()
	}
	if sc.Status == "" {
		sc.Status = "open"
	}
	sc.Version = 0
	ev, err := s.appendScratch(tc, sc.ID, 0, journal.BatchEvent{Kind: journal.EventScratchCreated, WorkspaceID: sc.WorkspaceID, Payload: sc})
	if err != nil {
		return nil, err
	}
	sc.Version = ev.Seq
	sc.CreatedAt = ev.Timestamp
	sc.UpdatedAt = ev.Timestamp
	return map[string]any{"scratch": sc, "seq": ev.Seq}, nil
}

func (s *Service) scratchUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID          string    `json:"id"`
		WorkspaceID *string   `json:"workspaceId,omitempty"`
		Title       *string   `json:"title,omitempty"`
		Content     *string   `json:"content,omitempty"`
		Status      string    `json:"status,omitempty"`
		Version     uint64    `json:"version"`
		Tags        *[]string `json:"tags,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: scratch id required", policy.ErrInvalidInput)
	}
	ev, err := s.appendScratch(tc, p.ID, p.Version, journal.BatchEvent{Kind: journal.EventScratchUpdated, Payload: p})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) scratchDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Version uint64 `json:"version"`
		ID      string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: scratch id required", policy.ErrInvalidInput)
	}
	ev, err := s.appendScratch(tc, p.ID, p.Version, journal.BatchEvent{Kind: journal.EventScratchDeleted, Payload: p})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) skillSave(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	name, err := validateIdent(p.Name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tc.SkillsRoot, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(tc.SkillsRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.MkdirAll(name, 0o755); err != nil {
		return nil, err
	}
	if err := root.WriteFile(filepath.Join(name, "SKILL.md"), []byte(p.Content), 0o644); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "name": name}, nil
}

func (s *Service) skillDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	name, err := validateIdent(p.Name)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(tc.SkillsRoot)
	if err != nil {
		return map[string]any{"ok": true}, nil
	}
	defer root.Close()
	_ = root.RemoveAll(name)
	return map[string]any{"ok": true}, nil
}
