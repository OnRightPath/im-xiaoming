package agenda

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Command struct {
	RequestHash string `json:"-"`
	RequestID   string `json:"requestId"`
	ItemID      string `json:"itemId"`
	Version     int    `json:"version"`
	Item        Item   `json:"item"`
	Operation   string `json:"operation"`
	Position    int    `json:"position"`
	Slot        Slot   `json:"slot"`
	ActionID    string `json:"actionId"`
	RunID       string `json:"runId"`
}

func (state State) Edit(kind string, cmd Command, now time.Time) (*Item, error) {
	previous := state.Items[cmd.ItemID]
	item := Item{ID: "item-" + uuid.NewString(), Actions: []Action{}}
	if previous != nil {
		item = previous.Copy()
	}
	switch kind {
	case "agenda.save":
		draft := cmd.Item
		item.Title = strings.TrimSpace(draft.Title)
		if item.Title == "" || len(item.Title) > 1024 || len(draft.Description) > 65536 || len(draft.Actions) > 32 {
			return nil, errors.New("请检查事项标题、说明长度和动作数量")
		}
		item.Description, item.Owner, item.ParentID = draft.Description, draft.Owner, draft.ParentID
		if item.Owner == "" {
			item.Owner = "me"
		}
		if item.Owner != "me" && item.Owner != "shared" && item.Owner != "assistant" {
			return nil, errors.New("请选择负责人")
		}
		if item.ParentID != "" && (previous == nil || item.ParentID != previous.ParentID) {
			seen := map[string]bool{item.ID: true}
			for id := item.ParentID; id != ""; {
				parent := state.Items[id]
				if seen[id] || parent == nil || parent.Deleted {
					return nil, errors.New("无效的父事项")
				}
				seen[id] = true
				id = parent.ParentID
			}
		}
		if previous == nil && draft.Source != nil {
			if len(draft.Source.Ref) > 4096 || len(draft.Source.WorkspaceID) > 256 {
				return nil, errors.New("来源过长")
			}
			switch draft.Source.Kind {
			case "thread", "scratch", "learn", "canvas", "agenda":
				item.Source = draft.Source
			default:
				return nil, errors.New("未知来源")
			}
		}
		if err := draft.Schedule.Validate(); err != nil {
			return nil, err
		}
		if previous != nil && draft.Schedule != previous.Schedule {
			item.Changes = nil
			if draft.Schedule.Repeat != previous.Schedule.Repeat {
				// A new recurrence starts at position zero. A move within the
				// same series must still remember already triggered positions.
				item.Series++
				item.Position = 0
				item.Exceptions = nil
			}
		}
		item.Schedule = draft.Schedule
		item.Actions = append([]Action{}, draft.Actions...)
	case "agenda.occurrence":
		if err := item.Change(cmd.Position, cmd.Operation, cmd.Slot, now); err != nil {
			return nil, err
		}
	case "agenda.complete":
		item.Done = true
	case "agenda.reopen":
		item.Done = false
	case "agenda.delete":
		for _, child := range state.Items {
			if child.ParentID == item.ID && !child.Deleted {
				return nil, errors.New("请先移走或删除子事项")
			}
		}
		item.Deleted = true
	default:
		return nil, errors.New("未知日程操作")
	}
	if item.Done && previous != nil && !previous.Done {
		item.CompletedAt = &now
	} else if !item.Done {
		item.CompletedAt = nil
	}
	item.Version++
	item.UpdatedAt = now
	return &item, nil
}
