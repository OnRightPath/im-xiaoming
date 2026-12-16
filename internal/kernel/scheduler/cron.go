package scheduler

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/store"
)

const (
	minIntervalSec = 60
	maxIntervalSec = 365 * 24 * 3600
)

type cronField struct {
	bits uint64
	wild bool
}

func (f cronField) match(v int) bool {
	if v < 0 || v >= 64 {
		return false
	}
	return (f.bits & (1 << uint(v))) != 0
}

// CronSpec is a parsed 5-field standard cron expression (minute hour dom month dow).
type CronSpec struct {
	minute cronField
	hour   cronField
	dom    cronField
	month  cronField
	dow    cronField
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// ParseCron parses a standard 5-field cron expression or shortcut (@hourly/@daily/@weekly/@monthly).
func ParseCron(expr string) (*CronSpec, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return nil, errors.New("cron expression is empty")
	}
	switch strings.ToLower(s) {
	case "@hourly":
		s = "0 * * * *"
	case "@daily", "@midnight":
		s = "0 0 * * *"
	case "@weekly":
		s = "0 0 * * 0"
	case "@monthly":
		s = "0 0 1 * *"
	}
	parts := strings.Fields(s)
	if len(parts) != 5 {
		return nil, fmt.Errorf("expected 5 cron fields (minute hour dom month dow), got %d", len(parts))
	}

	var err error
	spec := &CronSpec{}
	if spec.minute, err = parseCronField(parts[0], 0, 59, nil, false); err != nil {
		return nil, fmt.Errorf("invalid minute field %q: %w", parts[0], err)
	}
	if spec.hour, err = parseCronField(parts[1], 0, 23, nil, false); err != nil {
		return nil, fmt.Errorf("invalid hour field %q: %w", parts[1], err)
	}
	if spec.dom, err = parseCronField(parts[2], 1, 31, nil, false); err != nil {
		return nil, fmt.Errorf("invalid day-of-month field %q: %w", parts[2], err)
	}
	if spec.month, err = parseCronField(parts[3], 1, 12, monthNames, false); err != nil {
		return nil, fmt.Errorf("invalid month field %q: %w", parts[3], err)
	}
	if spec.dow, err = parseCronField(parts[4], 0, 7, dowNames, true); err != nil {
		return nil, fmt.Errorf("invalid day-of-week field %q: %w", parts[4], err)
	}
	return spec, nil
}

func parseCronField(raw string, minVal, maxVal int, names map[string]int, wrapSevenToZero bool) (cronField, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return cronField{}, errors.New("empty field")
	}
	field := cronField{wild: raw == "*" || raw == "?"}
	if field.wild {
		for i := minVal; i <= maxVal; i++ {
			v := i
			if wrapSevenToZero && v == 7 {
				v = 0
			}
			field.bits |= 1 << uint(v)
		}
		return field, nil
	}

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			return cronField{}, errors.New("empty list item")
		}
		step := 1
		rangePart := item
		if idx := strings.IndexByte(item, '/'); idx >= 0 {
			rangePart = item[:idx]
			stepVal, err := strconv.Atoi(item[idx+1:])
			if err != nil || stepVal <= 0 || stepVal > maxVal+1 {
				return cronField{}, fmt.Errorf("invalid step %q", item[idx+1:])
			}
			step = stepVal
		}

		var start, end int
		switch {
		case rangePart == "*" || rangePart == "?":
			start, end = minVal, maxVal
			if wrapSevenToZero && end == 7 {
				end = 6
			}
		case strings.Contains(rangePart, "-"):
			bounds := strings.SplitN(rangePart, "-", 2)
			var err error
			start, err = parseCronAtom(bounds[0], minVal, maxVal, names)
			if err != nil {
				return cronField{}, err
			}
			end, err = parseCronAtom(bounds[1], minVal, maxVal, names)
			if err != nil {
				return cronField{}, err
			}
			if start > end {
				return cronField{}, fmt.Errorf("range start %d > end %d", start, end)
			}
		default:
			v, err := parseCronAtom(rangePart, minVal, maxVal, names)
			if err != nil {
				return cronField{}, err
			}
			start = v
			if strings.Contains(item, "/") {
				end = maxVal
				if wrapSevenToZero && end == 7 {
					end = 6
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			bitVal := v
			if wrapSevenToZero && bitVal == 7 {
				bitVal = 0
			}
			field.bits |= 1 << uint(bitVal)
		}
	}
	if field.bits == 0 {
		return cronField{}, errors.New("matches no values")
	}
	return field, nil
}

func parseCronAtom(raw string, minVal, maxVal int, names map[string]int) (int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if names != nil {
		if v, ok := names[s]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", raw)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
	}
	return v, nil
}

func (c *CronSpec) dayMatches(t time.Time) bool {
	domMatch := c.dom.match(t.Day())
	dowMatch := c.dow.match(int(t.Weekday()))
	if c.dom.wild && c.dow.wild {
		return true
	}
	if c.dom.wild {
		return dowMatch
	}
	if c.dow.wild {
		return domMatch
	}
	// Standard POSIX cron: when both DOM and DOW are restricted, either matches.
	return domMatch || dowMatch
}

// Next returns the first timestamp strictly after `after` (at minute granularity) matching c.
func (c *CronSpec) Next(after time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	// Start at the next whole minute strictly after `after`.
	t := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	limitYear := t.Year() + 5

	for t.Year() <= limitYear {
		// Always advance in absolute time. Reconstructing local midnight or
		// a repeated hour with time.Date can loop at DST transitions.
		if !c.month.match(int(t.Month())) || !c.dayMatches(t) || !c.hour.match(t.Hour()) {
			t = t.Add(time.Duration(60-t.Minute()) * time.Minute)
			continue
		}
		if !c.minute.match(t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("cron expression produces no future run within 5 years")
}

// LoadTimezone resolves an IANA timezone name, defaulting to UTC when empty.
func LoadTimezone(tz string) (*time.Location, string, error) {
	clean := strings.TrimSpace(tz)
	if clean == "" {
		clean = "UTC"
	}
	loc, err := time.LoadLocation(clean)
	if err != nil {
		return nil, "", fmt.Errorf("invalid timezone %q: %w", clean, err)
	}
	return loc, clean, nil
}

// ComputeNextRun validates a schedule specification and returns the next UTC execution time after `after`.
func ComputeNextRun(scheduleKind, cronExpr string, intervalSec int, runAt *time.Time, tz string, after time.Time) (*time.Time, error) {
	kind := strings.ToLower(strings.TrimSpace(scheduleKind))
	loc, _, err := LoadTimezone(tz)
	if err != nil {
		return nil, err
	}
	if after.IsZero() {
		after = time.Now().UTC()
	}

	switch kind {
	case store.ScheduleKindCron:
		spec, err := ParseCron(cronExpr)
		if err != nil {
			return nil, err
		}
		next, err := spec.Next(after, loc)
		if err != nil {
			return nil, err
		}
		return &next, nil

	case store.ScheduleKindInterval:
		if intervalSec < minIntervalSec || intervalSec > maxIntervalSec {
			return nil, fmt.Errorf("intervalSec must be between %d and %d", minIntervalSec, maxIntervalSec)
		}
		next := after.UTC().Truncate(time.Second).Add(time.Duration(intervalSec) * time.Second)
		return &next, nil

	case store.ScheduleKindOnce:
		if runAt == nil || runAt.IsZero() {
			return nil, errors.New("runAt timestamp required for once schedule")
		}
		target := runAt.UTC()
		if !target.After(after.UTC()) {
			return nil, nil
		}
		return &target, nil

	default:
		return nil, fmt.Errorf("unsupported scheduleKind %q", scheduleKind)
	}
}

// PreviewNextRuns computes up to count upcoming UTC execution timestamps for UI preview.
func PreviewNextRuns(scheduleKind, cronExpr string, intervalSec int, runAt *time.Time, tz string, after time.Time, count int) ([]time.Time, error) {
	if count <= 0 || count > 10 {
		count = 3
	}
	if after.IsZero() {
		after = time.Now().UTC()
	}
	var out []time.Time
	cursor := after
	for i := 0; i < count; i++ {
		next, err := ComputeNextRun(scheduleKind, cronExpr, intervalSec, runAt, tz, cursor)
		if err != nil {
			return nil, err
		}
		if next == nil {
			break
		}
		out = append(out, *next)
		if strings.EqualFold(strings.TrimSpace(scheduleKind), store.ScheduleKindOnce) {
			break
		}
		cursor = *next
	}
	return out, nil
}
