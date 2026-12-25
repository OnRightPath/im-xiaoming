package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
)

const (
	maxBtwBodyBytes     = 256 * 1024
	maxBtwQuestionRunes = 16000
	maxBtwPerUser       = 2
)

type btwAskRequest struct {
	OwnerUserID int64                     `json:"ownerUserId"`
	ThreadID    string                    `json:"threadId"`
	WorkspaceID string                    `json:"workspaceId"`
	Question    string                    `json:"question"`
	History     []actor.BtwHistoryMessage `json:"history"`
	AgentID     string                    `json:"agentId"`
	Model       string                    `json:"model"`
}

func (s *Server) acquireBtwSlot(userID int64) bool {
	s.btwMu.Lock()
	defer s.btwMu.Unlock()
	if s.btwActive == nil {
		s.btwActive = make(map[int64]int)
	}
	if s.btwActive[userID] >= maxBtwPerUser {
		return false
	}
	s.btwActive[userID]++
	return true
}

func (s *Server) releaseBtwSlot(userID int64) {
	s.btwMu.Lock()
	defer s.btwMu.Unlock()
	if s.btwActive[userID] <= 1 {
		delete(s.btwActive, userID)
	} else {
		s.btwActive[userID]--
	}
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, eventName string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, string(b))
	if flusher != nil {
		flusher.Flush()
	}
}

// HandleBtwAsk serves POST /api/btw/ask as an ephemeral, zero-tool, zero-pollution SSE stream.
// Pre-stream validation returns standard JSON 400/403/404/429 responses.
func (s *Server) HandleBtwAsk(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req btwAskRequest
	if !decodeJSONBody(w, r, maxBtwBodyBytes, false, &req, "request body too large", "invalid json") {
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" {
		writeErr(w, http.StatusBadRequest, "question required")
		return
	}
	if utf8.RuneCountInString(req.Question) > maxBtwQuestionRunes {
		writeErr(w, http.StatusBadRequest, "question too long")
		return
	}

	ownerID := tc.UserID
	if req.OwnerUserID > 0 && req.OwnerUserID != tc.UserID {
		ownerID = req.OwnerUserID
	}

	// Authorize read access to the referenced thread or workspace (supports own, collaborate, AND view!).
	tid := strings.TrimSpace(req.ThreadID)
	wsID := strings.TrimSpace(req.WorkspaceID)
	if tid != "" {
		st, err := s.proj.StateFor(ownerID)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		th, ok := st.GetThread(tid)
		if !ok || th.ScheduledJobID != "" {
			writeErr(w, http.StatusNotFound, "thread not found")
			return
		}
		if ownerID != tc.UserID {
			if _, _, allowed := s.authorizeCrossTenantThread(ownerID, tc, st, th); !allowed {
				writeErr(w, http.StatusForbidden, "forbidden")
				return
			}
		}
	} else if wsID != "" && ownerID != tc.UserID {
		if s.shares == nil || s.shares.WorkspacePermission(ownerID, wsID, tc.UserID) == "" || !s.isOwnerWorkspaceShareable(ownerID, nil, wsID) {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
	}

	// Pre-flight verify callable non-isolated agent, allowed model, and caller's 2h/24h quota.
	ag, model, effort, err := s.actor.ResolveBtwAgent(tc, req.AgentID, req.Model)
	if err != nil {
		writeDomainErr(w, err)
		return
	}

	// Enforce per-user concurrency cap (2 in-flight /btw requests).
	if !s.acquireBtwSlot(tc.UserID) {
		writeErr(w, http.StatusTooManyRequests, "同时最多进行 2 个私密 /btw 提问，请等待上一个完成")
		return
	}
	defer s.releaseBtwSlot(tc.UserID)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	writeSSEEvent(w, flusher, "meta", map[string]any{
		"agentId":   ag.ID,
		"agentName": ag.Name,
		"model":     model,
	})

	res, runErr := s.actor.RunBtw(r.Context(), tc, actor.BtwRequest{
		OwnerUserID: ownerID,
		ThreadID:    tid,
		WorkspaceID: wsID,
		Question:    req.Question,
		History:     req.History,
		Agent:       ag,
		Model:       model,
		Effort:      effort,
	}, func(delta string) {
		writeSSEEvent(w, flusher, "delta", map[string]string{"text": delta})
	})
	if runErr != nil {
		status, msg := classifyDomainErr(runErr)
		writeSSEEvent(w, flusher, "error", map[string]any{
			"error": msg,
			"code":  status,
		})
		return
	}
	writeSSEEvent(w, flusher, "done", res)
}
