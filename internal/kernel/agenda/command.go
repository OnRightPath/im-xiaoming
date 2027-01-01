package agenda

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Command struct {
	RequestHash string   `json:"-"`
	RequestID   string   `json:"requestId"`
	ItemID      string   `json:"itemId"`
	Version     int      `json:"version"`
	Item        Item     `json:"item"`
	Fields      []string `json:"fields,omitempty"`
	Operation   string   `json:"operation"`
	Position    int      `json:"position"`
	Slot        Slot     `json:"slot"`
	ActionID    string   `json:"actionId"`
	RunID       string   `json:"runId"`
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
		// Inspector edits carry a field mask. Preserve the existing full-save
		// contract for creation, native tools and older clients.
		if cmd.Fields != nil {
			if previous == nil || len(cmd.Fields) == 0 {
				return nil, errors.New("请选择要修改的事项字段")
			}
			draft = previous.Copy()
			for _, field := range cmd.Fields {
				switch field {
				case "title":
					draft.Title = cmd.Item.Title
				case "description":
					draft.Description = cmd.Item.Description
				case "owner":
					draft.Owner = cmd.Item.Owner
				case "priority":
					draft.Priority = cmd.Item.Priority
				case "tags":
					draft.Tags = cmd.Item.Tags
				case "actions":
					draft.Actions = cmd.Item.Actions
				case "schedule":
					draft.Schedule = cmd.Item.Schedule
				default:
					return nil, errors.New("无效的事项字段")
				}
			}
		}
		item.Title = strings.TrimSpace(draft.Title)
		if item.Title == "" || len(item.Title) > 1024 || len(draft.Description) > 65536 || len(draft.Actions) > 32 {
			return nil, errors.New("请检查事项标题、说明长度和动作数量")
		}
		if draft.Priority < 0 || draft.Priority > 3 {
			return nil, errors.New("优先级无效")
		}
		tags, err := normalizeTags(draft.Tags)
		if err != nil {
			return nil, err
		}
		item.Priority = draft.Priority
		item.Tags = tags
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

func normalizeTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		tag := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(entry), "#"))
		if tag == "" {
			continue
		}
		if utf8.RuneCountInString(tag) > 32 {
			return nil, errors.New("单个标签不能超过 32 个字符")
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) > 12 {
			return nil, errors.New("标签数量不能超过 12 个")
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
