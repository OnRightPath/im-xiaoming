package scheduler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/store"
)

func TestCronParsingAndNextRuns(t *testing.T) {
	loc, _, err := LoadTimezone("Asia/Shanghai")
	require.NoError(t, err)

	// Daily at 08:30 Shanghai time (00:30 UTC)
	spec, err := ParseCron("30 8 * * *")
	require.NoError(t, err)

	base := time.Date(2026, 12, 16, 0, 29, 0, 0, time.UTC) // 08:29 CST
	next, err := spec.Next(base, loc)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 16, 0, 30, 0, 0, time.UTC), next)

	next2, err := spec.Next(next, loc)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 17, 0, 30, 0, 0, time.UTC), next2)

	// Weekdays at 9:00 Mon-Fri
	weekdays, err := ParseCron("0 9 * * mon-fri")
	require.NoError(t, err)
	// 2026-12-18 is Friday
	friAfter := time.Date(2026, 12, 18, 9, 5, 0, 0, time.UTC)
	nextMon, err := weekdays.Next(friAfter, time.UTC)
	require.NoError(t, err)
	require.Equal(t, time.Monday, nextMon.Weekday())
	require.Equal(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), nextMon)

	// Step syntax */15
	every15, err := ParseCron("*/15 * * * *")
	require.NoError(t, err)
	t15, err := every15.Next(time.Date(2026, 12, 16, 10, 14, 30, 0, time.UTC), time.UTC)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 16, 10, 15, 0, 0, time.UTC), t15)

	// Shortcut @daily
	daily, err := ParseCron("@daily")
	require.NoError(t, err)
	td, err := daily.Next(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), time.UTC)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), td)
}

func TestPreviewNextRunsAndValidation(t *testing.T) {
	base := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

	runs, err := PreviewNextRuns(store.ScheduleKindInterval, "", 300, nil, "UTC", base, 3)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	require.Equal(t, base.Add(5*time.Minute), runs[0])
	require.Equal(t, base.Add(15*time.Minute), runs[2])

	// Reject too-short interval (< 60s)
	_, err = ComputeNextRun(store.ScheduleKindInterval, "", 10, nil, "UTC", base)
	require.Error(t, err)

	// Reject invalid cron
	_, err = ParseCron("61 * * * *")
	require.Error(t, err)
}

func TestCronAdvancesOverRepeatedHour(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	spec, err := ParseCron("0 2 * * *")
	require.NoError(t, err)
	next, err := spec.Next(time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC), loc)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC), next)
}
