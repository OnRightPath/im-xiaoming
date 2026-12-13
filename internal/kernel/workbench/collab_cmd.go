package workbench

import (
	"context"
	"encoding/json"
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

func (s *Service) artifactUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var a projection.ArtifactView
	if err := decodePayload(raw, &a); err != nil {
		return nil, err
	}
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	ev, err := s.journal.Append(tc, journal.EventArtifactUpserted, a.WorkspaceID, "", "", tc.Username, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"artifact": a, "seq": ev.Seq}, nil
}

func (s *Service) anchorCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var a projection.AnchorView
	if err := decodePayload(raw, &a); err != nil {
		return nil, err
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
	ev, err := s.journal.Append(tc, journal.EventAnchorCreated, "", "", "", tc.Username, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"anchor": a, "seq": ev.Seq}, nil
}

func (s *Service) anchorUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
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
	ev, err := s.journal.Append(tc, journal.EventAnchorUpdated, "", "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) anchorReply(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		AnchorID string `json:"anchorId"`
		Question string `json:"question"`
		AgentID  string `json:"agentId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	ans, err := s.actor.ReplyAnchor(ctx, tc, p.AnchorID, p.Question, p.AgentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"reply": ans}, nil
}

func (s *Service) anchorDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: anchor id required", policy.ErrInvalidInput)
	}
	ev, err := s.journal.Append(tc, journal.EventAnchorDeleted, "", "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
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
	ev, err := s.journal.Append(tc, journal.EventScratchCreated, sc.WorkspaceID, "", "", tc.Username, sc)
	if err != nil {
		return nil, err
	}
	sc.CreatedAt = ev.Timestamp
	sc.UpdatedAt = ev.Timestamp
	return map[string]any{"scratch": sc, "seq": ev.Seq}, nil
}

func (s *Service) scratchUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID          string   `json:"id"`
		WorkspaceID *string  `json:"workspaceId,omitempty"`
		Title       *string  `json:"title,omitempty"`
		Content     *string  `json:"content,omitempty"`
		Status      string   `json:"status,omitempty"`
		Tags        []string `json:"tags,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: scratch id required", policy.ErrInvalidInput)
	}
	ev, err := s.journal.Append(tc, journal.EventScratchUpdated, "", "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) scratchDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: scratch id required", policy.ErrInvalidInput)
	}
	ev, err := s.journal.Append(tc, journal.EventScratchDeleted, "", "", "", tc.Username, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) learnGenerate(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		ArtifactID  string `json:"artifactId"`
		Title       string `json:"title"`
		SourceText  string `json:"sourceText"`
		AgentID     string `json:"agentId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	topic, err := s.actor.GenerateLearnTopic(ctx, tc, p.WorkspaceID, p.ArtifactID, p.Title, p.SourceText, p.AgentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"topic": topic}, nil
}

func (s *Service) learnRetell(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		TopicID string `json:"topicId"`
		Input   string `json:"input"`
		AgentID string `json:"agentId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	att, mastery, err := s.actor.EvaluateRetell(ctx, tc, p.TopicID, p.Input, p.AgentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"attempt": att, "masteryScore": mastery}, nil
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
