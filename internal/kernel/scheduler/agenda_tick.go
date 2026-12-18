package scheduler

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) indexAgenda(userID int64, state agenda.State) error {
	var entries []store.AgendaDue
	for _, item := range state.Items {
		if item.Deleted || item.Done {
			continue
		}
		for _, action := range item.Actions {
			if !action.Enabled || action.NextAt == nil {
				continue
			}
			entries = append(entries, store.AgendaDue{UserID: userID, ItemID: item.ID, ActionID: action.ID, Revision: action.Revision,
				Key: item.TriggerKey(action), At: action.NextAt.UnixMilli(), LegacyID: item.LegacyID})
		}
	}
	return s.control.IndexAgenda(userID, state.Seq, entries)
}

func (s *Service) reconcileAgenda(now time.Time, boot bool) {
	users, err := s.control.ListUsers()
	if err != nil {
		slog.Warn("agenda reconciliation", "err", err)
		return
	}
	for _, user := range users {
		if user.Disabled {
			continue
		}
		s.migrateJobs(user.ID)
		if exists, err := s.journal.HasAgenda(user.ID); err == nil && !exists {
			continue
		}
		projection, err := s.proj.StateFor(user.ID)
		if err != nil {
			slog.Warn("agenda projection", "err", err)
			continue
		}
		state, _ := projection.AgendaSnapshot()
		for _, history := range state.Runs {
			for _, run := range history {
				if run.Status != "running" || !boot && now.Before(run.ExpiresAt) {
					continue
				}
				s.mu.Lock()
				active := s.activeByRun[run.ID] != nil
				s.mu.Unlock()
				if active {
					continue
				}
				if err := s.finishAgenda(user.ID, *run, execOutcome{status: "uncertain", errText: "运行中断，请核实操作结果后决定是否重试"}); err != nil {
					slog.Warn("agenda recovery", "err", err)
				}
			}
		}
		state, _ = projection.AgendaSnapshot()
		if err := s.indexAgenda(user.ID, state); err != nil {
			slog.Warn("agenda rebuild", "err", err)
		}
	}
	s.lastAgendaCheck = now
}

func (s *Service) tickAgenda(now time.Time, boot bool) int {
	if s.proj == nil || s.journal == nil {
		return 0
	}
	s.agendaMu.Lock()
	defer s.agendaMu.Unlock()
	if boot || !s.lastAgendaCheck.IsZero() && now.Sub(s.lastAgendaCheck) >= 5*time.Minute {
		s.reconcileAgenda(now, boot)
	}
	due, err := s.control.DueAgenda(now)
	if err != nil {
		slog.Warn("agenda due", "err", err)
		return 0
	}
	count := 0
	for _, entry := range due {
		tc, err := s.buildTenantContext(entry.UserID)
		if err != nil {
			continue
		}
		cmd := agenda.Command{ItemID: entry.ItemID, ActionID: entry.ActionID}
		if boot {
			cmd.Operation = "boot"
		}
		receipt, err := s.claimAgenda(tc, cmd, &entry, now)
		if err != nil {
			if errors.Is(err, agenda.ErrConflict) {
				if projection, err := s.proj.StateFor(tc.UserID); err == nil {
					state, _ := projection.AgendaSnapshot()
					_ = s.indexAgenda(tc.UserID, state)
				}
			} else {
				slog.Warn("agenda claim", "item", entry.ItemID, "err", err)
			}
			continue
		}
		if receipt.RunID != "" {
			count++
		}
	}
	return count
}

func (s *Service) claimAgenda(tc *tenant.Context, cmd agenda.Command, due *store.AgendaDue, now time.Time) (agenda.Receipt, error) {
	var claimed *agenda.Run
	var config agenda.Action
	var schedule agenda.Item
	receipt, err := s.writeAgenda(tc.UserID, cmd, func(state agenda.State) (journal.EventKind, agenda.Fact, error) {
		original := state.Items[cmd.ItemID]
		if original == nil || original.Deleted || original.Done {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		item := original.Copy()
		action := item.Action(cmd.ActionID)
		if action == nil {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		if item.LegacyID != "" && !s.control.AgendaOwns(tc.UserID, item.LegacyID) {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		config = *action
		schedule = item
		run := agenda.Run{ID: "run-" + uuid.NewString(), ItemID: item.ID, ActionID: action.ID, Name: action.Name, Version: item.Version, Revision: action.Revision,
			Trigger: "manual", Key: "manual/" + cmd.RequestID, Attempt: 1, Position: -1, StartedAt: now, ExpiresAt: now.Add(time.Duration(action.TimeoutSec) * time.Second), Status: "running"}
		if due != nil {
			if !action.Enabled || action.NextAt == nil || action.NextAt.After(now) || action.NextAt.UnixMilli() != due.At ||
				due.Revision != action.Revision || due.Key != item.TriggerKey(*action) || state.Consumed[due.Key] {
				return "", agenda.Fact{}, agenda.ErrConflict
			}
			run.Key, run.Trigger, run.ScheduledAt, run.Position = due.Key, "scheduled", action.NextAt, action.NextPosition
			if action.ScheduleKind == "relative" {
				if state.Consumed == nil {
					state.Consumed = map[string]bool{}
				}
				state.Consumed[due.Key] = true
			}
			after := now
			if action.ScheduleKind == "relative" && now.Sub(*run.ScheduledAt) < time.Minute {
				after = *run.ScheduledAt
			}
			if err := planAction(item, action, after, state.Consumed); err != nil {
				return "", agenda.Fact{}, err
			}
			if (cmd.Operation == "boot" && action.MisfirePolicy == "skip") || (action.GraceMinutes > 0 && now.Sub(*run.ScheduledAt) > time.Duration(action.GraceMinutes)*time.Minute) {
				run.Status = "skipped"
				run.Summary = "已错过执行时间"
			}
		} else {
			if cmd.Version != item.Version {
				return "", agenda.Fact{}, agenda.ErrConflict
			}
			if cmd.RunID != "" {
				previous := state.FindRun(item.ID, cmd.RunID)
				if previous == nil || previous.ActionID != action.ID || !item.CurrentRun(previous) || previous.Status != "failed" && previous.Status != "cancelled" && previous.Status != "uncertain" {
					return "", agenda.Fact{}, agenda.ErrConflict
				}
				if previous.Status == "uncertain" && cmd.Operation != "confirmed" {
					return "", agenda.Fact{}, fmt.Errorf("%w: 请先核实未执行", policy.ErrInvalidInput)
				}
				run.Key, run.Position, run.ScheduledAt, run.Trigger = previous.Key, previous.Position, previous.ScheduledAt, "retry"
				run.Attempt = previous.Attempt + 1
				for _, prior := range state.Runs[item.ID] {
					if prior.Key == previous.Key && prior.Attempt >= run.Attempt {
						return "", agenda.Fact{}, agenda.ErrConflict
					}
				}
			}
		}
		for _, prior := range state.Runs[item.ID] {
			if prior.ActionID == action.ID && prior.Status == "running" && action.ConcurrencyPolicy != store.ConcurrencyAllow {
				if due == nil {
					return "", agenda.Fact{}, fmt.Errorf("%w: 该动作正在运行", policy.ErrInvalidInput)
				}
				run.Status = "skipped"
				run.Summary = "上次运行尚未结束"
			}
		}
		s.mu.Lock()
		full, closed := s.activeByUser[tc.UserID] >= maxConcurrentRunsPerUser, s.closed
		s.mu.Unlock()
		if closed {
			return "", agenda.Fact{}, errors.New("scheduler closed")
		}
		if full && action.ExecutorKind != "reminder" {
			if due == nil {
				return "", agenda.Fact{}, fmt.Errorf("%w: 请等待其他动作结束", policy.ErrInvalidInput)
			}
			run.Status = "skipped"
			run.Summary = "同时运行的动作已达上限"
		}
		claimed = &run
		fact := agenda.Fact{Run: &run}
		if due != nil {
			fact.Item = &item
		}
		if run.Status == "skipped" || action.ExecutorKind == "reminder" {
			if run.Status == "running" {
				run.Status = "succeeded"
				run.Summary = item.Title + " · " + action.Name
				run.Changed = true
				action.LastSuccess = &now
				fact.Item = &item
			}
			run.FinishedAt = &now
			return journal.EventAgendaRunFinished, fact, nil
		}
		return journal.EventAgendaRunClaimed, fact, nil
	})
	if err == nil && claimed != nil && claimed.Status == "running" {
		s.startAgenda(tc.UserID, schedule, config, *claimed)
	}
	return receipt, err
}

func (s *Service) verifyAgenda(tc *tenant.Context, cmd agenda.Command) (agenda.Receipt, error) {
	return s.writeAgenda(tc.UserID, cmd, func(state agenda.State) (journal.EventKind, agenda.Fact, error) {
		previous := state.FindRun(cmd.ItemID, cmd.RunID)
		if previous == nil || previous.Status != "uncertain" || state.Items[cmd.ItemID].Version != cmd.Version {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		run := *previous
		run.Status = "verified"
		run.Summary = "已由用户核实"
		return journal.EventAgendaRunFinished, agenda.Fact{Run: &run}, nil
	})
}
