package scheduler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) migrateJobs(userID int64) {
	jobs, err := s.control.AgendaTransfers(userID)
	if err != nil {
		slog.Warn("agenda migration", "err", err)
		return
	}
	for _, job := range jobs {
		if job.Phase == "legacy" {
			continue
		}
		if err := s.migrateJob(userID, job.ID); err != nil {
			slog.Warn("agenda transfer paused", "id", job.ID, "err", err)
		}
	}
}

func (s *Service) migrateJob(userID int64, jobID string) error {
	job, phase, err := s.control.FreezeScheduledJob(userID, jobID)
	if err != nil || job == nil || phase == "legacy" || phase == "agenda" {
		return err
	}
	if phase == "returning" {
		return s.restoreJob(userID, jobID)
	}
	itemID := "item-" + job.ID
	if job.Enabled && job.NextRunAt == nil {
		return errors.New("enabled job missing cursor")
	}
	action := agenda.Action{ID: "act-" + job.ID, Name: job.Name, Enabled: job.Enabled, ExecutorKind: job.ExecutorKind,
		WorkspaceID: job.WorkspaceID, Payload: job.PayloadJSON, ScheduleKind: job.ScheduleKind, CronExpr: job.CronExpr,
		Timezone: job.Timezone, IntervalSec: job.IntervalSec, RunAt: job.RunAt, TimeoutSec: job.TimeoutSec,
		ConcurrencyPolicy: job.ConcurrencyPolicy, MisfirePolicy: job.MisfirePolicy, Revision: 1, NextAt: job.NextRunAt, NextPosition: -1}
	if job.ExecutorKind == store.ExecutorKindAgentTurn {
		var agent store.AgentTurnPayload
		if err := json.Unmarshal(action.Payload, &agent); err != nil {
			return err
		}
		agent.ThreadID = ""
		action.Payload, _ = json.Marshal(agent)
	}
	if action.NextAt != nil {
		before := action.NextAt.Add(-time.Second)
		if action.ScheduleKind == store.ScheduleKindInterval {
			before = action.NextAt.Add(-time.Duration(action.IntervalSec) * time.Second)
		}
		shadow, err := ComputeNextRun(action.ScheduleKind, action.CronExpr, action.IntervalSec, action.RunAt, action.Timezone, before)
		if err != nil || shadow == nil || shadow.Unix() != action.NextAt.Unix() {
			return errors.New("schedule cursor mismatch")
		}
	}
	history, err := s.control.ListScheduledRunsForJob(userID, job.ID, 50)
	if err != nil {
		return err
	}
	for _, run := range history {
		if run.Status == store.RunStatusSucceeded {
			action.LastSuccess = run.FinishedAt
			break
		}
	}
	item := agenda.Item{ID: itemID, Title: job.Name, Description: job.Description, Owner: "assistant", LegacyID: job.ID, Version: 1,
		UpdatedAt: job.UpdatedAt, Schedule: agenda.Schedule{Timezone: job.Timezone, Every: 1}, Actions: []agenda.Action{action}}
	_, err = s.writeAgenda(userID, agenda.Command{}, func(state agenda.State) (journal.EventKind, agenda.Fact, error) {
		if existing := state.Items[itemID]; existing != nil {
			if existing.LegacyID != job.ID {
				return "", agenda.Fact{}, agenda.ErrConflict
			}
			return "", agenda.Fact{}, nil
		}
		return journal.EventAgendaItemImported, agenda.Fact{Item: &item}, nil
	})
	if err != nil {
		return err
	}
	return s.control.TransferScheduledJob(userID, jobID, "frozen", "agenda")
}

func (s *Service) ReturnScheduledJob(tc *tenant.Context, itemID string, version int) error {
	if tc == nil {
		return tenant.ErrUnauthenticated
	}
	s.agendaMu.Lock()
	defer s.agendaMu.Unlock()
	projection, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return err
	}
	state, _ := projection.AgendaSnapshot()
	item := state.Items[itemID]
	if item == nil || item.Deleted || item.LegacyID == "" || item.Version != version {
		return agenda.ErrConflict
	}
	if item.Done || item.Schedule.Slot.Primary() != "" || item.ParentID != "" || len(item.Actions) != 1 ||
		item.Actions[0].ScheduleKind == "relative" || item.Actions[0].Watch || item.Actions[0].ExecutorKind == "reminder" || item.Actions[0].GraceMinutes != 0 {
		return policy.ErrInvalidInput
	}
	for _, child := range state.Items {
		if child.ParentID == itemID && !child.Deleted {
			return policy.ErrInvalidInput
		}
	}
	for _, run := range state.Runs[item.ID] {
		if run.Pending() {
			return agenda.ErrConflict
		}
	}
	if err := s.control.TransferScheduledJob(tc.UserID, item.LegacyID, "agenda", "returning"); err != nil {
		return err
	}
	return s.restoreJob(tc.UserID, item.LegacyID)
}

func (s *Service) restoreJob(userID int64, jobID string) error {
	var job *store.ScheduledJobRecord
	_, err := s.writeAgenda(userID, agenda.Command{}, func(state agenda.State) (journal.EventKind, agenda.Fact, error) {
		original := state.Items["item-"+jobID]
		if original == nil || original.LegacyID != jobID || len(original.Actions) != 1 {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		item := original.Copy()
		job = actionJob(userID, item, item.Actions[0])
		job.ID, job.Name = jobID, item.Title
		if item.Deleted {
			return "", agenda.Fact{}, nil
		}
		item.Deleted = true
		item.Version++
		return journal.EventAgendaItemReturned, agenda.Fact{Item: &item}, nil
	})
	if err != nil {
		return err
	}
	return s.control.RestoreScheduledJob(job)
}
