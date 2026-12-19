package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

type episodeRequest struct {
	Workspace         string               `json:"workspaceId"`
	Action            string               `json:"action"`
	ID                string               `json:"id"`
	Revision          int                  `json:"revision"`
	Origin            learning.TaskAnchor  `json:"origin"`
	Board             string               `json:"board"`
	Intent            string               `json:"intent"`
	Previous          string               `json:"previous"`
	Topic             string               `json:"topic"`
	Target            learning.TaskAnchor  `json:"target"`
	Rule              *learning.AxisChange `json:"rule"`
	Report            string               `json:"report"`
	Before            uint64               `json:"before"`
	Reply             string               `json:"reply"`
	AgendaID          string               `json:"agendaId"`
	SourceID          string               `json:"sourceId"`
	IncludeHypothesis bool                 `json:"includeHypothesis"`
}

type temporaryEpisode struct {
	record     learning.Episode
	key        practiceKey
	expires    time.Time
	resumedSeq uint64
	check      *learning.AxisCheck
}

type episodeBucket struct {
	sync.Mutex
	items map[string]*temporaryEpisode
}

func (s *Service) episodeScope(user int64) (*episodeBucket, time.Time) {
	now := time.Now().UTC()
	if s.practiceClock != nil {
		now = s.practiceClock()
	}
	b := &s.episodes[uint64(user)%uint64(len(s.episodes))]
	b.Lock()
	if b.items == nil {
		b.items = make(map[string]*temporaryEpisode)
	}
	for id, it := range b.items {
		if !now.Before(it.expires) {
			delete(b.items, id)
		}
	}
	return b, now
}

func validOrigin(st *projection.TenantState, ws string, a learning.TaskAnchor) bool {
	if a.ThreadID != "" {
		th, ok := st.GetThread(a.ThreadID)
		if !ok || th.WorkspaceID != ws {
			return false
		}
	}
	if a.TurnID != "" {
		tid, _, _, ok := st.TurnIdentity(a.TurnID)
		return ok && tid == a.ThreadID && a.Path == "" && a.Line == 0 && a.Version == ""
	}
	if a.Path == "" {
		return a.ThreadID != "" && a.Line == 0 && a.Version == ""
	}
	return validTaskFile(a)
}

func validTaskFile(a learning.TaskAnchor) bool {
	return a.Line >= 0 && len(a.Version) <= 128 && len(a.Path) <= 4096 && filepath.IsLocal(a.Path) && filepath.Clean(a.Path) == a.Path && a.Path != "." && !strings.ContainsRune(a.Path, 0)
}

func episodeFrom(row journal.EpisodeRow) (learning.Episode, error) {
	var e learning.Episode
	err := json.Unmarshal(row.Record, &e)
	if row.Corrected {
		e.Report = "help"
	}
	return e, err
}

func (s *Service) savedEpisode(user int64, ws string, seq uint64, id string) (*learning.Episode, error) {
	if id == "" {
		return nil, nil
	}
	rows, err := s.journal.EpisodePage(user, ws, seq, 0, id, 1)
	if err != nil || len(rows) == 0 || rows[0].Withdrawn {
		return nil, err
	}
	e, err := episodeFrom(rows[0])
	return &e, err
}

func (s *Service) episodeHistory(user int64, ws string, seq, before uint64) (map[string]any, error) {
	rows, err := s.journal.EpisodePage(user, ws, seq, before, "", 33)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"seq": seq}
	if len(rows) > 32 {
		rows = rows[:32]
		result["before"] = rows[31].Seq
	}
	history := make([]learning.EpisodeView, 0, len(rows))
	for _, row := range rows {
		record, err := episodeFrom(row)
		if err != nil {
			return nil, err
		}
		prior, err := s.savedEpisode(user, ws, seq, record.Previous)
		if err != nil {
			return nil, err
		}
		if prior == nil {
			record.Previous = ""
		}
		history = append(history, record.View(prior))
	}
	result["history"] = history
	return result, nil
}

func (s *Service) episodeCommand(requestCtx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p episodeRequest
	if len(raw) > 16384 || decodePayload(raw, &p) != nil || p.Workspace == "" || len(p.Topic) > 240 ||
		len(p.ID) > 64 || len(p.Previous) > 64 {
		return nil, policy.ErrInvalidInput
	}
	b, now := s.episodeScope(tc.UserID)
	defer b.Unlock()
	for range 8 {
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
		key := practiceKey{tc.UserID, ws.ID, ws.CreatedAt}
		if p.Action == "metrics" {
			recent, err := s.recentEpisodes(tc.UserID, ws.ID, seq)
			if err != nil {
				return nil, err
			}
			return map[string]any{"seq": seq, "metrics": learning.MeasureEpisodes(recent, now)}, nil
		}
		if p.Action == "compare" {
			source, err := s.savedEpisode(tc.UserID, ws.ID, seq, p.ID)
			if err != nil {
				return nil, err
			}
			if source == nil {
				return nil, policy.ErrNotFound
			}
			recent, err := s.recentEpisodes(tc.UserID, ws.ID, seq)
			if err != nil {
				return nil, err
			}
			return map[string]any{"seq": seq, "comparisons": learning.EpisodeComparisons(source.Topic, recent)}, nil
		}
		if p.Action == "review" || p.AgendaID != "" {
			state, at := st.AgendaSnapshot()
			if at != seq {
				continue
			}
			item := state.Items[p.AgendaID]
			if item == nil || item.Deleted || item.Source == nil || item.Source.Kind != "learn" || item.Source.WorkspaceID != ws.ID || item.Source.Ref != "episode/v1/"+p.SourceID {
				return nil, policy.ErrNotFound
			}
			source, err := s.savedEpisode(tc.UserID, ws.ID, seq, p.SourceID)
			if err != nil {
				return nil, err
			}
			if source == nil {
				return nil, policy.ErrNotFound
			}
			recent, err := s.recentEpisodes(tc.UserID, ws.ID, seq)
			if err != nil {
				return nil, err
			}
			review := learning.ScheduledReview(*source, recent, now)
			if p.Action == "review" {
				return map[string]any{"seq": seq, "history": []learning.EpisodeView{review}}, nil
			}
			if p.Action != "start" || p.Previous != review.ID {
				return nil, policy.ErrInvalidInput
			}
		}
		if p.Action == "history" {
			return s.episodeHistory(tc.UserID, ws.ID, seq, p.Before)
		}
		it := b.items[p.ID]
		if it != nil && it.key != key {
			return nil, policy.ErrNotFound
		}
		if p.Action == "discard" {
			delete(b.items, p.ID)
			return map[string]any{"ok": true}, nil
		}
		if p.Action == "save" || p.Action == "withdraw" || p.Action == "correct" {
			result, err := s.commitEpisode(tc.UserID, ws.ID, seq, it, p)
			if errors.Is(err, journal.ErrSequenceChanged) {
				continue
			}
			if err == nil {
				delete(b.items, p.ID)
			}
			return result, err
		}
		ctx := learning.LearningContext{Intent: p.Intent, MaterialInDoubt: p.Intent == "clarify"}
		if !slices.Contains([]string{"", "quick", "derive", "check", "clarify", "explore"}, p.Intent) {
			return nil, policy.ErrInvalidInput
		}
		if p.Action == "start" {
			if !validOrigin(st, ws.ID, p.Origin) || p.ID != "" || p.Intent != "" {
				return nil, policy.ErrInvalidInput
			}
			var e = learning.Episode{ID: uuid.NewString(), Origin: p.Origin, Board: p.Board, Created: now, Previous: p.Previous}
			if p.Previous != "" {
				prior, err := s.savedEpisode(tc.UserID, ws.ID, seq, p.Previous)
				if err != nil {
					return nil, err
				}
				if prior == nil || p.Board != "" {
					return nil, policy.ErrNotFound
				}
				ctx.Intent, ctx.Prior = "apply", prior.Attribution()
				e.Topic, e.ResumedAt = prior.Topic, &now
			} else if board, ok := st.GetThread(p.Board); !ok || board.WorkspaceID != ws.ID || board.Kind != "direct" || p.Board == p.Origin.ThreadID {
				return nil, policy.ErrInvalidInput
			}
			active := 0
			for _, item := range b.items {
				if item.key.user == tc.UserID {
					active++
				}
			}
			if active >= 32 {
				return nil, fmt.Errorf("%w: 请先结束其他学习经历", policy.ErrInvalidInput)
			}
			it = &temporaryEpisode{key: key, record: e, resumedSeq: seq}
			b.items[e.ID] = it
		} else {
			if it == nil {
				return nil, fmt.Errorf("%w: 临时学习已结束", policy.ErrNotFound)
			}
			e := &it.record
			if p.Revision != e.Revision {
				return nil, policy.ErrInvalidInput
			}
			switch p.Action {
			case "propose":
				if p.Intent == "" || e.ResumedAt != nil || len(e.Actions) >= 64 {
					return nil, policy.ErrInvalidInput
				}
			case "resume":
				if e.ResumedAt != nil {
					return nil, policy.ErrInvalidInput
				}
				if p.Reply != "" {
					if len(e.Actions) == 1 || len(e.Actions) == 2 {
						method := e.Actions[len(e.Actions)-1]
						if st.CompletedLesson(ws.ID, e.Board, p.Reply, learning.TeachingPrompt(method), it.resumedSeq) {
							e.Method = method
						}
					}
					board, ok := st.GetThread(e.Board)
					if ok && board.WorkspaceID == ws.ID && board.Kind == "direct" {
						q, r, err := st.LatestExchange(requestCtx, e.Board, it.resumedSeq)
						if err == nil && r != nil && r.ID == p.Reply && r.ActorID == board.AgentID &&
							q.WorkspaceID == ws.ID && r.WorkspaceID == ws.ID && strings.Contains(q.Content, "【学习者凭记忆的复述】") {
							e.Hypothesis = learning.RetellHypothesis(q.ID, r.ID, r.Content)
						}
					}
				}
				e.ResumedAt, e.Topic, it.resumedSeq = &now, strings.TrimSpace(p.Topic), seq
				ctx.CanContinue = true
			case "bind":
				if e.ResumedAt == nil || e.Target != nil || !validTaskFile(p.Target) || p.Target.ThreadID != "" || p.Target.TurnID != "" || p.Target.Version == "" {
					return nil, policy.ErrInvalidInput
				}
				content, _, err := s.workspace.ReadFile(tc, ws.Path, p.Target.Path)
				if err != nil {
					return nil, err
				}
				if tenant.FileVersion([]byte(content)) != p.Target.Version {
					return nil, tenant.ErrFileChanged
				}
				if p.Rule != nil {
					check, err := learning.PrepareAxisCheck(content, p.Target.Line, *p.Rule)
					if err != nil {
						return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
					}
					it.check = check
				}
				e.Target, e.Rule = &p.Target, p.Rule
				ctx.CanContinue = true
			default:
				return nil, policy.ErrInvalidInput
			}
		}
		decision := learning.Decide(ctx)
		e := &it.record
		if e.ResumedAt == nil {
			e.Actions = append(slices.Clone(e.Actions), decision.Action)
		}
		e.Revision++
		it.expires = now.Add(time.Hour)
		result := map[string]any{"episode": e.View(nil), "decision": decision}
		if p.Action == "propose" {
			result["prompt"] = learning.TeachingPrompt(decision.Action)
		}
		return result, nil
	}
	return nil, journal.ErrSequenceChanged
}

func (s *Service) commitEpisode(user int64, ws string, seq uint64, it *temporaryEpisode, p episodeRequest) (map[string]any, error) {
	if !safeIdentRe.MatchString(p.ID) {
		return nil, policy.ErrInvalidInput
	}
	rows, err := s.journal.EpisodePage(user, ws, seq, 0, p.ID, 1)
	if err != nil {
		return nil, err
	}
	fact := map[string]any{"action": p.Action, "id": p.ID}
	result := map[string]any{"ok": true, "seq": seq}
	if p.Action == "save" {
		if len(rows) > 0 {
			var original learning.Episode
			if rows[0].Withdrawn || json.Unmarshal(rows[0].Record, &original) != nil || (original.Hypothesis != nil) != p.IncludeHypothesis || original.Report != p.Report || original.Topic != strings.TrimSpace(p.Topic) || original.Revision != p.Revision {
				return nil, policy.ErrInvalidInput
			}
			return result, nil
		}
		if it == nil {
			return nil, policy.ErrNotFound
		}
		e := it.record
		topic := strings.TrimSpace(p.Topic)
		if e.ResumedAt == nil || e.Revision != p.Revision || topic == "" || !slices.Contains([]string{"unknown", "self", "help"}, p.Report) {
			return nil, policy.ErrInvalidInput
		}
		if e.Previous != "" {
			prior, err := s.savedEpisode(user, ws, seq, e.Previous)
			if err != nil {
				return nil, err
			}
			if prior == nil || prior.Topic != topic {
				return nil, policy.ErrInvalidInput
			}
		}
		if !p.IncludeHypothesis {
			e.Hypothesis = nil
		} else if e.Hypothesis == nil {
			return nil, policy.ErrInvalidInput
		}
		if e.Target != nil && e.First == nil {
			return nil, policy.ErrInvalidInput
		}
		e.Report, e.Topic = p.Report, topic
		fact["record"] = e
	} else {
		if len(rows) == 0 {
			return nil, policy.ErrNotFound
		}
		if rows[0].Withdrawn || p.Action == "correct" && rows[0].Corrected {
			return result, nil
		}
	}
	ev, err := s.journal.AppendAtSeq(user, seq, journal.BatchEvent{WorkspaceID: ws, Kind: journal.EventLearnEpisodeChanged, Payload: fact})
	if err != nil {
		return nil, err
	}
	result["seq"] = ev.Seq
	return result, nil
}

// Called only after the original version-checked canvas write and its journal
// append succeeded. Losing learning context must never turn a save into an error.
func (s *Service) observeEpisodeWrite(tc *tenant.Context, ev journal.Event, id, path, base, content string) *learning.EpisodeView {
	b, now := s.episodeScope(tc.UserID)
	defer b.Unlock()
	it := b.items[id]
	if it == nil || it.key.user != tc.UserID || it.key.workspace != ev.WorkspaceID {
		return nil
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil
	}
	ws, _, ok := st.PracticeScope(ev.WorkspaceID)
	if !ok || ws.CreatedAt != it.key.created {
		return nil
	}
	e := &it.record
	if e.Target == nil || e.Target.Path != path || it.resumedSeq >= ev.Seq {
		return nil
	}
	if e.First == nil {
		uncertain, err := s.journal.EpisodeInterference(tc.UserID, ws.ID, path, it.resumedSeq, ev.Seq)
		first := &learning.Attempt{Seq: ev.Seq, At: now, Version: tenant.FileVersion([]byte(content)), Result: "unknown", Uncertain: err != nil || uncertain || base != e.Target.Version}
		if it.check != nil && base == e.Target.Version {
			first.Result = it.check.Verify(content)
		}
		e.First = first
		e.Revision++
		it.expires = now.Add(time.Hour)
	}
	v := e.View(nil)
	return &v
}

func (s *Service) recentEpisodes(user int64, ws string, seq uint64) ([]learning.Episode, error) {
	rows, err := s.journal.EpisodePage(user, ws, seq, 0, "", 256)
	if err != nil {
		return nil, err
	}
	recent := make([]learning.Episode, 0, len(rows))
	for _, row := range rows {
		e, err := episodeFrom(row)
		if err != nil {
			return nil, err
		}
		recent = append(recent, e)
	}
	return recent, nil
}
