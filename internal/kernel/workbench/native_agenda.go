package workbench

import (
	"strconv"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/policy"
)

func visibleAgendaItem(item *agenda.Item, workspace string) bool {
	if item == nil || item.Deleted || item.Source == nil || item.Source.Kind != "thread" || item.Source.WorkspaceID != workspace || item.LegacyID != "" {
		return false
	}
	for _, action := range item.Actions {
		if action.ExecutorKind != "reminder" {
			return false
		}
	}
	return true
}

func (s *Service) nativeAgenda(r actor.RunRequest, state agenda.State, name string, a map[string]string) (any, error) {
	if name == "agenda_list" {
		items := []agenda.Item{}
		for _, item := range state.Items {
			if visibleAgendaItem(item, r.WorkspaceID) {
				items = append(items, item.Copy())
			}
		}
		return items, nil
	}
	if s.scheduler == nil {
		return nil, policy.ErrInvalidInput
	}
	cmd := agenda.Command{RequestID: uuid.NewString()}
	item := agenda.Item{Source: &agenda.Source{Kind: "thread", Ref: r.ThreadID, WorkspaceID: r.WorkspaceID}}
	if name != "agenda_create" {
		cmd.ItemID = a["itemId"]
		prev := state.Items[cmd.ItemID]
		if !visibleAgendaItem(prev, r.WorkspaceID) {
			return nil, policy.ErrNotFound
		}
		version, err := strconv.Atoi(a["version"])
		if err != nil || version != prev.Version {
			return nil, agenda.ErrConflict
		}
		cmd.Version = version
		item = prev.Copy()
		if name == "agenda_delete" {
			return s.scheduler.AgendaCommand(r.Tenant, "agenda.delete", cmd)
		}
		switch a["operation"] {
		case "complete", "reopen":
			return s.scheduler.AgendaCommand(r.Tenant, "agenda."+a["operation"], cmd)
		case "":
		default:
			return nil, policy.ErrInvalidInput
		}
	}
	slot := &item.Schedule.Slot
	for key, dst := range map[string]*string{"title": &item.Title, "description": &item.Description, "timezone": &item.Schedule.Timezone, "start": &slot.Start, "end": &slot.End, "due": &slot.Due, "repeat": &item.Schedule.Repeat} {
		if v, ok := a[key]; ok {
			*dst = v
		}
	}
	if item.Schedule.Repeat != "" && item.Schedule.Every == 0 {
		item.Schedule.Every = 1
	}
	switch a["reminder"] {
	case "true":
		anchor := "start"
		if slot.Start == "" {
			anchor = "due"
		}
		item.Actions = []agenda.Action{{Name: "提醒", Enabled: true, ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: anchor, Timezone: item.Schedule.Timezone, MisfirePolicy: "run_once", ConcurrencyPolicy: "forbid", TimeoutSec: 600}}
	case "false":
		item.Actions = []agenda.Action{}
	case "":
	default:
		return nil, policy.ErrInvalidInput
	}
	cmd.Item = item
	return s.scheduler.AgendaCommand(r.Tenant, "agenda.save", cmd)
}
