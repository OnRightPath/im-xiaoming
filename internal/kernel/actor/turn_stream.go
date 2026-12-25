package actor

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/pkg/askquestion"
)

// turnStream owns the two batchers and their order of shutdown. Cancellation
// also wakes the transport if a permission request could not be published.
type turnStream struct {
	log           turnJournal
	policy        *policy.Gate
	cancel        context.CancelFunc
	batcher       *deltaBatcher
	toolBatcher   *toolEventBatcher
	fullText      lockedBuilder
	mu            sync.Mutex
	writeErr      error
	observedTools []*observedAskTool
	observedByID  map[string]*observedAskTool
}

func newTurnStream(log turnJournal, gate *policy.Gate, cancel context.CancelFunc) *turnStream {
	s := &turnStream{log: log, policy: gate, cancel: cancel, observedByID: map[string]*observedAskTool{}}
	s.batcher = newDeltaBatcher(
		func(chunk string) { s.write(journal.EventTurnTextDelta, journal.TextDelta{Text: chunk}) },
		func(chunk string) { s.write(journal.EventTurnThoughtDelta, journal.TextDelta{Text: chunk}) },
	)
	s.toolBatcher = newToolEventBatcher(func(payload map[string]any) {
		s.batcher.Flush()
		s.write(journal.EventTurnToolEvent, payload)
	})
	return s
}

func (s *turnStream) write(kind journal.EventKind, payload any) {
	if err := s.log.append(kind, payload); err != nil {
		s.mu.Lock()
		if s.writeErr == nil {
			s.writeErr = fmt.Errorf("write %s: %w", kind, err)
		}
		s.mu.Unlock()
		s.cancel()
	}
}

func (s *turnStream) close() error {
	s.toolBatcher.Close()
	s.batcher.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeErr
}

func (s *turnStream) onEvent(ev StreamEvent) {
	switch ev.Type {
	case "text_delta":
		if m, ok := ev.Data.(map[string]string); ok {
			s.fullText.WriteString(m["text"])
			s.batcher.AddText(m["text"])
		}
	case "thought_delta":
		if m, ok := ev.Data.(map[string]string); ok {
			s.batcher.AddThought(m["text"])
		}
	case "tool_call", "tool_update":
		if m, ok := ev.Data.(map[string]any); ok {
			s.mu.Lock()
			recordObservedTool(&s.observedTools, s.observedByID, m)
			s.mu.Unlock()
			s.toolBatcher.Push(m)
		} else {
			s.batcher.Flush()
			s.write(journal.EventTurnToolEvent, ev.Data)
		}
	case "background":
		s.write(journal.EventTurnBackground, struct{}{})
	case "context":
		s.write(journal.EventTurnContextUpdated, ev.Data)
	case "plan":
		s.toolBatcher.Flush()
		s.batcher.Flush()
		s.write(journal.EventTurnPlanUpdated, ev.Data)
	case "permission_request":
		payload := ev.Data
		if m, ok := ev.Data.(map[string]any); ok {
			if s.policy != nil {
				if reqID, _ := m["requestId"].(string); reqID != "" {
					s.policy.AttachApprovalTurn(reqID, s.log.userID, s.log.workspaceID, s.log.threadID, s.log.turnID)
				}
			}
			if s.log.triggeredByUserID != 0 {
				cp := make(map[string]any, len(m)+2)
				for k, v := range m {
					cp[k] = v
				}
				cp["triggeredByUserId"] = s.log.triggeredByUserID
				if s.log.triggeredByName != "" {
					cp["triggeredByName"] = s.log.triggeredByName
				}
				payload = cp
			}
		}
		s.toolBatcher.Flush()
		s.batcher.Flush()
		s.write(journal.EventTurnPermissionAsked, payload)
	}
}

func (s *turnStream) askCards(priorAskToolIDs map[string]bool) []askquestion.Item {
	var askItems []askquestion.Item
	s.mu.Lock()
	for _, ot := range s.observedTools {
		if ot.id != "" && priorAskToolIDs[ot.id] {
			continue
		}
		if askquestion.IsToolName(ot.title, ot.kind) {
			if parsed := askquestion.NormalizeRaw(ot.rawInput); len(parsed) > 0 {
				askItems = append(askItems, parsed...)
			}
		}
	}
	s.mu.Unlock()
	if matches := askquestion.Extract(s.fullText.String()); len(matches) > 0 {
		seenQ := make(map[string]bool, len(askItems))
		for _, it := range askItems {
			seenQ[strings.TrimSpace(it.Question)] = true
		}
		for _, m := range matches {
			if m.Parsed {
				for _, it := range m.Items {
					q := strings.TrimSpace(it.Question)
					if q != "" && seenQ[q] {
						continue
					}
					if q != "" {
						seenQ[q] = true
					}
					askItems = append(askItems, it)
				}
			}
		}
	}
	return askItems
}

type observedAskTool struct {
	id       string
	title    string
	kind     string
	rawInput any
}

func recordObservedTool(list *[]*observedAskTool, byID map[string]*observedAskTool, m map[string]any) {
	id, _ := m["toolCallId"].(string)
	title, _ := m["title"].(string)
	kind, _ := m["kind"].(string)
	rawInput := m["rawInput"]
	if id != "" {
		if existing, ok := byID[id]; ok {
			if title != "" {
				existing.title = title
			}
			if kind != "" {
				existing.kind = kind
			}
			if rawInput != nil {
				existing.rawInput = rawInput
			}
			return
		}
	}
	entry := &observedAskTool{id: id, title: title, kind: kind, rawInput: rawInput}
	*list = append(*list, entry)
	if id != "" {
		byID[id] = entry
	}
}

// priorAskToolIDs returns toolCallIds of ask-question tools that already
// appeared in earlier turns of the same agent in this thread. Antigravity ACP re-emits the
// previous turn's ask_question toolCallId with status="completed" at the start
// of the next turn after the user replies; skipping those IDs prevents the
// answered question card from reappearing on the follow-up turn.
func (r *Runtime) priorAskToolIDs(userID int64, threadID, agentID string) map[string]bool {
	out := map[string]bool{}
	st, err := r.proj.StateFor(userID)
	if err != nil {
		return out
	}
	turns := st.ThreadSnapshot(threadID).Turns
	for _, t := range turns {
		if t.ActorID != agentID {
			continue
		}
		for _, tool := range t.Tools {
			if tool.ToolCallID != "" && askquestion.IsToolName(tool.Title, tool.Kind) {
				out[tool.ToolCallID] = true
			}
		}
	}
	return out
}
