package workbench

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

type practiceRequest struct {
	Workspace string   `json:"workspaceId"`
	Action    string   `json:"action"`
	ID        string   `json:"id"`
	IDs       []string `json:"ids"`
	Operation string   `json:"operation"`
	LastStep  string   `json:"lastStep"`
	Topic     string   `json:"topic"`
	Value     string   `json:"value"`
	External  bool     `json:"external"`
	Before    uint64   `json:"before"`
	AgendaID  string   `json:"agendaId"`
}

type practiceKey struct {
	user      int64
	workspace string
	created   time.Time
}
type temporaryPractice struct {
	request      practiceRequest
	record       learning.Record
	reason       string
	expires      time.Time
	reviewState  [32]byte
	prior        []learning.View
	reviewSource string
	saved        bool
}
type practiceBucket struct {
	sync.Mutex
	scopes map[practiceKey]map[string]*temporaryPractice
}
type practiceCache [32]practiceBucket

func validPracticeAgenda(item *agenda.Item, workspace, sourceID string) bool {
	return sourceID != "" && item != nil && !item.Deleted && item.Source != nil && item.Source.Kind == "learn" && item.Source.WorkspaceID == workspace && item.Source.Ref == "goal/v1/"+sourceID
}

func (b *practiceBucket) scope(key practiceKey, now time.Time) map[string]*temporaryPractice {
	if b.scopes == nil {
		b.scopes = make(map[practiceKey]map[string]*temporaryPractice)
	}
	for k, items := range b.scopes {
		for id, item := range items {
			if !item.expires.After(now) {
				delete(items, id)
			}
		}
		if len(items) == 0 {
			delete(b.scopes, k)
		}
	}
	if b.scopes[key] == nil {
		b.scopes[key] = make(map[string]*temporaryPractice)
	}
	return b.scopes[key]
}

func practiceHistory(rows []journal.PracticeRow) ([]learning.View, error) {
	views := make([]learning.View, 0, len(rows))
	for _, row := range rows {
		if row.Withdrawn {
			continue
		}
		var r learning.Record
		if err := json.Unmarshal(row.Record, &r); err != nil {
			return nil, err
		}
		if row.Assisted {
			for i := range r.Steps {
				if r.Steps[i].Kind == "submit" {
					r.Steps[i].External = true
				}
			}
		}
		v, err := learning.Assess(r)
		if err != nil {
			continue
		} // retired rubric, never infer from it
		v.Saved = true
		views = append(views, v)
	}
	slices.SortStableFunc(views, func(a, b learning.View) int { return b.Latest().Compare(a.Latest()) })
	now := time.Now().UTC()
	for i := range views {
		views[i].Next = learning.Next(views[i:], now)
	}
	return views, nil
}

func (s *Service) reviewContext(userID int64, workspace string, seq uint64, sourceID string) (*learning.View, []learning.View, [32]byte, error) {
	var empty [32]byte
	source, err := s.journal.PracticePage(userID, workspace, seq, 0, sourceID, 1)
	if err != nil {
		return nil, nil, empty, err
	}
	views, err := practiceHistory(source)
	if err != nil {
		return nil, nil, empty, err
	}
	if len(views) != 1 {
		return nil, nil, empty, policy.ErrNotFound
	}
	rows, err := s.journal.PracticeGoalPage(userID, workspace, seq, learning.TopicsForGoal(learning.Goal(views[0].Task.Topic)), 32)
	if err != nil {
		return nil, nil, empty, err
	}
	history, err := practiceHistory(rows)
	if err != nil {
		return nil, nil, empty, err
	}
	encoded, err := json.Marshal(struct {
		Source []journal.PracticeRow
		Rows   []journal.PracticeRow
	}{source, rows})
	if err != nil {
		return nil, nil, empty, err
	}
	return &views[0], history, sha256.Sum256(encoded), nil
}

func (s *Service) practiceCommand(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p practiceRequest
	if err := decodePayload(raw, &p); err != nil || p.Workspace == "" || len(p.Value) > 256 || len(p.ID) > 64 || len(p.Topic) > 64 || len(p.LastStep) > 64 || len(p.AgendaID) > 128 {
		return nil, policy.ErrInvalidInput
	}
	if len(p.IDs) > 32 || p.Action != "discard" && len(p.IDs) != 0 {
		return nil, policy.ErrInvalidInput
	}
	if p.Action != "history" && !safeIdentRe.MatchString(p.Operation) {
		return nil, policy.ErrInvalidInput
	}
	b := &s.practice[uint64(tc.UserID)%uint64(len(s.practice))]
	b.Lock()
	defer b.Unlock()
	for tries := 0; tries < 8; tries++ {
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		ws, seq, ok := st.PracticeScope(p.Workspace)
		if !ok {
			return nil, policy.ErrNotFound
		}
		if _, _, err = s.policy.AuthorizeWorkspacePath(tc, ws.Path, ""); err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		if s.practiceClock != nil {
			now = s.practiceClock()
		}
		live := b.scope(practiceKey{tc.UserID, p.Workspace, ws.CreatedAt}, now)
		item := live[p.ID]
		for _, active := range live {
			if len(active.prior) == 0 {
				continue
			}
			filtered := active.prior[:0]
			for _, previous := range active.prior {
				if previous.Saved {
					rows, err := s.journal.PracticePage(tc.UserID, ws.ID, seq, 0, previous.Task.ID, 1)
					if err != nil {
						return nil, err
					}
					views, err := practiceHistory(rows)
					if err != nil {
						return nil, err
					}
					if len(views) != 0 {
						filtered = append(filtered, views[0])
					}
				} else if parent := live[previous.Task.ID]; parent != nil {
					view, err := learning.Assess(parent.record)
					if err != nil {
						return nil, err
					}
					filtered = append(filtered, view)
				}
			}
			active.prior = filtered
		}
		if item != nil && item.request.AgendaID != "" && p.Action != "discard" && p.Action != "withdraw" && p.Action != "correct" {
			state, at := st.AgendaSnapshot()
			if at != seq {
				continue
			}
			if !validPracticeAgenda(state.Items[item.request.AgendaID], ws.ID, item.reviewSource) {
				delete(live, p.ID)
				return nil, policy.ErrNotFound
			}
			_, _, current, err := s.reviewContext(tc.UserID, ws.ID, seq, item.reviewSource)
			if err != nil || current != item.reviewState {
				delete(live, p.ID)
				if err != nil {
					return nil, err
				}
				return nil, fmt.Errorf("%w: 学习记录已变化，请重新打开复习", policy.ErrInvalidInput)
			}
		}
		switch p.Action {
		case "lesson":
			return s.practiceLesson(tc.UserID, ws.ID, seq, p, item)
		case "submit", "hint", "example", "reveal", "ask":
			if item == nil {
				return nil, fmt.Errorf("%w: 临时练习已结束，请换一题", policy.ErrNotFound)
			}
			saved, err := s.journal.PracticePage(tc.UserID, ws.ID, seq, 0, p.ID, 1)
			if err != nil {
				return nil, err
			}
			if len(saved) != 0 {
				return nil, fmt.Errorf("%w: 这次练习已经保存，请换一题", policy.ErrInvalidInput)
			}
			r, err := item.record.Add(learning.Step{Kind: p.Action, At: now, ID: p.Operation, Value: p.Value, External: p.External})
			if err != nil {
				return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
			}
			var history []learning.View
			if p.Action == "submit" && len(r.Steps) == 1 {
				rows, err := s.journal.PracticeTimeline(tc.UserID, ws.ID, seq, r.Topic, 256)
				if err != nil {
					return nil, err
				}
				history, err = practiceHistory(rows)
				if err != nil {
					return nil, err
				}
			}
			item.record = r
			item.expires = now.Add(time.Hour)
			result, err := practiceResponse(item)
			if err == nil && len(r.Steps) == 1 {
				view := result["practice"].(learning.View)
				view.Coaching = learning.Coach(view, history)
				result["seq"] = seq
				result["practice"] = view
			}
			return result, err
		case "discard":
			delete(live, p.ID)
			for _, id := range p.IDs {
				delete(live, id)
			}
			return map[string]any{"ok": true}, nil
		case "history", "start":
			rows, err := s.journal.PracticeActivePage(tc.UserID, p.Workspace, seq, p.Before, 32)
			if err != nil {
				return nil, err
			}
			history, err := practiceHistory(rows)
			if err != nil {
				return nil, err
			}
			if p.Action == "history" {
				out := map[string]any{"history": history, "seq": seq}
				if len(rows) == 32 {
					out["before"] = rows[31].Seq
				}
				return out, nil
			}
			if p.Before != 0 {
				return nil, policy.ErrInvalidInput
			}
			if item != nil && item.request.AgendaID != "" {
				p.AgendaID = item.request.AgendaID
			}
			var reviewState [32]byte
			if p.AgendaID != "" && item == nil {
				state, at := st.AgendaSnapshot()
				if at != seq {
					continue
				}
				if !validPracticeAgenda(state.Items[p.AgendaID], ws.ID, p.ID) || p.Topic != "" {
					return nil, policy.ErrNotFound
				}
			}
			var basis *learning.View
			if p.AgendaID != "" && item == nil {
				basis, history, reviewState, err = s.reviewContext(tc.UserID, ws.ID, seq, p.ID)
				if err != nil {
					return nil, err
				}
			} else if p.ID != "" {
				if item != nil {
					reviewState = item.reviewState
					v, err := learning.Assess(item.record)
					if err != nil {
						return nil, err
					}
					if item.request.AgendaID != "" {
						rows, err := s.journal.PracticePage(tc.UserID, ws.ID, seq, 0, item.record.ID, 1)
						if err != nil {
							return nil, err
						}
						if len(rows) > 0 {
							views, err := practiceHistory(rows)
							if err != nil {
								return nil, err
							}
							if len(views) == 0 {
								return nil, policy.ErrNotFound
							}
							v = views[0]
						}
					}
					basis = &v
				} else {
					lookup, err := s.journal.PracticePage(tc.UserID, ws.ID, seq, 0, p.ID, 1)
					if err != nil {
						return nil, err
					}
					records, err := practiceHistory(lookup)
					if err != nil {
						return nil, err
					}
					if len(records) == 0 {
						return nil, policy.ErrNotFound
					}
					basis = &records[0]
				}
			}
			reviewSource := p.ID
			if item != nil && item.request.AgendaID != "" {
				reviewSource = item.reviewSource
			}
			result, err := startPractice(live, p, history, basis, now, reviewState, reviewSource, func(t learning.Task) (bool, error) {
				for _, fingerprint := range t.ComparableFingerprints() {
					seen, err := s.journal.PracticeSeen(tc.UserID, ws.ID, seq, fingerprint)
					if err != nil || seen {
						return seen, err
					}
				}
				return false, nil
			})
			if err != nil {
				return nil, err
			}
			if view, ok := result["practice"].(learning.View); ok {
				fresh := live[view.Task.ID]
				if fresh.record.Created.Equal(now) {
					rows, err := s.journal.PracticeTimeline(tc.UserID, ws.ID, seq, view.Task.Topic, 1)
					if err != nil {
						delete(live, view.Task.ID)
						return nil, err
					}
					prev, err := practiceHistory(rows)
					if err != nil {
						delete(live, view.Task.ID)
						return nil, err
					}
					if len(prev) > 0 {
						fresh.record.Link(prev[0])
					}
				}
			}
			return result, nil
		case "save", "correct", "withdraw":
			if p.ID == "" {
				return nil, policy.ErrInvalidInput
			}
			rows, err := s.journal.PracticePage(tc.UserID, ws.ID, seq, 0, p.ID, 1)
			if err != nil {
				return nil, err
			}
			fact := map[string]any{"action": p.Action, "id": p.ID}
			if len(rows) > 0 {
				row := rows[0]
				if row.Withdrawn && p.Action != "withdraw" {
					return nil, policy.ErrNotFound
				}
				if row.Withdrawn || p.Action == "save" || p.Action == "correct" && row.Assisted {
					return map[string]any{"ok": true, "seq": seq}, nil
				}
			} else {
				if p.Action != "save" || item == nil {
					return nil, policy.ErrNotFound
				}
				v, err := learning.Assess(item.record)
				if err != nil || !v.Submitted() {
					return nil, policy.ErrInvalidInput
				}
				if v.Steps[len(v.Steps)-1].ID != p.LastStep {
					return nil, fmt.Errorf("%w: 作答已发生变化，请重新查看后保存", policy.ErrInvalidInput)
				}
				fact["record"] = item.record
				fact["fingerprint"] = v.Task.Fingerprint()
			}
			ev, err := s.journal.AppendAtSeq(tc.UserID, seq, journal.BatchEvent{Kind: journal.EventLearnPracticeChanged, WorkspaceID: ws.ID, Payload: fact})
			if errors.Is(err, journal.ErrSequenceChanged) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if item != nil && item.request.AgendaID != "" && p.Action == "save" {
				item.saved = true
				_, _, current, err := s.reviewContext(tc.UserID, ws.ID, ev.Seq, item.reviewSource)
				if err != nil {
					return nil, err
				}
				item.reviewState = current
			} else {
				delete(live, p.ID)
			}
			return map[string]any{"ok": true, "seq": ev.Seq}, nil
		default:
			return nil, policy.ErrInvalidInput
		}
	}
	return nil, journal.ErrSequenceChanged
}

func practiceResponse(t *temporaryPractice) (map[string]any, error) {
	v, err := learning.Assess(t.record)
	if err != nil {
		return nil, err
	}
	v.Task.Reason = t.reason
	v.Saved = t.saved
	v.Next = learning.Next(append([]learning.View{v}, t.prior...), time.Now().UTC())
	return map[string]any{"practice": v}, nil
}

func startPractice(live map[string]*temporaryPractice, p practiceRequest, history []learning.View, basis *learning.View, now time.Time, reviewState [32]byte, reviewSource string, previouslySeen func(learning.Task) (bool, error)) (map[string]any, error) {
	for id, t := range live {
		if p.AgendaID != "" && t.request.AgendaID == p.AgendaID && t.request.ID == p.ID && t.reviewState != reviewState {
			delete(live, id)
			continue
		}
		if t.request.Operation == p.Operation {
			if t.request.ID != p.ID || t.request.Topic != p.Topic || t.request.AgendaID != p.AgendaID {
				return nil, policy.ErrInvalidInput
			}
			return practiceResponse(t)
		}
		if p.AgendaID != "" && t.request.AgendaID == p.AgendaID && t.request.ID == p.ID {
			return practiceResponse(t)
		}
	}
	d := learning.Decision{Topic: p.Topic, Strategy: "start", Reason: "保留题目约定，先试着自己判断。"}
	var prior []learning.View
	if basis != nil {
		same := []learning.View{*basis}
		seen := map[string]bool{basis.Task.ID: true}
		if parent := live[basis.Task.ID]; parent != nil {
			for _, view := range parent.prior {
				if !seen[view.Task.ID] && learning.Goal(view.Task.Topic) == learning.Goal(basis.Task.Topic) {
					same = append(same, view)
					seen[view.Task.ID] = true
				}
			}
		}
		for _, v := range history {
			if !seen[v.Task.ID] && learning.Goal(v.Task.Topic) == learning.Goal(basis.Task.Topic) {
				same = append(same, v)
				seen[v.Task.ID] = true
			}
		}
		if p.AgendaID != "" {
			slices.SortStableFunc(same, func(a, b learning.View) int { return b.Latest().Compare(a.Latest()) })
		}
		d = learning.Next(same, now)
		if p.Topic != "" {
			d = learning.Decision{Topic: basis.Task.Topic, Strategy: "variant", Reason: "换一组条件，重新判断。"}
		}
		if d.Topic == "" {
			return map[string]any{"stop": d.Reason}, nil
		}
		prior = same
	}
	if len(live) >= 32 {
		var oldest *temporaryPractice
		for _, t := range live {
			if oldest == nil || t.expires.Before(oldest.expires) {
				oldest = t
			}
		}
		delete(live, oldest.record.ID)
	}
	var r learning.Record
	choiceSeed := 2 + rand.IntN(999998)
	for attempt := 0; attempt < 8; attempt++ {
		var err error
		seed := 2 + rand.IntN(999998)
		if learning.Goal(d.Topic) == "research" {
			seed = choiceSeed ^ attempt
		}
		r, err = learning.Select(uuid.NewString(), d, seed, now)
		if err != nil {
			return nil, policy.ErrInvalidInput
		}
		task, _ := r.Exercise()
		r.Repeat, err = previouslySeen(task.Task)
		if err != nil {
			return nil, err
		}
		for _, t := range live {
			prev, _ := t.record.Exercise()
			if prev.Fingerprint() == task.Fingerprint() {
				r.Repeat = true
				break
			}
		}
		fixed := d.Strategy == "rotate" || d.Strategy == "contrast" || d.Strategy == "start" && d.Topic == "axes"
		if !r.Repeat || fixed || task.Format == "choice" && attempt == 1 {
			break
		}
	}
	if r.Repeat && basis != nil && learning.Goal(d.Topic) == "research" {
		return map[string]any{"stop": "这组例子都练过了。可以先到这里，或向当前 Agent 询问新情境。"}, nil
	}
	t := &temporaryPractice{request: p, record: r, reason: d.Reason, expires: now.Add(time.Hour), reviewState: reviewState, reviewSource: reviewSource, prior: prior}
	live[r.ID] = t
	return practiceResponse(t)
}
