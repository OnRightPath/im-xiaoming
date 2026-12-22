package agenda

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSingleMoveAndFutureKeepOrdinal(t *testing.T) {
	item := Item{ID: "meeting", Schedule: Schedule{Slot: Slot{Start: "2027-01-06T14:00", End: "2027-01-06T15:00"}, Repeat: "weekly", Timezone: "Asia/Shanghai", Every: 1}}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, item.Change(0, "move", Slot{Start: "2027-01-08T14:00", End: "2027-01-08T15:00"}, now))
	require.NoError(t, item.Change(2, "future", Slot{Start: "2027-01-21T10:00"}, now))
	entries := item.Window(now, now.AddDate(0, 1, 0))
	require.Len(t, entries, 4)
	require.Equal(t, "2027-01-13T14:00", entries[1].Slot.Start)
	require.Equal(t, "2027-01-28T10:00", entries[3].Slot.Start)
	action := Action{ID: "notify", Anchor: "start", ScheduleKind: "relative", OffsetMinutes: -30}
	item.NextRelative(&action, now, nil)
	require.Equal(t, 0, action.NextPosition)
	require.Equal(t, "2027-01-08T05:30:00Z", action.NextAt.Format(time.RFC3339))
	consumed := map[string]bool{item.TriggerKey(action): true}
	item.NextRelative(&action, now, consumed)
	require.Equal(t, 1, action.NextPosition)
	require.NoError(t, item.Change(1, "skip", Slot{}, now))
	item.NextRelative(&action, now, consumed)
	require.Equal(t, 2, action.NextPosition)
}

func TestWindowIncludesOverlappingEventsAndLongDeadlines(t *testing.T) {
	start := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	item := Item{Schedule: Schedule{Timezone: "UTC", Slot: Slot{Start: "2026-05-02", End: "2027-01-11"}}}
	require.Len(t, item.Window(start, start.AddDate(0, 0, 1)), 1)
	item.Schedule.Slot.End = "2027-01-10"
	require.Empty(t, item.Window(start, start.AddDate(0, 0, 1)))
	item.Schedule.Slot.Due = "2027-01-10T18:00"
	require.Len(t, item.Window(start, start.AddDate(0, 0, 1)), 1)
}

func TestOnlyRescheduledOccurrenceInvalidatesItsRun(t *testing.T) {
	item := Item{Schedule: Schedule{Timezone: "UTC", Slot: Slot{Start: "2027-01-10T14:00"}, Repeat: "weekly", Every: 1}, Actions: []Action{{ID: "prep", Revision: 1, ScheduleKind: "relative", Anchor: "start", OffsetMinutes: -60}}}
	at := time.Date(2027, 1, 10, 13, 0, 0, 0, time.UTC)
	run := Run{ActionID: "prep", Revision: 1, ScheduledAt: &at, Position: 0}
	require.NoError(t, item.Change(1, "move", Slot{Start: "2027-01-19T14:00"}, at))
	require.True(t, item.CurrentRun(&run))
	require.NoError(t, item.Change(0, "move", Slot{Start: "2027-01-12T14:00"}, at))
	require.False(t, item.CurrentRun(&run))
}

func TestWallClockDSTAndAfterCompletion(t *testing.T) {
	item := Item{Schedule: Schedule{Slot: Slot{Due: "2027-03-13T02:30"}, Repeat: "daily", Timezone: "America/New_York", Every: 1}}
	now := time.Date(2027, 3, 13, 0, 0, 0, 0, time.UTC)
	entries := item.Window(now, now.AddDate(0, 0, 3))
	require.Len(t, entries, 2)
	require.Equal(t, 2, entries[1].Position)
	require.Equal(t, "2027-03-15T06:30:00Z", entries[1].At.Format(time.RFC3339))
	item.Schedule.Slot.Due = "2027-11-07T01:30"
	fall := time.Date(2027, 11, 7, 0, 0, 0, 0, time.UTC)
	repeated := item.Window(fall, fall.AddDate(0, 0, 1))
	require.Len(t, repeated, 1)
	require.Equal(t, "2027-11-07T05:30:00Z", repeated[0].At.Format(time.RFC3339))
	item.Schedule.Repeat = "after"
	item.Schedule.Every = 2
	require.NoError(t, item.Change(0, "done", Slot{}, fall.Add(17*time.Hour)))
	require.Equal(t, "2027-11-09T12:00", item.Schedule.Slot.Due)
	require.Len(t, item.Window(fall, fall.AddDate(0, 1, 0)), 2)
}

func TestPriorityAndTagsValidation(t *testing.T) {
	state := NewState()
	now := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	item, err := state.Edit("agenda.save", Command{
		Item: Item{
			Title:    "需求评审",
			Priority: 3,
			Tags:     []string{" #工作 ", "产品", "工作", ""},
			Schedule: Schedule{Timezone: "Asia/Shanghai"},
		},
	}, now)
	require.NoError(t, err)
	require.Equal(t, 3, item.Priority)
	require.Equal(t, []string{"工作", "产品"}, item.Tags)

	_, err = state.Edit("agenda.save", Command{
		Item: Item{Title: "bad prio", Priority: 4, Schedule: Schedule{Timezone: "UTC"}},
	}, now)
	require.Error(t, err)

	tooMany := make([]string, 13)
	for i := range tooMany {
		tooMany[i] = string(rune('a' + i))
	}
	_, err = state.Edit("agenda.save", Command{
		Item: Item{Title: "too many tags", Tags: tooMany, Schedule: Schedule{Timezone: "UTC"}},
	}, now)
	require.Error(t, err)
}
