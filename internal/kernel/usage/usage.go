// Package usage aggregates per-tenant usage.recorded journal facts into an
// administrator-facing cross-user report. It reads immutable facts only and
// never mutates journals, projections or quota state.
package usage

import (
	"sort"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/store"
)

// Range selects the reporting window. Windows are rolling and end at now.
type Range string

const (
	Range24h Range = "24h"
	Range7d  Range = "7d"
	Range30d Range = "30d"
	RangeAll Range = "all"
)

// maxBreakdown bounds each per-user breakdown so one noisy tenant cannot
// inflate the admin payload; the remainder is folded into a single entry.
const maxBreakdown = 20

// maxDailyDays bounds the daily series to the most recent days with usage.
const maxDailyDays = 180

// ParseRange normalizes a client-supplied range, defaulting to 24h.
func ParseRange(raw string) (Range, bool) {
	switch Range(strings.ToLower(strings.TrimSpace(raw))) {
	case "", Range24h:
		return Range24h, true
	case Range7d:
		return Range7d, true
	case Range30d:
		return Range30d, true
	case RangeAll:
		return RangeAll, true
	default:
		return "", false
	}
}

// Since returns the inclusive lower bound of the window, or the zero time for RangeAll.
func (r Range) Since(now time.Time) time.Time {
	switch r {
	case Range24h:
		return now.Add(-24 * time.Hour)
	case Range7d:
		return now.Add(-7 * 24 * time.Hour)
	case Range30d:
		return now.Add(-30 * 24 * time.Hour)
	default:
		return time.Time{}
	}
}

// Totals accumulates one usage dimension. Cost only ever sums priced turns;
// unpriced and unknown-token turns are counted separately so a partial total
// is never presented as complete.
type Totals struct {
	CostUSD           float64    `json:"costUsd"`
	InputTokens       int64      `json:"inputTokens"`
	OutputTokens      int64      `json:"outputTokens"`
	CachedReadTokens  int64      `json:"cachedReadTokens"`
	Turns             int64      `json:"turns"`
	UnpricedTurns     int64      `json:"unpricedTurns"`
	UnknownTokenTurns int64      `json:"unknownTokenTurns"`
	DurationMs        int64      `json:"durationMs"`
	LastActiveAt      *time.Time `json:"lastActiveAt,omitempty"`
}

func (t *Totals) add(rec journal.UsageRecord) {
	t.Turns++
	t.DurationMs += rec.DurationMs
	if rec.Priced() {
		t.CostUSD += rec.CostUSD
	} else {
		t.UnpricedTurns++
	}
	if rec.TokensReported {
		t.InputTokens += rec.InputTokens
		t.OutputTokens += rec.OutputTokens
		t.CachedReadTokens += rec.CachedReadTokens
	} else {
		t.UnknownTokenTurns++
	}
	if t.LastActiveAt == nil || rec.Timestamp.After(*t.LastActiveAt) {
		ts := rec.Timestamp
		t.LastActiveAt = &ts
	}
}

func (t *Totals) merge(o Totals) {
	t.CostUSD += o.CostUSD
	t.InputTokens += o.InputTokens
	t.OutputTokens += o.OutputTokens
	t.CachedReadTokens += o.CachedReadTokens
	t.Turns += o.Turns
	t.UnpricedTurns += o.UnpricedTurns
	t.UnknownTokenTurns += o.UnknownTokenTurns
	t.DurationMs += o.DurationMs
	if o.LastActiveAt != nil && (t.LastActiveAt == nil || o.LastActiveAt.After(*t.LastActiveAt)) {
		ts := *o.LastActiveAt
		t.LastActiveAt = &ts
	}
}

// KeyStat is one agent or model row inside a user breakdown.
type KeyStat struct {
	Key   string `json:"key"`
	Name  string `json:"name,omitempty"`
	Other bool   `json:"other,omitempty"`
	Totals
}

// DayStat is one UTC calendar day of usage.
type DayStat struct {
	Date string `json:"date"`
	Totals
}

// UserStat is one tenant's usage inside the window.
type UserStat struct {
	UserID        int64     `json:"userId"`
	Username      string    `json:"username"`
	DisplayName   string    `json:"displayName"`
	Role          string    `json:"role"`
	Disabled      bool      `json:"disabled"`
	QuotaLimitDay float64   `json:"quotaLimitDay"`
	Error         string    `json:"error,omitempty"`
	Totals        Totals    `json:"totals"`
	ByAgent       []KeyStat `json:"byAgent"`
	ByModel       []KeyStat `json:"byModel"`
	Daily         []DayStat `json:"daily"`
}

// Report is the administrator-facing aggregate for one window.
type Report struct {
	Range       Range      `json:"range"`
	Since       *time.Time `json:"since,omitempty"`
	Until       time.Time  `json:"until"`
	GeneratedAt time.Time  `json:"generatedAt"`
	Totals      Totals     `json:"totals"`
	Users       []UserStat `json:"users"`
	Daily       []DayStat  `json:"daily"`
}

// Scanner streams usage facts for one tenant. *journal.Engine satisfies it.
type Scanner interface {
	ScanUsage(userID int64, since, until time.Time, fn func(journal.UsageRecord) error) error
}

// Build aggregates every listed user's journal into one report. A tenant whose
// journal cannot be read is reported with an error instead of failing the
// whole report, so one broken file never hides everyone else's usage.
func Build(sc Scanner, users []*store.UserRecord, agentNames map[string]string, rng Range, now time.Time) Report {
	now = now.UTC()
	since := rng.Since(now)
	rep := Report{
		Range:       rng,
		Until:       now,
		GeneratedAt: now,
		Users:       make([]UserStat, 0, len(users)),
		Daily:       []DayStat{},
	}
	if !since.IsZero() {
		s := since
		rep.Since = &s
	}
	globalDays := map[string]*Totals{}

	for _, u := range users {
		if u == nil {
			continue
		}
		us := UserStat{
			UserID:        u.ID,
			Username:      u.Username,
			DisplayName:   u.DisplayName,
			Role:          u.Role,
			Disabled:      u.Disabled,
			QuotaLimitDay: u.QuotaLimitDay,
			ByAgent:       []KeyStat{},
			ByModel:       []KeyStat{},
			Daily:         []DayStat{},
		}
		agents := map[string]*Totals{}
		models := map[string]*Totals{}
		days := map[string]*Totals{}

		err := sc.ScanUsage(u.ID, since, now, func(rec journal.UsageRecord) error {
			us.Totals.add(rec)
			bucket(agents, agentKey(rec.ActorID)).add(rec)
			bucket(models, modelKey(rec.Model)).add(rec)
			day := rec.Timestamp.UTC().Format("2006-01-02")
			bucket(days, day).add(rec)
			bucket(globalDays, day).add(rec)
			return nil
		})
		if err != nil {
			us.Error = err.Error()
		}

		us.ByAgent = rankBreakdown(agents, func(key string) string { return agentNames[key] })
		us.ByModel = rankBreakdown(models, nil)
		us.Daily = dailySeries(days)
		rep.Totals.merge(us.Totals)
		rep.Users = append(rep.Users, us)
	}

	sort.SliceStable(rep.Users, func(i, j int) bool {
		a, b := rep.Users[i], rep.Users[j]
		if a.Totals.CostUSD != b.Totals.CostUSD {
			return a.Totals.CostUSD > b.Totals.CostUSD
		}
		if a.Totals.Turns != b.Totals.Turns {
			return a.Totals.Turns > b.Totals.Turns
		}
		return a.Username < b.Username
	})
	rep.Daily = dailySeries(globalDays)
	return rep
}

func bucket(m map[string]*Totals, key string) *Totals {
	if t, ok := m[key]; ok {
		return t
	}
	t := &Totals{}
	m[key] = t
	return t
}

func agentKey(actorID string) string {
	if strings.TrimSpace(actorID) == "" {
		return "unknown"
	}
	return actorID
}

func modelKey(model string) string {
	if strings.TrimSpace(model) == "" {
		return "unknown"
	}
	return model
}

// rankBreakdown sorts by cost, then turns, then key and folds everything
// beyond maxBreakdown into one explicit "other" row so rows always sum to the total.
func rankBreakdown(m map[string]*Totals, name func(string) string) []KeyStat {
	out := make([]KeyStat, 0, len(m))
	for key, totals := range m {
		stat := KeyStat{Key: key, Totals: *totals}
		if name != nil {
			stat.Name = name(key)
		}
		out = append(out, stat)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			return out[i].CostUSD > out[j].CostUSD
		}
		if out[i].Turns != out[j].Turns {
			return out[i].Turns > out[j].Turns
		}
		return out[i].Key < out[j].Key
	})
	if len(out) <= maxBreakdown {
		return out
	}
	other := KeyStat{Key: "other", Other: true}
	for _, stat := range out[maxBreakdown:] {
		other.Totals.merge(stat.Totals)
	}
	return append(out[:maxBreakdown], other)
}

// dailySeries returns ascending UTC days, keeping only the most recent maxDailyDays.
func dailySeries(m map[string]*Totals) []DayStat {
	out := make([]DayStat, 0, len(m))
	for date, totals := range m {
		out = append(out, DayStat{Date: date, Totals: *totals})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	if len(out) > maxDailyDays {
		out = out[len(out)-maxDailyDays:]
	}
	return out
}
