package transport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/search"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/sensitive"
)

const searchResultLimit = 100

var credentialPattern = regexp.MustCompile(`(?i)(sk-[a-z0-9._-]{8,}|bearer\s+\S+|-----BEGIN .*PRIVATE KEY|(?:password|api[_-]?key|token|secret)\s*[:=])`)

func searchableCloudText(text string) bool {
	return !credentialPattern.MatchString(text) && len(sensitive.DetectDeterministic(text)) == 0
}

func (s *Server) HandleSearch(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Q        string
		Semantic bool
		Threads  []string
	}
	if !decodeJSONBody(w, r, 1<<20, false, &req, "search request too large", "invalid search") {
		return
	}
	q := strings.TrimSpace(req.Q)
	if q == "" || len(q) > 1024 || strings.ContainsRune(q, 0) {
		writeErr(w, http.StatusBadRequest, "invalid query")
		return
	}
	enabled := func() bool { return embedding.Cloud.Ready() && s.workbench.SemanticEnabled() }
	if req.Semantic && (!enabled() || !searchableCloudText(q)) {
		writeErr(w, http.StatusForbidden, "semantic search unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search unavailable")
		return
	}
	if req.Semantic {
		if _, busy := s.searchBusy.LoadOrStore(tc.UserID, true); busy {
			writeErr(w, http.StatusTooManyRequests, "search busy")
			return
		}
		defer s.searchBusy.Delete(tc.UserID)
	}
	idx, err := search.Open(ctx, s.cfg.DataDir, tc.UserID, st)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search index unavailable")
		return
	}
	defer idx.Close()
	scope := map[string]bool{}
	for _, id := range req.Threads {
		scope[id] = true
	}
	inScope := func(thread string) bool { return req.Threads == nil || scope[thread] }
	var hits []search.Hit
	var partial bool
	if req.Semantic {
		allowed := func(d projection.SearchDocument) bool {
			return inScope(d.Thread) && searchableCloudText(d.Text)
		}
		embed := searchEmbedder(enabled)
		hits, partial, err = idx.Semantic(ctx, q, allowed, embed)
	} else {
		hits, err = idx.LexicalThreads(ctx, q, inScope, searchResultLimit)
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "search unavailable")
		return
	}
	result := []search.Hit{}
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.Thread] && inScope(h.Thread) && st.SearchCurrent(h.Thread, h.Turn, h.Revision, req.Semantic) {
			result = append(result, h)
			seen[h.Thread] = true
			if len(result) >= searchResultLimit {
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": result, "partial": partial, "available": enabled()})
}

func searchEmbedder(enabled func() bool) search.EmbedFunc {
	return func(ctx context.Context, texts []string) ([][]float32, error) {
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
				if u.Disabled || u.Role != tenant.RoleAdmin || !s.workbench.BackgroundEnabled(u.ID) {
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
		return err == nil && u != nil && !u.Disabled && u.Role == tenant.RoleAdmin && s.workbench.SemanticEnabled() && s.workbench.BackgroundEnabled(uid)
	}
	st, err := s.proj.StateFor(uid)
	if err != nil {
		return false, 0, err
	}
	idx, err := search.Open(ctx, s.cfg.DataDir, uid, st)
	if err != nil {
		return false, 0, err
	}
	defer idx.Close()
	allowed := func(d projection.SearchDocument) bool {
		return searchableCloudText(d.Text)
	}
	_, more, err := idx.Semantic(ctx, "", allowed, searchEmbedder(enabled))
	return more, idx.Seq, err
}
