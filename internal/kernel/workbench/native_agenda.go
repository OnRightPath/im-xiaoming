package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/policy"
)

func hasNonReminderActions(item *agenda.Item) bool {
	if item == nil {
		return false
	}
	for _, action := range item.Actions {
		if action.ExecutorKind != "reminder" {
			return true
		}
	}
	return false
}

func redactAgendaItemForList(item *agenda.Item) agenda.Item {
	copyItem := item.Copy()
	for i := range copyItem.Actions {
		if copyItem.Actions[i].ExecutorKind != "reminder" {
			copyItem.Actions[i].Payload = nil
		}
	}
	return copyItem
}

func parsePriorityArg(raw string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "none":
		return 0, nil
	case "1", "low":
		return 1, nil
	case "2", "medium", "med":
		return 2, nil
	case "3", "high":
		return 3, nil
	default:
		return 0, policy.ErrInvalidInput
	}
}

func parseTagsArg(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	tags := make([]string, 0, len(parts))
	for _, p := range parts {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "#"))
		if clean != "" {
			tags = append(tags, clean)
		}
	}
	return tags
}

func matchesAgendaQuery(item *agenda.Item, query string) bool {
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	if strings.Contains(strings.ToLower(item.Title), q) || strings.Contains(strings.ToLower(item.Description), q) {
		return true
	}
	for _, tag := range item.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func (s *Service) nativeAgenda(r actor.RunRequest, state agenda.State, name string, a map[string]string) (any, error) {
	if name == "agenda_list" {
		status := strings.ToLower(strings.TrimSpace(a["status"]))
		switch status {
		case "", "all", "active", "done", "inbox":
		default:
			return nil, policy.ErrInvalidInput
		}
		query := strings.TrimSpace(a["query"])
		items := []agenda.Item{}
		for _, item := range state.Items {
			if item == nil || item.Deleted {
				continue
			}
			switch status {
			case "active":
				if item.Done {
					continue
				}
			case "done":
				if !item.Done {
					continue
				}
			case "inbox":
				if item.Done || item.Schedule.Slot.Primary() != "" || len(item.Actions) > 0 {
					continue
				}
			}
			if !matchesAgendaQuery(item, query) {
				continue
			}
			items = append(items, redactAgendaItemForList(item))
		}
		slices.SortFunc(items, func(left, right agenda.Item) int {
			if left.Done != right.Done {
				if left.Done {
					return 1
				}
				return -1
			}
			if right.UpdatedAt.After(left.UpdatedAt) {
				return 1
			}
			if left.UpdatedAt.After(right.UpdatedAt) {
				return -1
			}
			return strings.Compare(left.ID, right.ID)
		})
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
		if prev == nil || prev.Deleted {
			return nil, policy.ErrNotFound
		}
		version, err := strconv.Atoi(a["version"])
		if err != nil || version != prev.Version {
			return nil, agenda.ErrConflict
		}
		cmd.Version = version
		item = prev.Copy()
		if name == "agenda_delete" {
			if prev.LegacyID != "" || hasNonReminderActions(prev) {
				return nil, policy.ErrInvalidInput
			}
			return s.scheduler.AgendaCommand(r.Tenant, "agenda.delete", cmd)
		}
		switch a["operation"] {
		case "complete", "reopen":
			return s.scheduler.AgendaCommand(r.Tenant, "agenda."+a["operation"], cmd)
		case "move", "future", "done", "skip":
			pos, err := strconv.Atoi(strings.TrimSpace(a["position"]))
			if err != nil || pos < 0 {
				return nil, policy.ErrInvalidInput
			}
			cmd.Operation = a["operation"]
			cmd.Position = pos
			if cmd.Operation == "move" || cmd.Operation == "future" {
				occ, ok := prev.Occurrence(pos)
				if !ok {
					return nil, policy.ErrInvalidInput
				}
				slot := occ.Slot
				if v, ok := a["start"]; ok {
					slot.Start = v
				}
				if v, ok := a["end"]; ok {
					slot.End = v
				}
				if v, ok := a["due"]; ok {
					slot.Due = v
				}
				cmd.Slot = slot
			}
			return s.scheduler.AgendaCommand(r.Tenant, "agenda.occurrence", cmd)
		case "":
		default:
			return nil, policy.ErrInvalidInput
		}
	}
	slot := &item.Schedule.Slot
	for key, dst := range map[string]*string{
		"title":       &item.Title,
		"description": &item.Description,
		"timezone":    &item.Schedule.Timezone,
		"start":       &slot.Start,
		"end":         &slot.End,
		"due":         &slot.Due,
		"repeat":      &item.Schedule.Repeat,
		"parentId":    &item.ParentID,
		"owner":       &item.Owner,
	} {
		if v, ok := a[key]; ok {
			*dst = v
		}
	}
	if rawPriority, ok := a["priority"]; ok {
		priority, err := parsePriorityArg(rawPriority)
		if err != nil {
			return nil, err
		}
		item.Priority = priority
	}
	if rawTags, ok := a["tags"]; ok {
		item.Tags = parseTagsArg(rawTags)
	}
	if rawEvery, ok := a["every"]; ok {
		if strings.TrimSpace(rawEvery) == "" {
			item.Schedule.Every = 1
		} else {
			every, err := strconv.Atoi(strings.TrimSpace(rawEvery))
			if err != nil || every < 1 || every > 365 {
				return nil, policy.ErrInvalidInput
			}
			item.Schedule.Every = every
		}
	} else if item.Schedule.Repeat != "" && item.Schedule.Every == 0 {
		item.Schedule.Every = 1
	}
	switch a["reminder"] {
	case "true":
		anchor := "start"
		if slot.Start == "" {
			anchor = "due"
		}
		updated := false
		for i := range item.Actions {
			if item.Actions[i].ExecutorKind == "reminder" {
				item.Actions[i].Enabled = true
				if item.Actions[i].ScheduleKind == "relative" {
					item.Actions[i].Anchor = anchor
				}
				item.Actions[i].Timezone = item.Schedule.Timezone
				updated = true
				break
			}
		}
		if !updated {
			item.Actions = append(item.Actions, agenda.Action{
				Name:              "提醒",
				Enabled:           true,
				ExecutorKind:      "reminder",
				ScheduleKind:      "relative",
				Anchor:            anchor,
				Timezone:          item.Schedule.Timezone,
				MisfirePolicy:     "run_once",
				ConcurrencyPolicy: "forbid",
				TimeoutSec:        600,
			})
		}
	case "false":
		kept := make([]agenda.Action, 0, len(item.Actions))
		for _, act := range item.Actions {
			if act.ExecutorKind != "reminder" {
				kept = append(kept, act)
			}
		}
		item.Actions = kept
	case "":
	default:
		return nil, policy.ErrInvalidInput
	}
	cmd.Item = item
	return s.scheduler.AgendaCommand(r.Tenant, "agenda.save", cmd)
}
