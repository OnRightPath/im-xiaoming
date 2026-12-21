package scheduler

import (
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func agendaState(t *testing.T, service *Service, id int64) agenda.State {
	t.Helper()
	state, err := service.proj.StateFor(id)
	require.NoError(t, err)
	snapshot, _ := state.AgendaSnapshot()
	return snapshot
}

func TestAgendaReminderRaceRebuildAndReplay(t *testing.T) {
	service, control, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	now := time.Now().UTC().Truncate(time.Minute)
	slot := func(hours int) agenda.Slot {
		return agenda.Slot{Start: now.Add(time.Duration(hours) * time.Hour).Format("2006-01-02T15:04")}
	}
	cmd := agenda.Command{RequestID: "create", Item: agenda.Item{Title: "组会", Schedule: agenda.Schedule{Slot: slot(2), Repeat: "weekly"}, Actions: []agenda.Action{
		{Enabled: true, Name: "准备", ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: "start", OffsetMinutes: -60},
		{Enabled: true, Name: "提醒", ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: "start", OffsetMinutes: -30},
	}}}
	receipt, err := service.AgendaCommand(user, "agenda.save", cmd)
	require.NoError(t, err)
	repeated, err := service.AgendaCommand(user, "agenda.save", cmd)
	require.NoError(t, err)
	require.Equal(t, receipt, repeated)
	changed := cmd
	changed.Item.Title = "同一个请求编号的其他事项"
	_, err = service.AgendaCommand(user, "agenda.save", changed)
	require.ErrorIs(t, err, agenda.ErrConflict)
	due, err := control.DueAgenda(now.Add(2 * time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 2)
	move := agenda.Command{ItemID: receipt.ItemID, Version: 1, Slot: slot(50), Operation: "move"}
	var group sync.WaitGroup
	results := make(chan error, 2)
	for _, key := range []string{"first", "second"} {
		group.Go(func() {
			op := move
			op.RequestID = key
			_, err := service.AgendaCommand(user, "agenda.occurrence", op)
			results <- err
		})
	}
	group.Wait()
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	require.ErrorIs(t, first, agenda.ErrConflict)
	require.NoError(t, second)
	move.ActionID = due[0].ActionID
	_, err = service.claimAgenda(user, move, &due[0], now.Add(2*time.Hour))
	require.ErrorIs(t, err, agenda.ErrConflict)
	_, err = service.claimAgenda(user, move, &due[0], now.Add(50*time.Hour))
	require.ErrorIs(t, err, agenda.ErrConflict)
	require.Zero(t, service.Tick(now.Add(2*time.Hour)))
	require.NoError(t, control.IndexAgenda(user.UserID, 0, nil))
	require.NoError(t, control.IndexAgenda(user.UserID, agendaState(t, service, user.UserID).Seq, nil))
	service.reconcileAgenda(now, false)
	require.Equal(t, 2, service.Tick(now.Add(50*time.Hour)))
	require.Zero(t, service.Tick(now.Add(50*time.Hour)))
	state := agendaState(t, service, user.UserID)
	require.Len(t, state.Runs[receipt.ItemID], 2)
	require.False(t, state.Items[receipt.ItemID].Done)
	require.Equal(t, 1, state.Items[receipt.ItemID].Actions[0].NextPosition)
	replay := projection.NewEngine(service.journal)
	defer replay.Close()
	loaded, err := replay.StateFor(user.UserID)
	require.NoError(t, err)
	recovered, _ := loaded.AgendaSnapshot()
	require.Equal(t, state, recovered)
}

func TestAgendaSkipMissedActionsAcrossBootBatches(t *testing.T) {
	service, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	due := time.Now().UTC().Add(time.Hour).Truncate(time.Minute)
	// Five items span the 128-action query limit. Each has a future
	// occurrence that must run even with the skip policy.
	for i := range 5 {
		item := agenda.Item{Title: "提醒", Schedule: agenda.Schedule{
			Repeat: "daily", Slot: agenda.Slot{Start: due.Format("2006-01-02T15:04")},
		}}
		for range 26 {
			item.Actions = append(item.Actions, agenda.Action{
				Enabled: true, ExecutorKind: "reminder", ScheduleKind: "relative",
				Anchor: "start", MisfirePolicy: store.MisfireSkip,
			})
		}
		_, err := service.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: strconv.Itoa(i), Item: item})
		require.NoError(t, err)
	}
	boot := due.Add(time.Hour)
	count := service.tickAgenda(boot, true) + service.Tick(boot.Add(time.Second))
	require.Equal(t, 130, count)
	for _, item := range agendaState(t, service, user.UserID).Items {
		for _, action := range item.Actions {
			require.Nil(t, action.LastSuccess)
			require.Equal(t, due.AddDate(0, 0, 1), *action.NextAt)
		}
	}
	tomorrow := due.AddDate(0, 0, 1)
	service.Tick(tomorrow)
	service.Tick(tomorrow)
	for _, item := range agendaState(t, service, user.UserID).Items {
		for _, action := range item.Actions {
			require.Equal(t, &tomorrow, action.LastSuccess)
		}
	}
}

func TestAgendaNewRecurrenceDoesNotInheritConsumedPositions(t *testing.T) {
	service, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Minute)
	item := agenda.Item{
		Title: "例会", Schedule: agenda.Schedule{Repeat: "daily", Slot: agenda.Slot{Start: start.Format("2006-01-02T15:04")}},
		Actions: []agenda.Action{{Enabled: true, ExecutorKind: "reminder", ScheduleKind: "relative", Anchor: "start"}},
	}
	receipt, err := service.AgendaCommand(user, "agenda.save", agenda.Command{RequestID: "daily", Item: item})
	require.NoError(t, err)
	for i := range 3 {
		require.Equal(t, 1, service.Tick(start.AddDate(0, 0, i)))
	}
	weekly := agendaState(t, service, user.UserID).Items[receipt.ItemID].Copy()
	weekly.Schedule.Repeat = "weekly"
	first := start.AddDate(0, 0, 7)
	weekly.Schedule.Slot.Start = first.Format("2006-01-02T15:04")
	_, err = service.AgendaCommand(user, "agenda.save", agenda.Command{
		RequestID: "weekly", ItemID: weekly.ID, Version: weekly.Version, Item: weekly,
	})
	require.NoError(t, err)
	require.Equal(t, 1, service.Tick(first))
	require.Zero(t, service.Tick(first))
}

func TestAgendaExpiredOneShotRequiresNewTimeBeforeEnabling(t *testing.T) {
	service, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	past := time.Now().UTC().Add(-time.Minute)
	for _, kind := range []string{"reminder", store.ExecutorKindCommand, store.ExecutorKindAgentTurn} {
		action := agenda.Action{ExecutorKind: kind, Enabled: true, ScheduleKind: "once", RunAt: &past}
		cmd := agenda.Command{RequestID: kind, Item: agenda.Item{Title: "已过期", Actions: []agenda.Action{action}}}
		_, err := service.AgendaCommand(user, "agenda.save", cmd)
		require.ErrorContains(t, err, "执行时间应晚于当前时间")
	}
	cmd := agenda.Command{RequestID: "disabled", Item: agenda.Item{Title: "旧提醒", Actions: []agenda.Action{
		{ExecutorKind: "reminder", ScheduleKind: "once", RunAt: &past},
	}}}
	receipt, err := service.AgendaCommand(user, "agenda.save", cmd)
	require.NoError(t, err)
	item := agendaState(t, service, user.UserID).Items[receipt.ItemID].Copy()
	item.Actions[0].Enabled = true
	enable := agenda.Command{RequestID: "enable", ItemID: item.ID, Version: item.Version, Item: item}
	_, err = service.AgendaCommand(user, "agenda.save", enable)
	require.ErrorContains(t, err, "执行时间应晚于当前时间")
	future := time.Now().UTC().Add(time.Hour)
	enable.Item.Actions[0].RunAt = &future
	_, err = service.AgendaCommand(user, "agenda.save", enable)
	require.NoError(t, err)
	require.Equal(t, &future, agendaState(t, service, user.UserID).Items[item.ID].Actions[0].NextAt)
}

func TestAgendaApprovalScopeAndExpiry(t *testing.T) {
	service, _, _, user, workspace := setupTestScheduler(t, &fakeActorTransport{})
	thread := projection.ThreadView{ID: "private", WorkspaceID: workspace, AgentID: "test-agent", Model: "test-model", ScheduledJobID: "action"}
	appendEvent := func(kind journal.EventKind, payload any) {
		t.Helper()
		_, err := service.journal.Append(user, kind, workspace, thread.ID, "turn", "agenda", payload)
		require.NoError(t, err)
	}
	appendEvent(journal.EventThreadCreated, thread)
	item := agenda.Item{ID: "item", Version: 1, Actions: []agenda.Action{{ID: "action", Revision: 1}}}
	run := agenda.Run{ItemID: item.ID, ID: "run", Status: "running", ActionID: "action", Revision: 1, ThreadID: thread.ID, ExpiresAt: time.Now().Add(time.Minute)}
	ask := map[string]string{"requestId": "question"}
	appendEvent(journal.EventAgendaRunBound, agenda.Fact{Item: &item, Run: &run})
	appendEvent(journal.EventTurnPermissionAsked, ask)
	check := func() error {
		_, err := service.AgendaApproval(user, thread.ID, "turn", "question")
		return err
	}
	require.NoError(t, check())
	_, err := service.AgendaApproval(&tenant.Context{UserID: user.UserID + 1}, thread.ID, "turn", "question")
	require.Error(t, err)
	_, err = service.AgendaApproval(user, thread.ID, "wrong", "question")
	require.Error(t, err)
	appendEvent(journal.EventTurnPermissionDecided, ask)
	require.ErrorIs(t, check(), agenda.ErrConflict)
	appendEvent(journal.EventTurnPermissionAsked, ask)
	item.Actions[0].Revision++
	appendEvent(journal.EventAgendaItemSaved, agenda.Fact{Item: &item})
	require.ErrorIs(t, check(), agenda.ErrConflict)
	run.Revision++
	run.ExpiresAt = time.Now().Add(-time.Second)
	appendEvent(journal.EventAgendaRunBound, agenda.Fact{Run: &run})
	appendEvent(journal.EventTurnPermissionAsked, ask)
	require.ErrorIs(t, check(), agenda.ErrConflict)
}

func TestAgendaRetryRequiresVerificationAndSettlesPendingRun(t *testing.T) {
	service, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	item := agenda.Item{ID: "item", Version: 1, Actions: []agenda.Action{{ID: "action", ExecutorKind: "reminder", Revision: 1}}}
	run := agenda.Run{ItemID: item.ID, ID: "run", Status: "uncertain", ActionID: "action", Revision: 1, Key: "prior", Attempt: 1}
	_, err := service.journal.Append(user, journal.EventAgendaRunFinished, "", "", "", "agenda", agenda.Fact{Item: &item, Run: &run})
	require.NoError(t, err)
	cmd := agenda.Command{RequestID: "retry", ItemID: item.ID, ActionID: "action", Version: 1, RunID: run.ID}
	_, err = service.AgendaCommand(user, "agenda.retry", cmd)
	require.Error(t, err)
	cmd.Operation = "confirmed"
	receipt, err := service.AgendaCommand(user, "agenda.retry", cmd)
	require.NoError(t, err)
	state := agendaState(t, service, user.UserID)
	require.Equal(t, 2, state.FindRun(item.ID, receipt.RunID).Attempt)
	require.False(t, state.FindRun(item.ID, run.ID).Pending())
	cmd.RequestID = "other"
	_, err = service.AgendaCommand(user, "agenda.retry", cmd)
	require.ErrorIs(t, err, agenda.ErrConflict)
}

func TestAgendaWatchScopesOutputAndNoDialogue(t *testing.T) {
	transport := &fakeActorTransport{reply: `{"complete":true,"found":true,"source":"https://example.org/notice","summary":"有新公示","content":"v1","deadline":"2027-01-09"}`}
	service, _, proj, user, ws := setupTestScheduler(t, transport)
	input := agenda.Command{RequestID: "watch", Item: agenda.Item{Title: "公示", Actions: []agenda.Action{{Name: "核对官网", ExecutorKind: "agent_turn", WorkspaceID: ws,
		ScheduleKind: "cron", CronExpr: "0 9,17 * * *", Enabled: true, Watch: true, Payload: json.RawMessage(`{"prompt":"公告","sessionMode":"reuse"}`)}}}}
	receipt, err := service.AgendaCommand(user, "agenda.save", input)
	require.NoError(t, err)
	itemID := receipt.ItemID
	action := agendaState(t, service, user.UserID).Items[itemID].Actions[0]
	run := func(request string) *agenda.Run {
		command := agenda.Command{ItemID: itemID, Version: 1, ActionID: action.ID, RequestID: request}
		accepted, err := service.AgendaCommand(user, "agenda.run", command)
		require.NoError(t, err)
		again, err := service.AgendaCommand(user, "agenda.run", command)
		require.NoError(t, err)
		require.Equal(t, accepted, again)
		var result *agenda.Run
		require.Eventually(t, func() bool {
			result = agendaState(t, service, user.UserID).FindRun(itemID, accepted.RunID)
			return result != nil && result.Status != "running"
		}, 4*time.Second, 10*time.Millisecond)
		return result
	}
	first := run("first")
	require.True(t, first.Changed)
	require.Equal(t, "2027-01-09", first.Deadline)
	require.True(t, first.Result)
	body, err := service.journal.AgendaResult(user.UserID, first.ID)
	require.NoError(t, err)
	require.Contains(t, body, "v1")
	_, err = service.journal.AgendaResult(user.UserID+1, first.ID)
	require.Error(t, err)
	second := run("second")
	require.Equal(t, first.ThreadID, second.ThreadID)
	require.False(t, second.Changed)
	before := agendaState(t, service, user.UserID).Items[itemID].Actions[0]
	transport.mu.Lock()
	transport.reply = `{"complete":false,"summary":"一个来源不可用"}`
	transport.mu.Unlock()
	third := run("third")
	require.Equal(t, "failed", third.Status)
	after := agendaState(t, service, user.UserID).Items[itemID].Actions[0]
	require.Equal(t, before.Baseline, after.Baseline)
	require.Equal(t, before.LastSuccess, after.LastSuccess)
	require.NotNil(t, after.NextAt)
	transport.mu.Lock()
	require.Equal(t, 3, transport.calls)
	require.Equal(t, third.ID, transport.lastReq.Scope.RunID)
	transport.mu.Unlock()
	state, err := proj.StateFor(user.UserID)
	require.NoError(t, err)
	require.Empty(t, state.Bootstrap().Threads)
	documents, _ := state.SearchDocuments()
	require.Empty(t, documents)
	runs, _, err := service.journal.AgendaHistory(user.UserID, itemID, 0)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	_, err = service.AgendaCommand(&tenant.Context{UserID: user.UserID + 1}, "agenda.delete", agenda.Command{ItemID: itemID, RequestID: "foreign", Version: 1})
	require.Error(t, err)
}

func TestAgendaMigrationFreezeResumeAndReturn(t *testing.T) {
	service, control, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	job, err := service.UpsertJob(user, JobUpsertInput{Name: "旧任务", Enabled: true, ScheduleKind: "interval", IntervalSec: 3600, ExecutorKind: "command", Payload: json.RawMessage(`{"command":"echo hello"}`)})
	require.NoError(t, err)
	run := &store.ScheduledRunRecord{ID: "in-flight", JobID: job.ID, UserID: user.UserID, TriggerKind: "manual", Status: "running", StartedAt: time.Now()}
	ok, err := control.BeginScheduledRun(run, nil, nil)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, service.migrateJob(user.UserID, job.ID))
	require.False(t, control.AgendaOwns(user.UserID, job.ID))
	now := time.Now()
	run.FinishedAt = &now
	run.Status = "succeeded"
	require.NoError(t, control.FinishScheduledRun(run))
	_, phase, err := control.FreezeScheduledJob(user.UserID, job.ID)
	require.NoError(t, err)
	require.Equal(t, "frozen", phase)
	_, err = service.TriggerManualRun(user, job.ID)
	require.ErrorIs(t, err, store.ErrAgendaOwned)
	ok, err = control.BeginScheduledRun(&store.ScheduledRunRecord{UserID: user.UserID, JobID: job.ID, TriggerKind: "scheduled"}, job.NextRunAt, nil)
	require.False(t, ok)
	require.ErrorIs(t, err, store.ErrAgendaOwned)
	require.NoError(t, service.migrateJob(user.UserID, job.ID))
	require.NoError(t, service.migrateJob(user.UserID, job.ID))
	state := agendaState(t, service, user.UserID)
	require.Len(t, state.Items, 1)
	item := state.Items["item-"+job.ID]
	require.Equal(t, job.NextRunAt, item.Actions[0].NextAt)
	require.True(t, item.Actions[0].Enabled)
	history, err := service.ListRuns(user, job.ID, 50)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.NoError(t, service.ReturnScheduledJob(user, item.ID, 1))
	require.False(t, control.AgendaOwns(user.UserID, job.ID))
	require.True(t, agendaState(t, service, user.UserID).Items[item.ID].Deleted)
	due, err := control.ListDueScheduledJobs(job.NextRunAt.Add(time.Second), 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
}

func TestAgendaInterruptedNeedsVerification(t *testing.T) {
	service, _, _, user, _ := setupTestScheduler(t, &fakeActorTransport{})
	item := agenda.Item{ID: "item", Version: 1, Actions: []agenda.Action{}}
	run := agenda.Run{ID: "run", ItemID: item.ID, Version: 1, Status: "running"}
	_, err := service.journal.Append(user, journal.EventAgendaRunClaimed, "", "", "", "agenda", agenda.Fact{Item: &item, Run: &run})
	require.NoError(t, err)
	service.reconcileAgenda(time.Now(), true)
	require.Equal(t, "uncertain", agendaState(t, service, user.UserID).FindRun(item.ID, run.ID).Status)
	_, err = service.AgendaCommand(user, "agenda.verify", agenda.Command{RequestID: "verify", ItemID: item.ID, RunID: run.ID, Version: 1})
	require.NoError(t, err)
	require.Equal(t, "verified", agendaState(t, service, user.UserID).FindRun(item.ID, run.ID).Status)
}

func TestAgendaNonWatchAgentMarksChangedAndUsesActionTimezoneTitle(t *testing.T) {
	transport := &fakeActorTransport{reply: "今日暂未发布公示"}
	service, _, proj, user, ws := setupTestScheduler(t, transport)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	input := agenda.Command{RequestID: "non-watch", Item: agenda.Item{
		Title: "公示检查",
		Actions: []agenda.Action{{
			Name:         "公示检查",
			ExecutorKind: store.ExecutorKindAgentTurn,
			WorkspaceID:  ws,
			ScheduleKind: store.ScheduleKindCron,
			CronExpr:     "0 17 * * *",
			Timezone:     "Asia/Shanghai",
			Enabled:      true,
			Watch:        false,
			Payload:      json.RawMessage(`{"prompt":"检查官网","sessionMode":"new_thread"}`),
		}},
	}}
	receipt, err := service.AgendaCommand(user, "agenda.save", input)
	require.NoError(t, err)
	action := agendaState(t, service, user.UserID).Items[receipt.ItemID].Actions[0]
	accepted, err := service.AgendaCommand(user, "agenda.run", agenda.Command{
		ItemID:    receipt.ItemID,
		Version:   1,
		ActionID:  action.ID,
		RequestID: "run-1",
	})
	require.NoError(t, err)
	var finished *agenda.Run
	require.Eventually(t, func() bool {
		finished = agendaState(t, service, user.UserID).FindRun(receipt.ItemID, accepted.RunID)
		return finished != nil && finished.Status != "running"
	}, 4*time.Second, 10*time.Millisecond)
	require.Equal(t, store.RunStatusSucceeded, finished.Status)
	require.True(t, finished.Changed)
	require.NotEmpty(t, finished.ThreadID)
	st, err := proj.StateFor(user.UserID)
	require.NoError(t, err)
	th, ok := st.GetThread(finished.ThreadID)
	require.True(t, ok)
	require.Contains(t, th.Title, finished.StartedAt.In(loc).Format("01-02 15:04"))
}
