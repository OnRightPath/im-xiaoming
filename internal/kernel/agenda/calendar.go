package agenda

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const wallLayout = "2006-01-02T15:04"

func parseWall(value string) (time.Time, error) {
	if len(value) == 10 {
		return time.Parse(time.DateOnly, value)
	}
	return time.Parse(wallLayout, value)
}

func local(value string, zone *time.Location) (time.Time, bool) {
	wall, err := parseWall(value)
	if err != nil {
		return time.Time{}, false
	}
	candidate := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, zone)
	if candidate.Format(wallLayout) != wall.Format(wallLayout) {
		return time.Time{}, false
	}
	_, offset := candidate.Zone()
	_, prior := candidate.Add(-24 * time.Hour).Zone()
	if prior > offset {
		earlier := candidate.Add(time.Duration(offset-prior) * time.Second)
		if earlier.Format(wallLayout) == candidate.Format(wallLayout) {
			candidate = earlier
		}
	}
	return candidate.UTC(), true
}

func (slot Slot) Value(anchor string) string {
	switch anchor {
	case "start":
		return slot.Start
	case "end":
		return slot.End
	case "due":
		return slot.Due
	}
	return ""
}

func (slot Slot) Primary() string {
	if slot.Start != "" {
		return slot.Start
	}
	return slot.Due
}

func (slot Slot) Validate(zone *time.Location) error {
	for _, value := range []string{slot.Start, slot.End, slot.Due} {
		if value == "" {
			continue
		}
		if _, ok := local(value, zone); !ok || value < "1900" || value >= "2200" {
			return fmt.Errorf("时间无效或当地时刻不存在 %q", value)
		}
	}
	if slot.End != "" && (slot.Start == "" || slot.End <= slot.Start || len(slot.End) != len(slot.Start)) {
		return errors.New("结束时间应晚于开始时间，且格式一致")
	}
	return nil
}

func (schedule *Schedule) Validate() error {
	if schedule.Timezone == "" {
		schedule.Timezone = "UTC"
	}
	zone, err := time.LoadLocation(schedule.Timezone)
	if err != nil || schedule.Timezone == "Local" {
		return errors.New("请使用 IANA 时区")
	}
	if schedule.Every == 0 {
		schedule.Every = 1
	}
	if schedule.Every < 1 || schedule.Every > 365 {
		return errors.New("重复间隔应为 1 至 365")
	}
	switch schedule.Repeat {
	case "":
	case "daily", "weekly", "monthly", "after":
		if schedule.Slot.Primary() == "" {
			return errors.New("重复事项需要开始或截止时间")
		}
	default:
		return errors.New("未知的重复规则")
	}
	return schedule.Slot.Validate(zone)
}

func (slot Slot) shifted(delta time.Duration) Slot {
	shift := func(value string) string {
		if value == "" {
			return ""
		}
		wall, _ := parseWall(value)
		if len(value) == 10 {
			return wall.Add(delta).Format(time.DateOnly)
		}
		return wall.Add(delta).Format(wallLayout)
	}
	return Slot{Start: shift(slot.Start), End: shift(slot.End), Due: shift(slot.Due)}
}

func (schedule Schedule) advance(slot Slot, steps int) Slot {
	if steps == 0 {
		return slot
	}
	start, _ := parseWall(slot.Primary())
	count := steps * schedule.Every
	next := start.AddDate(0, 0, count)
	switch schedule.Repeat {
	case "weekly":
		next = start.AddDate(0, 0, 7*count)
	case "monthly":
		next = start.AddDate(0, count, 0)
		if next.Day() != start.Day() {
			next = next.AddDate(0, 0, -next.Day())
		}
	}
	return slot.shifted(next.Sub(start))
}

func (item Item) Occurrence(position int) (Exception, bool) {
	if position < 0 || position > 110000 {
		return Exception{}, false
	}
	if exception, ok := item.Exceptions[position]; ok {
		return exception, true
	}
	if item.Schedule.Repeat == "" && position != 0 || item.Schedule.Repeat == "after" && position != item.Position {
		return Exception{}, false
	}
	base, first := item.Schedule.Slot, item.Position
	for index, slot := range item.Changes {
		if index <= position && index >= first {
			first, base = index, slot
		}
	}
	slot := item.Schedule.advance(base, position-first)
	zone, err := time.LoadLocation(item.Schedule.Timezone)
	if err != nil || slot.Validate(zone) != nil {
		return Exception{}, false
	}
	return Exception{Slot: slot}, true
}

func (item *Item) Change(position int, op string, slot Slot, now time.Time) error {
	current, ok := item.Occurrence(position)
	if !ok || item.Done || current.Status != "" {
		return errors.New("该次安排已失效")
	}
	if item.Exceptions == nil {
		item.Exceptions = map[int]Exception{}
	}
	zone, _ := time.LoadLocation(item.Schedule.Timezone)
	switch op {
	case "move", "future":
		if err := slot.Validate(zone); err != nil {
			return err
		}
		if slot.Primary() == "" {
			return errors.New("请选择改期时间")
		}
		if op == "future" || item.Schedule.Repeat == "" || item.Schedule.Repeat == "after" {
			if position == item.Position {
				item.Schedule.Slot = slot
				item.Changes = nil
			} else {
				if item.Changes == nil {
					item.Changes = map[int]Slot{}
				}
				maps.DeleteFunc(item.Changes, func(index int, _ Slot) bool { return index >= position })
				item.Changes[position] = slot
			}
			delete(item.Exceptions, position)
			return nil
		}
		current.Slot = slot
	case "done", "skip":
		current.Status = op
		if item.Schedule.Repeat == "" {
			item.Done = true
			return nil
		}
		if item.Schedule.Repeat == "after" {
			base, _ := parseWall(current.Slot.Primary())
			completed, _ := parseWall(now.In(zone).Format(wallLayout))
			item.Schedule.Slot = current.Slot.shifted(completed.AddDate(0, 0, item.Schedule.Every).Sub(base))
			item.Position++
		}
	default:
		return errors.New("未知的单次操作")
	}
	current.At = now
	item.Exceptions[position] = current
	return nil
}

type Entry struct {
	ItemID   string     `json:"itemId"`
	Position int        `json:"position"`
	Slot     Slot       `json:"slot"`
	At       time.Time  `json:"at"`
	End      *time.Time `json:"end,omitempty"`
	Due      *time.Time `json:"due,omitempty"`
	Status   string     `json:"status,omitempty"`
}

func (item Item) visit(from time.Time, anchor string, visit func(int, Exception, time.Time) bool) {
	zone, err := time.LoadLocation(item.Schedule.Timezone)
	if err != nil {
		return
	}
	point := func(slot Slot) string {
		if anchor == "" {
			return slot.Primary()
		}
		return slot.Value(anchor)
	}
	for index, exception := range item.Exceptions {
		if instant, ok := local(point(exception.Slot), zone); ok && !instant.Before(from) {
			visit(index, exception, instant)
		}
	}
	starts := append([]int{item.Position}, slices.Sorted(maps.Keys(item.Changes))...)
	for segment, first := range starts {
		base := item.Schedule.Slot
		if first != item.Position {
			base = item.Changes[first]
		}
		wall, err := parseWall(point(base))
		if err != nil {
			continue
		}
		last := 110001
		if segment+1 < len(starts) {
			last = starts[segment+1]
		}
		stride := max(1, item.Schedule.Every)
		days := int(from.UTC().Sub(wall).Hours()/24) - 2
		switch item.Schedule.Repeat {
		case "weekly":
			stride *= 7
		case "monthly":
			days = (from.Year()-wall.Year())*12 + int(from.Month()-wall.Month()) - 2
		case "daily":
		default:
			last = first + 1
			days = 0
		}
		for index := first + max(0, days/stride); index < last; index++ {
			if _, exists := item.Exceptions[index]; exists {
				continue
			}
			slot := item.Schedule.advance(base, index-first)
			if point(slot) >= "2200" {
				break
			}
			if slot.Validate(zone) != nil {
				continue
			}
			instant, ok := local(point(slot), zone)
			if ok && !instant.Before(from) && !visit(index, Exception{Slot: slot}, instant) {
				break
			}
		}
	}
}

func (item Item) Window(from, until time.Time) []Entry {
	zone, _ := time.LoadLocation(item.Schedule.Timezone)
	var entries []Entry
	earliest := from
	includeSpan := func(slot Slot) {
		start, err := parseWall(slot.Primary())
		if err != nil {
			return
		}
		for _, value := range []string{slot.End, slot.Due} {
			if end, err := parseWall(value); err == nil && end.After(start) {
				if candidate := from.Add(-end.Sub(start)).Add(-24 * time.Hour); candidate.Before(earliest) {
					earliest = candidate
				}
			}
		}
	}
	includeSpan(item.Schedule.Slot)
	for _, slot := range item.Changes {
		includeSpan(slot)
	}
	for _, exception := range item.Exceptions {
		includeSpan(exception.Slot)
	}
	item.visit(earliest, "", func(position int, exception Exception, at time.Time) bool {
		if !at.Before(until) {
			return false
		}
		entry := Entry{ItemID: item.ID, Position: position, Slot: exception.Slot, At: at, Status: exception.Status}
		if end, ok := local(exception.Slot.End, zone); ok {
			entry.End = &end
		}
		if due, ok := local(exception.Slot.Due, zone); ok {
			entry.Due = &due
		}
		if at.Before(from) && (entry.End == nil || !entry.End.After(from)) && (entry.Due == nil || entry.Due.Before(from) || !entry.Due.Before(until)) {
			return true
		}
		entries = append(entries, entry)
		return true
	})
	slices.SortFunc(entries, func(left, right Entry) int { return left.At.Compare(right.At) })
	return entries
}

func (item *Item) CurrentRun(run *Run) bool {
	if item == nil || item.Deleted || item.Done || run == nil {
		return false
	}
	action := item.Action(run.ActionID)
	if action == nil || action.Revision != run.Revision {
		return false
	}
	if action.ScheduleKind != "relative" || run.Position < 0 {
		return true
	}
	occurrence, ok := item.Occurrence(run.Position)
	if !ok || occurrence.Status != "" || run.ScheduledAt == nil {
		return false
	}
	zone, err := time.LoadLocation(item.Schedule.Timezone)
	if err != nil {
		return false
	}
	instant, valid := local(occurrence.Slot.Value(action.Anchor), zone)
	return valid && instant.Add(time.Duration(action.OffsetMinutes)*time.Minute).Equal(*run.ScheduledAt)
}

func (item Item) TriggerKey(action Action) string {
	if action.ScheduleKind == "relative" {
		// Keep the original keys for journals written before series existed.
		if item.Series != 0 {
			return fmt.Sprintf("%s/%s/%d/%d", item.ID, action.ID, item.Series, action.NextPosition)
		}
		return fmt.Sprintf("%s/%s/%d", item.ID, action.ID, action.NextPosition)
	}
	return strings.Join([]string{item.ID, action.ID, action.NextAt.UTC().Format(time.RFC3339Nano)}, "/")
}

func (item Item) NextRelative(action *Action, after time.Time, consumed map[string]bool) {
	offset := time.Duration(action.OffsetMinutes) * time.Minute
	action.NextAt = nil
	item.visit(after.Add(-offset), action.Anchor, func(position int, exception Exception, at time.Time) bool {
		if exception.Status != "" {
			return true
		}
		candidate := at.Add(offset)
		if action.NextAt != nil && !candidate.Before(*action.NextAt) {
			return false
		}
		probe := *action
		probe.NextPosition = position
		if consumed[item.TriggerKey(probe)] {
			return true
		}
		action.NextPosition = position
		action.NextAt = &candidate
		return false
	})
}
