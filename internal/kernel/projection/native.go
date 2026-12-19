package projection

func (s *TenantState) WorkspaceNotes(ws string) []*ScratchView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []*ScratchView{}
	for _, n := range s.Scratches {
		if n.WorkspaceID == ws {
			out = append(out, n.clone())
		}
	}
	return out
}

// Exclude document bodies and local paths from discovery.
func (s *TenantState) WorkspaceArtifacts(ws string) []ArtifactView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []ArtifactView{}
	for _, a := range s.Artifacts {
		if a.WorkspaceID == ws {
			out = append(out, ArtifactView{ID: a.ID, Title: a.Title, Kind: a.Kind, WorkspaceID: ws, UpdatedAt: a.UpdatedAt})
		}
	}
	return out
}
