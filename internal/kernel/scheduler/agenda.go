package scheduler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type agendaUpdate func(agenda.State) (journal.EventKind, agenda.Fact, error)

func (s *Service) writeAgenda(userID int64, cmd agenda.Command, update agendaUpdate) (agenda.Receipt, error) {
	for attempt := 0; attempt < 12; attempt++ {
		projection, err := s.proj.StateFor(userID)
		if err != nil {
			return agenda.Receipt{}, err
		}
		state, seq := projection.AgendaSnapshot()
		if receipt, ok := state.Requests[cmd.RequestID]; ok && cmd.RequestID != "" {
			if receipt.RequestHash != cmd.RequestHash {
				return agenda.Receipt{}, agenda.ErrConflict
			}
			return receipt, nil
		}
		kind, fact, err := update(state)
		if err != nil || kind == "" {
			return agenda.Receipt{}, err
		}
		fact.RequestID, fact.RequestHash = cmd.RequestID, cmd.RequestHash
		event, err := s.journal.AppendAtSeq(userID, seq, journal.BatchEvent{Kind: kind, ActorID: "agenda", Payload: fact})
		if errors.Is(err, journal.ErrSequenceChanged) {
			continue
		}
		if err != nil {
			return agenda.Receipt{}, err
		}
		if fact.Item != nil {
			state.Apply(event.Seq, fact)
			if err := s.indexAgenda(userID, state); err != nil {
				slog.Warn("agenda index pending rebuild", "user", userID, "err", err)
			}
		}
		return fact.Receipt(), nil
	}
	return agenda.Receipt{}, agenda.ErrConflict
}

func (s *Service) AgendaCommand(tc *tenant.Context, kind string, cmd agenda.Command) (agenda.Receipt, error) {
	if tc == nil {
		return agenda.Receipt{}, tenant.ErrUnauthenticated
	}
	if strings.TrimSpace(cmd.RequestID) == "" || len(cmd.RequestID) > 128 {
		return agenda.Receipt{}, fmt.Errorf("%w: requestId required", policy.ErrInvalidInput)
	}
	if kind == "agenda.run" && cmd.RunID != "" || kind == "agenda.retry" && cmd.RunID == "" {
		return agenda.Receipt{}, policy.ErrInvalidInput
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		return agenda.Receipt{}, policy.ErrInvalidInput
	}
	cmd.RequestHash = fmt.Sprintf("%x", sha256.Sum256(append(data, kind...)))
	s.agendaMu.Lock()
	defer s.agendaMu.Unlock()
	if kind == "agenda.run" || kind == "agenda.retry" {
		return s.claimAgenda(tc, cmd, nil, time.Now().UTC())
	}
	if kind == "agenda.verify" {
		return s.verifyAgenda(tc, cmd)
	}
	now := time.Now().UTC()
	var invalidated []string
	receipt, err := s.writeAgenda(tc.UserID, cmd, func(state agenda.State) (journal.EventKind, agenda.Fact, error) {
		previous := state.Items[cmd.ItemID]
		if previous == nil || previous.Deleted {
			if cmd.ItemID != "" || kind != "agenda.save" || cmd.Version != 0 {
				return "", agenda.Fact{}, policy.ErrNotFound
			}
		} else if previous.LegacyID != "" && !s.control.AgendaOwns(tc.UserID, previous.LegacyID) {
			return "", agenda.Fact{}, store.ErrAgendaOwned
		} else if cmd.Version != previous.Version {
			return "", agenda.Fact{}, agenda.ErrConflict
		}
		item, err := state.Edit(kind, cmd, now)
		if err != nil {
			return "", agenda.Fact{}, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
		}
		if err := s.prepareActions(tc, item, previous, state, now); err != nil {
			return "", agenda.Fact{}, err
		}
		event := journal.EventAgendaItemSaved
		if item.Deleted {
			event = journal.EventAgendaItemDeleted
		}
		if kind == "agenda.occurrence" {
			event = journal.EventAgendaOccurrenceChanged
		}
		invalidated = nil
		for _, run := range state.Runs[item.ID] {
			if run.Status == "running" && !item.CurrentRun(run) {
				invalidated = append(invalidated, run.ID)
			}
		}
		return event, agenda.Fact{Item: item}, nil
	})
	if err == nil {
		for _, runID := range invalidated {
			s.CancelRun(tc, runID)
		}
		s.wake()
	}
	return receipt, err
}

func canonicalPayload(payload json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if len(payload) == 0 || json.Unmarshal(payload, &fields) != nil {
		return payload
	}
	ordered, _ := json.Marshal(fields)
	return ordered
}

func actionConfig(action agenda.Action) agenda.Action {
	action.Payload = canonicalPayload(action.Payload)
	action.NextAt = nil
	action.NextPosition = 0
	action.Revision = 0
	action.LastSuccess = nil
	action.Baseline = ""
	action.ContextID = ""
	return action
}

func (s *Service) prepareActions(tc *tenant.Context, item, previous *agenda.Item, state agenda.State, now time.Time) error {
	seen := map[string]bool{}
	seriesChanged := previous == nil || item.Series != previous.Series
	calendarChanged := seriesChanged || item.Schedule != previous.Schedule || item.Position != previous.Position ||
		!reflect.DeepEqual(item.Exceptions, previous.Exceptions) || !reflect.DeepEqual(item.Changes, previous.Changes)
	availabilityChanged := previous == nil || item.Done != previous.Done || item.Deleted
	for index := range item.Actions {
		action := &item.Actions[index]
		var old *agenda.Action
		if previous != nil {
			old = previous.Action(action.ID)
		}
		if action.ID == "" {
			action.ID = "act-" + uuid.NewString()
		} else if old == nil || seen[action.ID] {
			return fmt.Errorf("%w: invalid action id", policy.ErrInvalidInput)
		}
		seen[action.ID] = true
		unchanged := old != nil && reflect.DeepEqual(actionConfig(*old), actionConfig(*action))
		if unchanged {
			*action = *old
		} else {
			*action = actionConfig(*action)
			if err := s.validateAction(tc, item, action, now); err != nil {
				return err
			}
			if old != nil && old.Watch == action.Watch && old.ExecutorKind == action.ExecutorKind && old.WorkspaceID == action.WorkspaceID && string(canonicalPayload(old.Payload)) == string(canonicalPayload(action.Payload)) {
				action.Baseline = old.Baseline
				action.LastSuccess = old.LastSuccess
				action.ContextID = old.ContextID
			}
		}
		relative := action.ScheduleKind == "relative"
		if unchanged && !availabilityChanged && !(relative && calendarChanged) {
			continue
		}
		if !unchanged || availabilityChanged || (relative && seriesChanged) {
			action.Revision = item.Version
		}
		action.NextAt = nil
		if item.Deleted || item.Done || !action.Enabled {
			continue
		}
		if err := planAction(*item, action, now, state.Consumed); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) validateAction(tc *tenant.Context, item *agenda.Item, action *agenda.Action, now time.Time) error {
	invalid := func(message string) error { return fmt.Errorf("%w: %s", policy.ErrInvalidInput, message) }
	action.Name = strings.TrimSpace(action.Name)
	if action.Name == "" {
		action.Name = item.Title
	}
	if len(action.Name) > 1024 || len(action.Payload) > 131072 {
		return invalid("动作内容过长")
	}
	if action.Timezone == "" {
		action.Timezone = item.Schedule.Timezone
	}
	if action.MisfirePolicy == "" {
		action.MisfirePolicy = store.MisfireRunOnce
	}
	if action.GraceMinutes < 0 || action.GraceMinutes > 525600 {
		return invalid("超期时间无效")
	}
	if action.Watch && (action.ExecutorKind != store.ExecutorKindAgentTurn || action.ConcurrencyPolicy == store.ConcurrencyAllow) {
		return invalid("持续关注需要串行执行的智能体")
	}
	if action.Enabled && action.ScheduleKind == store.ScheduleKindOnce && (action.RunAt == nil || !action.RunAt.After(now)) {
		return invalid("一次性动作的执行时间应晚于当前时间")
	}
	if action.ScheduleKind == "relative" {
		if action.Anchor != "start" && action.Anchor != "end" && action.Anchor != "due" || action.OffsetMinutes < -525600 || action.OffsetMinutes > 525600 {
			return invalid("相对时间无效")
		}
	} else if action.ScheduleKind != "once" && action.ScheduleKind != "cron" && action.ScheduleKind != "interval" {
		return invalid("请选择触发方式")
	}
	if action.ExecutorKind == "reminder" {
		action.Payload = nil
		action.WorkspaceID = ""
		action.TimeoutSec = MinJobTimeoutSec
		action.ConcurrencyPolicy = store.ConcurrencyForbid
		if action.MisfirePolicy != "skip" && action.MisfirePolicy != "run_once" {
			return invalid("漏跑策略无效")
		}
		if action.ScheduleKind != "relative" {
			if _, err := ComputeNextRun(action.ScheduleKind, action.CronExpr, action.IntervalSec, action.RunAt, action.Timezone, now); err != nil {
				return invalid(err.Error())
			}
		}
		return nil
	}
	if action.ExecutorKind != store.ExecutorKindAgentTurn && action.ExecutorKind != store.ExecutorKindCommand {
		return invalid("未知的动作")
	}
	input := JobUpsertInput{Name: action.Name, Enabled: action.Enabled, ExecutorKind: action.ExecutorKind, WorkspaceID: action.WorkspaceID, Payload: action.Payload,
		ScheduleKind: action.ScheduleKind, Timezone: action.Timezone, CronExpr: action.CronExpr, IntervalSec: action.IntervalSec,
		TimeoutSec: action.TimeoutSec, MisfirePolicy: action.MisfirePolicy, ConcurrencyPolicy: action.ConcurrencyPolicy}
	if action.RunAt != nil {
		input.RunAt = action.RunAt.Format(time.RFC3339Nano)
	}
	if action.ScheduleKind == "relative" {
		input.ScheduleKind = store.ScheduleKindInterval
		input.IntervalSec = minIntervalSec
	}
	job, err := s.validateJob(tc, input, now)
	if err != nil {
		return err
	}
	action.Payload = job.PayloadJSON
	if action.ExecutorKind == store.ExecutorKindAgentTurn {
		var agent store.AgentTurnPayload
		if err := json.Unmarshal(action.Payload, &agent); err != nil {
			return err
		}
		agent.ThreadID = ""
		action.Payload, _ = json.Marshal(agent)
	}
	action.TimeoutSec = job.TimeoutSec
	action.ConcurrencyPolicy = job.ConcurrencyPolicy
	return nil
}

func planAction(item agenda.Item, action *agenda.Action, after time.Time, consumed map[string]bool) error {
	if action.ScheduleKind == "relative" {
		item.NextRelative(action, after, consumed)
		return nil
	}
	next, err := ComputeNextRun(action.ScheduleKind, action.CronExpr, action.IntervalSec, action.RunAt, action.Timezone, after)
	if err != nil {
		return fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	action.NextAt = next
	action.NextPosition = -1
	if next == nil {
		action.Enabled = false
	}
	return nil
}
