package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func createTestUserForSchedule(t *testing.T, cs *ControlStore, username string) *UserRecord {
	t.Helper()
	u := &UserRecord{
		Username:      username,
		PasswordHash:  "hash",
		DisplayName:   username,
		Role:          "user",
		WorkspaceRoot: t.TempDir(),
		SkillsRoot:    t.TempDir(),
		AllowedAgents: []string{"*"},
		AllowedModels: []string{"*"},
	}
	require.NoError(t, cs.CreateUser(u))
	return u
}

func TestScheduledJobsClaimAndRuns(t *testing.T) {
	cs, err := NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer cs.Close()

	u1 := createTestUserForSchedule(t, cs, "alice")
	u2 := createTestUserForSchedule(t, cs, "bob")

	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	job := &ScheduledJobRecord{
		ID:                "job-1",
		UserID:            u1.ID,
		Name:              "Daily Academic Digest",
		Enabled:           true,
		ScheduleKind:      ScheduleKindCron,
		CronExpr:          "0 8 * * *",
		Timezone:          "Asia/Shanghai",
		ExecutorKind:      ExecutorKindAgentTurn,
		WorkspaceID:       "ws-1",
		PayloadJSON:       json.RawMessage(`{"prompt":"summarize arxiv"}`),
		MisfirePolicy:     MisfireSkip,
		ConcurrencyPolicy: ConcurrencyForbid,
		TimeoutSec:        600,
		NextRunAt:         &t0,
	}
	require.NoError(t, cs.UpsertScheduledJob(job))

	// Bob cannot read or delete Alice's job.
	_, err = cs.GetScheduledJobForUser(u2.ID, "job-1")
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, cs.DeleteScheduledJobForUser(u2.ID, "job-1"), ErrNotFound)

	// Due query returns job at t0.
	due, err := cs.ListDueScheduledJobs(t0, 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, "job-1", due[0].ID)

	run := &ScheduledRunRecord{
		ID:          "run-1",
		JobID:       "job-1",
		UserID:      u1.ID,
		TriggerKind: RunTriggerScheduled,
		Status:      RunStatusRunning,
		StartedAt:   t0,
	}
	_, err = cs.db.Exec(`CREATE TRIGGER fail_run BEFORE INSERT ON scheduled_runs BEGIN SELECT RAISE(ABORT, 'cannot store run'); END`)
	require.NoError(t, err)
	claimed, err := cs.BeginScheduledRun(run, &t0, nil)
	require.ErrorContains(t, err, "cannot store run")
	require.False(t, claimed)
	due, err = cs.ListDueScheduledJobs(t0, 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
	_, err = cs.db.Exec("DROP TRIGGER fail_run")
	require.NoError(t, err)
	claimed, err = cs.BeginScheduledRun(run, &t0, &t1)
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = cs.BeginScheduledRun(run, &t0, &t1)
	require.NoError(t, err)
	require.False(t, claimed)
	require.NoError(t, cs.UpdateScheduledJobLastRun("job-1", "run-1", RunStatusRunning, "", t0))

	recovered, err := cs.MarkStaleRunningRunsFailed(t0.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(1), recovered)

	runs, err := cs.ListScheduledRunsForJob(u1.ID, "job-1", 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, RunStatusFailed, runs[0].Status)
	require.Contains(t, runs[0].ErrorText, "server restart")
}

func TestScheduledJobsDeleteAgendaOwnedAndStaleRollback(t *testing.T) {
	cs, err := NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer cs.Close()

	u1 := createTestUserForSchedule(t, cs, "alice")
	u2 := createTestUserForSchedule(t, cs, "bob")

	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	job := &ScheduledJobRecord{
		ID:                "job-agenda",
		UserID:            u1.ID,
		Name:              "Agenda Job",
		Enabled:           true,
		ScheduleKind:      ScheduleKindInterval,
		IntervalSec:       3600,
		Timezone:          "UTC",
		ExecutorKind:      ExecutorKindCommand,
		PayloadJSON:       json.RawMessage(`{"command":"echo hi"}`),
		MisfirePolicy:     MisfireSkip,
		ConcurrencyPolicy: ConcurrencyForbid,
		TimeoutSec:        60,
		NextRunAt:         &t0,
	}
	require.NoError(t, cs.UpsertScheduledJob(job))

	// Freeze job into agenda_ownership -> owner gets ErrAgendaOwned, other user still gets ErrNotFound.
	_, phase, err := cs.FreezeScheduledJob(u1.ID, job.ID)
	require.NoError(t, err)
	require.Equal(t, "frozen", phase)

	require.ErrorIs(t, cs.DeleteScheduledJobForUser(u1.ID, job.ID), ErrAgendaOwned)
	require.ErrorIs(t, cs.DeleteScheduledJobForUser(u2.ID, job.ID), ErrNotFound)
	require.ErrorIs(t, cs.DeleteScheduledJobForUser(u1.ID, "nonexistent"), ErrNotFound)

	// MarkStaleRunningRunsFailed must roll back scheduled_runs if scheduled_jobs update fails.
	job2 := &ScheduledJobRecord{
		ID:                "job-stale",
		UserID:            u1.ID,
		Name:              "Stale Job",
		Enabled:           true,
		ScheduleKind:      ScheduleKindInterval,
		IntervalSec:       3600,
		Timezone:          "UTC",
		ExecutorKind:      ExecutorKindCommand,
		PayloadJSON:       json.RawMessage(`{"command":"echo hi"}`),
		MisfirePolicy:     MisfireSkip,
		ConcurrencyPolicy: ConcurrencyForbid,
		TimeoutSec:        60,
		NextRunAt:         &t0,
	}
	require.NoError(t, cs.UpsertScheduledJob(job2))
	run := &ScheduledRunRecord{
		ID:          "run-stale",
		JobID:       job2.ID,
		UserID:      u1.ID,
		TriggerKind: RunTriggerManual,
		Status:      RunStatusRunning,
		StartedAt:   t0,
	}
	ok, err := cs.BeginScheduledRun(run, nil, nil)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, cs.UpdateScheduledJobLastRun(job2.ID, run.ID, RunStatusRunning, "", t0))

	_, err = cs.db.Exec(`CREATE TRIGGER block_stale_job_update BEFORE UPDATE ON scheduled_jobs
		BEGIN SELECT RAISE(ABORT, 'stale job update blocked'); END`)
	require.NoError(t, err)

	_, err = cs.MarkStaleRunningRunsFailed(t0.Add(time.Minute))
	require.ErrorContains(t, err, "stale job update blocked")

	gotRun, err := cs.GetScheduledRunForUser(u1.ID, run.ID)
	require.NoError(t, err)
	require.Equal(t, RunStatusRunning, gotRun.Status, "scheduled_runs update must roll back if scheduled_jobs update fails")

	_, err = cs.db.Exec(`DROP TRIGGER block_stale_job_update`)
	require.NoError(t, err)

	n, err := cs.MarkStaleRunningRunsFailed(t0.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	gotRun, err = cs.GetScheduledRunForUser(u1.ID, run.ID)
	require.NoError(t, err)
	require.Equal(t, RunStatusFailed, gotRun.Status)
	gotJob, err := cs.GetScheduledJobForUser(u1.ID, job2.ID)
	require.NoError(t, err)
	require.Equal(t, RunStatusFailed, gotJob.LastStatus)
}
