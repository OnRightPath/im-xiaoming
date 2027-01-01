package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
)

func TestRetryBeyondInMemoryHistory(t *testing.T) {
	svc, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	r, err := svc.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "test", Item: agenda.Item{Title: "Task", Actions: []agenda.Action{{Enabled: true, Name: "Review", ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: "start"}}}})
	require.NoError(t, err)
	item := agendaState(t, svc, user.UserID).Items[r.ItemID].Copy()
	act := item.Actions[0]
	for i := 0; i < 21; i++ {
		id := fmt.Sprint(i)
		status := "succeeded"
		if i == 0 {
			status = "failed"
		}
		run := agenda.Run{ID: id, ItemID: item.ID, ActionID: act.ID, Position: -1, Version: 1, Revision: act.Revision, Key: id, Attempt: 1, Trigger: "manual", Status: status, StartedAt: time.Now().UTC()}
		_, err = svc.journal.Append(user, journal.EventAgendaRunFinished, "", "", "", "agenda", agenda.Fact{Run: &run})
		require.NoError(t, err)
	}
	first, cursor, err := svc.journal.AgendaHistory(user.UserID, item.ID, 0)
	require.NoError(t, err)
	require.Len(t, first, 20)
	older, _, err := svc.journal.AgendaHistory(user.UserID, item.ID, cursor)
	require.NoError(t, err)
	require.Len(t, older, 1)
	require.Equal(t, "failed", older[0].Status)
	require.True(t, item.CurrentRun(&older[0]))
	_, err = svc.AgendaCommand(user, "agenda.retry", agenda.Command{ItemID: item.ID, ActionID: act.ID, RunID: older[0].ID, RequestID: "retry-id", Version: 1})

	require.NoError(t, err)
	for i := 0; i < 21; i++ {
		id := fmt.Sprintf("later-%d", i)
		run := agenda.Run{ID: id, Key: id, ItemID: item.ID, ActionID: act.ID, Status: "succeeded", Attempt: 1}
		_, err = svc.journal.Append(user, journal.EventAgendaRunFinished, "", "", "", "agenda", agenda.Fact{Run: &run})
		require.NoError(t, err)
	}
	_, err = svc.AgendaCommand(user, "agenda.retry", agenda.Command{ItemID: item.ID, ActionID: act.ID, RunID: older[0].ID, RequestID: "another", Version: 1})
	require.ErrorIs(t, err, agenda.ErrConflict)
}

func TestAgendaPartialSavePreservesRemoteSchedule(t *testing.T) {
	svc, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	old := agenda.Item{Title: "Old", Schedule: agenda.Schedule{Timezone: "UTC", Slot: agenda.Slot{Start: "2030-02-22T09:00"}}, Actions: []agenda.Action{{Enabled: true, Name: "Remind", ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: "start"}}}
	r, err := svc.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "one", Item: old})
	require.NoError(t, err)
	current := func() agenda.Item { return agendaState(t, svc, user.UserID).Items[r.ItemID].Copy() }
	old = current()
	updated := old.Copy()
	updated.Title = "Rescheduled"
	updated.Schedule.Slot.Start = "2030-02-22T14:00"
	_, err = svc.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "two", ItemID: r.ItemID, Item: updated, Version: 1})
	require.NoError(t, err)
	require.Equal(t, 14, current().Actions[0].NextAt.Hour())
	_, err = svc.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "stale", ItemID: r.ItemID, Item: old, Version: 1})
	require.ErrorIs(t, err, agenda.ErrConflict)

	_, err = svc.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "three", ItemID: r.ItemID, Version: 2, Fields: []string{"owner"}, Item: agenda.Item{Owner: "assistant"}})
	require.NoError(t, err)
	require.Equal(t, 14, current().Actions[0].NextAt.Hour())
	require.Equal(t, "Rescheduled", current().Title)
	require.Equal(t, "assistant", current().Owner)
	require.Equal(t, 3, current().Version)
}
