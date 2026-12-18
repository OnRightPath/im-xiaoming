package projection

type SearchDocument struct {
	Thread, ID, Text string
	Streaming        bool
	LocalOnly        bool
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
		for round, targets := range DialogueRounds(turns) {
			for _, t := range round {
				if (t.Role == "assistant" || t.Role == "user") && t.Content != "" {
					docs = append(docs, SearchDocument{
						Thread: id, ID: t.ID, Text: t.Content,
						Streaming: t.Status == "streaming", LocalOnly: !targets.Native(),
					})
				}
			}
		}
	}
	return docs, s.LastSeq
}
