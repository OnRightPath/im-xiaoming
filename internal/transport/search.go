package transport

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/search"
	"im-xiaoming/internal/kernel/tenant"
)

var credentialPattern = regexp.MustCompile(`(?i)(sk-[a-z0-9._-]{8,}|bearer\s+\S+|-----BEGIN .*PRIVATE KEY|(?:password|api[_-]?key|token|secret)\s*[:=])`)

func searchableCloudText(text string) bool {
	return !credentialPattern.MatchString(text) && len(privacy.DetectDeterministic(text)) == 0
}

func (s *Server) HandleSearch(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
		writeErr(w, 405, "POST required")
		return
	}
	var req struct {
		Q        string
		Semantic bool
		Threads  []string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req) != nil {
		writeErr(w, 400, "invalid search")
		return
	}
	q := strings.TrimSpace(req.Q)
	if q == "" || len(q) > 1024 || strings.ContainsRune(q, 0) {
		writeErr(w, 400, "invalid query")
		return
	}
	enabled := func() bool { return embedding.Cloud.Ready() && s.workbench.SemanticEnabled() }
	if req.Semantic && (!enabled() || !searchableCloudText(q)) {
		writeErr(w, 403, "semantic search unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, 500, "search unavailable")
		return
	}
	if req.Semantic {
		if _, busy := s.searchBusy.LoadOrStore(tc.UserID, true); busy {
			writeErr(w, 429, "search busy")
			return
		}
		defer s.searchBusy.Delete(tc.UserID)
	}
	docs, seq := st.SearchDocuments()
	idx, err := search.Open(ctx, s.cfg.DataDir, tc.UserID, docs, seq)
	if err != nil {
		writeErr(w, 500, "search index unavailable")
		return
	}
	defer idx.Close()
	scope := map[string]bool{}
	for _, id := range req.Threads {
		scope[id] = true
	}
	current := func(d projection.SearchDocument) bool {
		tid, _, text, ok := st.TurnIdentity(d.ID)
		return ok && tid == d.Thread && text == d.Text && (req.Threads == nil || scope[tid])
	}
	var hits []search.Hit
	var partial bool
	if req.Semantic {
		allowed := func(d projection.SearchDocument) bool {
			return current(d) && searchableCloudText(d.Text)
		}
		embed := s.searchEmbedder(tc.UserID, enabled)
		hits, partial, err = idx.Semantic(ctx, q, allowed, embed)
	} else {
		hits, err = idx.Lexical(ctx, q)
	}
	if err != nil {
		writeErr(w, 503, "search unavailable")
		return
	}
	byID := map[string]projection.SearchDocument{}
	for _, d := range docs {
		byID[d.ID] = d
	}
	result := []search.Hit{}
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.Thread] && current(byID[h.Turn]) {
			result = append(result, h)
			seen[h.Thread] = true
			if len(result) >= 100 {
				break
			}
		}
	}
	writeJSON(w, 200, map[string]any{"hits": result, "partial": partial, "available": enabled()})
}
func (s *Server) searchEmbedder(uid int64, enabled func() bool) search.EmbedFunc {
	return func(ctx context.Context, texts []string) ([][]float32, error) {
		if !enabled() {
			return nil, errors.New("disabled")
		}
		for j, t := range texts {
			if s.privacy != nil && s.privacy.EnabledForUser(uid) {
				masked, e := s.privacy.MaskSearch(ctx, t)
				if e != nil || masked == "" || !searchableCloudText(masked) {
					return nil, errors.New("mask failed")
				}
				texts[j] = masked
			}
		}
		if !enabled() {
			return nil, errors.New("disabled")
		}
		return embedding.Cloud.Embed(ctx, texts)
	}
}

// StartSearchIndexer processes bounded batches, resuming from the vector cache.
func (s *Server) StartSearchIndexer() func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		delay := 3 * time.Second
		completed := map[int64]uint64{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = 30 * time.Second
			if !embedding.Cloud.Ready() || !s.workbench.SemanticEnabled() {
				continue
			}
			users, err := s.control.ListUsers()
			if err != nil {
				continue
			}
			for _, u := range users {
				if ctx.Err() != nil {
					return
				}
				if u.Disabled || u.Role != "admin" || !s.workbench.BackgroundEnabled(u.ID) {
					continue
				}
				seq, e := s.journal.LatestSeq(u.ID)
				if e != nil || seq == completed[u.ID] {
					continue
				}
				more, applied, e := s.indexBatch(ctx, u.ID)
				if e != nil {
					slog.Warn("search indexing paused; retrying", "user", u.ID, "error", e)
					continue
				}
				if more {
					delay = 2 * time.Second
				} else {
					completed[u.ID] = applied
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (s *Server) indexBatch(ctx context.Context, uid int64) (bool, uint64, error) {
	enabled := func() bool {
		u, err := s.control.GetUserByID(uid)
		return err == nil && u != nil && !u.Disabled && u.Role == "admin" && s.workbench.SemanticEnabled() && s.workbench.BackgroundEnabled(uid)
	}
	st, err := s.proj.StateFor(uid)
	if err != nil {
		return false, 0, err
	}
	docs, seq := st.SearchDocuments()
	idx, err := search.Open(ctx, s.cfg.DataDir, uid, docs, seq)
	if err != nil {
		return false, 0, err
	}
	defer idx.Close()
	allowed := func(d projection.SearchDocument) bool {
		tid, _, text, ok := st.TurnIdentity(d.ID)
		return ok && tid == d.Thread && text == d.Text && searchableCloudText(text)
	}
	_, more, err := idx.Semantic(ctx, "", allowed, s.searchEmbedder(uid, enabled))
	return more, seq, err
}
