package projection

import (
	"encoding/json"

	"im-xiaoming/internal/kernel/journal"
)

func (s *TenantState) applyArtifactUpsertedLocked(ev journal.Event) {
	var a ArtifactView
	_ = json.Unmarshal(ev.Payload, &a)
	a.UpdatedAt = ev.Timestamp
	s.Artifacts[a.ID] = &a
}

func (s *TenantState) applyAnchorCreatedLocked(ev journal.Event) {
	var a AnchorView
	_ = json.Unmarshal(ev.Payload, &a)
	if a.Messages == nil {
		a.Messages = []SideMessage{}
	}
	a.UpdatedAt = ev.Timestamp
	s.Anchors[a.ID] = &a
}

func (s *TenantState) applyAnchorUpdatedLocked(ev journal.Event) {
	var p struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		Note       string `json:"note"`
		Intent     string `json:"intent"`
		SnapshotID string `json:"snapshotId"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if a := s.Anchors[p.ID]; a != nil {
		if p.Status != "" {
			a.Status = p.Status
		}
		if p.Note != "" {
			a.Note = p.Note
		}
		if p.Intent != "" {
			a.Intent = p.Intent
		}
		if p.SnapshotID != "" {
			a.SnapshotID = p.SnapshotID
		}
		a.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyAnchorRepliedLocked(ev journal.Event) {
	var p struct {
		AnchorID string `json:"anchorId"`
		Role     string `json:"role"`
		ActorID  string `json:"actorId"`
		Content  string `json:"content"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if a := s.Anchors[p.AnchorID]; a != nil {
		a.Messages = append(a.Messages, SideMessage{
			Role:      p.Role,
			ActorID:   p.ActorID,
			Content:   p.Content,
			CreatedAt: ev.Timestamp,
		})
		a.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyAnchorDeletedLocked(ev journal.Event) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	delete(s.Anchors, p.ID)
}

func (s *TenantState) applyScratchCreatedLocked(ev journal.Event) {
	var sc ScratchView
	_ = json.Unmarshal(ev.Payload, &sc)
	if sc.Status == "" {
		sc.Status = "open"
	}
	sc.CreatedAt = ev.Timestamp
	sc.Version = ev.Seq
	sc.UpdatedAt = ev.Timestamp
	if s.Scratches == nil {
		s.Scratches = make(map[string]*ScratchView)
	}
	s.Scratches[sc.ID] = &sc
}

func (s *TenantState) applyScratchUpdatedLocked(ev journal.Event) {
	var p struct {
		ID          string   `json:"id"`
		WorkspaceID *string  `json:"workspaceId"`
		Title       *string  `json:"title"`
		Content     *string  `json:"content"`
		Status      string   `json:"status"`
		Tags        []string `json:"tags"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if sc := s.Scratches[p.ID]; sc != nil {
		if p.WorkspaceID != nil {
			sc.WorkspaceID = *p.WorkspaceID
		}
		if p.Title != nil {
			sc.Title = *p.Title
		}
		if p.Content != nil {
			sc.Content = *p.Content
		}
		if p.Status != "" {
			sc.Status = p.Status
		}
		if p.Tags != nil {
			sc.Tags = append([]string(nil), p.Tags...)
		}
		sc.Version = ev.Seq
		sc.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyScratchDeletedLocked(ev journal.Event) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	delete(s.Scratches, p.ID)
}
