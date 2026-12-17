package projection

type SearchDocument struct {
	Thread, ID, Text string
	Streaming        bool
}

// Copy only visible content. Never export thoughts, tool payloads or permission data.
func (s *TenantState) SearchDocuments() ([]SearchDocument, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	docs := make([]SearchDocument, 0, len(s.turnByID))
	for id, turns := range s.Turns {
		if s.Threads[id] == nil {
			continue
		}
		for _, t := range turns {
			if (t.Role == "assistant" || t.Role == "user") && t.Content != "" {
				docs = append(docs, SearchDocument{id, t.ID, t.Content, t.Status == "streaming"})
			}
		}
	}
	return docs, s.LastSeq
}
