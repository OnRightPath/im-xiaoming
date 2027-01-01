package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Schedule, executor, policy, and run status constants.
var ErrAgendaOwned = errors.New("此任务已转入日程，请在日程中操作")

const (
	ScheduleKindCron     = "cron"
	ScheduleKindInterval = "interval"
	ScheduleKindOnce     = "once"

	ExecutorKindAgentTurn = "agent_turn"
	ExecutorKindCommand   = "command"

	SessionModeNewThread = "new_thread"
	SessionModeReuse     = "reuse"

	CommandModeShell             = "shell"
	CommandModeWorkspaceSnapshot = "workspace_snapshot"

	MisfireSkip    = "skip"
	MisfireRunOnce = "run_once"

	ConcurrencyForbid = "forbid"
	ConcurrencyAllow  = "allow"

	RunTriggerScheduled = "scheduled"
	RunTriggerManual    = "manual"

	RunStatusRunning   = "running"
	RunStatusSucceeded = "succeeded"
	RunStatusFailed    = "failed"
	RunStatusCancelled = "cancelled"
	RunStatusSkipped   = "skipped"

	maxRunsPerJob = 50
	tsLayoutUTC   = "2006-01-02T15:04:05.000Z"
)

// AgentTurnPayload configures an AI agent execution job.
type AgentTurnPayload struct {
	AgentID           string `json:"agentId,omitempty"`
	Model             string `json:"model,omitempty"`
	ThinkingEffort    string `json:"thinkingEffort,omitempty"`
	Prompt            string `json:"prompt"`
	SessionMode       string `json:"sessionMode,omitempty"`       // new_thread | reuse
	ThreadID          string `json:"threadId,omitempty"`          // bound thread when sessionMode == reuse
	AutoApprove       bool   `json:"autoApprove,omitempty"`       // true permits allow_once only; otherwise require approval or deny
	KeepRecentThreads int    `json:"keepRecentThreads,omitempty"` // auto-archive older scheduled threads beyond N
}

// CommandPayload configures a sandboxed shell command or Git snapshot backup job.
type CommandPayload struct {
	Mode           string `json:"mode,omitempty"`           // shell | workspace_snapshot
	Command        string `json:"command,omitempty"`        // shell script when mode == shell
	SnapshotLabel  string `json:"snapshotLabel,omitempty"`  // label prefix when mode == workspace_snapshot
	OnFailureAgent bool   `json:"onFailureAgent,omitempty"` // open AI diagnostic thread if command fails
	AgentID        string `json:"agentId,omitempty"`        // optional agent for failure diagnosis
}

// ScheduledJobRecord is a per-tenant recurring or one-shot task definition.
type ScheduledJobRecord struct {
	ID                string          `json:"id"`
	UserID            int64           `json:"userId"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	Enabled           bool            `json:"enabled"`
	ScheduleKind      string          `json:"scheduleKind"`
	CronExpr          string          `json:"cronExpr"`
	IntervalSec       int             `json:"intervalSec"`
	RunAt             *time.Time      `json:"runAt,omitempty"`
	Timezone          string          `json:"timezone"`
	ExecutorKind      string          `json:"executorKind"`
	WorkspaceID       string          `json:"workspaceId"`
	PayloadJSON       json.RawMessage `json:"payload"`
	MisfirePolicy     string          `json:"misfirePolicy"`
	ConcurrencyPolicy string          `json:"concurrencyPolicy"`
	TimeoutSec        int             `json:"timeoutSec"`
	NextRunAt         *time.Time      `json:"nextRunAt,omitempty"`
	LastRunAt         *time.Time      `json:"lastRunAt,omitempty"`
	LastRunID         string          `json:"lastRunId,omitempty"`
	LastStatus        string          `json:"lastStatus,omitempty"`
	LastError         string          `json:"lastError,omitempty"`
	CreatedAt         time.Time       `json:"createdAt"`
	UpdatedAt         time.Time       `json:"updatedAt"`
}

// ScheduledRunRecord captures a single execution instance of a ScheduledJobRecord.
type ScheduledRunRecord struct {
	ID            string     `json:"id"`
	JobID         string     `json:"jobId"`
	UserID        int64      `json:"userId"`
	TriggerKind   string     `json:"triggerKind"`
	Status        string     `json:"status"`
	ThreadID      string     `json:"threadId,omitempty"`
	StartedAt     time.Time  `json:"startedAt"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	DurationMs    int64      `json:"durationMs"`
	ExitCode      *int       `json:"exitCode,omitempty"`
	OutputSummary string     `json:"outputSummary"`
	ErrorText     string     `json:"errorText,omitempty"`
}

func formatNullableTS(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(tsLayoutUTC)
}

func formatRequiredTS(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(tsLayoutUTC)
}

func parseTSString(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		tsLayoutUTC,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, s); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

func parseNullableTS(ns sql.NullString) *time.Time {
	if !ns.Valid {
		return nil
	}
	t, ok := parseTSString(ns.String)
	if !ok {
		return nil
	}
	return &t
}

func parseRequiredTS(ns sql.NullString) time.Time {
	if t := parseNullableTS(ns); t != nil {
		return *t
	}
	return time.Time{}
}

func normalizeJSONObject(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return "{}"
	}
	return trimmed
}

// --- Scheduled Jobs ---

const scheduledJobSelectCols = `
	id, user_id, name, description, enabled, schedule_kind, cron_expr, interval_sec,
	run_at, timezone, executor_kind, workspace_id, payload_json,
	misfire_policy, concurrency_policy, timeout_sec, next_run_at, last_run_at,
	last_run_id, last_status, last_error, created_at, updated_at
`

func scanScheduledJob(s rowScanner) (*ScheduledJobRecord, error) {
	var j ScheduledJobRecord
	var enabled int
	var runAtStr, nextRunStr, lastRunStr, createdStr, updatedStr sql.NullString
	var payloadStr string
	err := s.Scan(
		&j.ID, &j.UserID, &j.Name, &j.Description, &enabled, &j.ScheduleKind, &j.CronExpr, &j.IntervalSec,
		&runAtStr, &j.Timezone, &j.ExecutorKind, &j.WorkspaceID, &payloadStr,
		&j.MisfirePolicy, &j.ConcurrencyPolicy, &j.TimeoutSec, &nextRunStr, &lastRunStr,
		&j.LastRunID, &j.LastStatus, &j.LastError, &createdStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	j.Enabled = enabled != 0
	j.RunAt = parseNullableTS(runAtStr)
	j.NextRunAt = parseNullableTS(nextRunStr)
	j.LastRunAt = parseNullableTS(lastRunStr)
	j.PayloadJSON = json.RawMessage(normalizeJSONObject(json.RawMessage(payloadStr)))
	j.CreatedAt = parseRequiredTS(createdStr)
	j.UpdatedAt = parseRequiredTS(updatedStr)
	return &j, nil
}

func (s *ControlStore) UpsertScheduledJob(j *ScheduledJobRecord) error {
	if j == nil {
		return errors.New("job is nil")
	}
	now := formatRequiredTS(time.Now().UTC())
	payloadStr := normalizeJSONObject(j.PayloadJSON)

	s.wmu.Lock()
	defer s.wmu.Unlock()
	result, err := s.db.Exec(`
		INSERT INTO scheduled_jobs (
			id, user_id, name, description, enabled, schedule_kind, cron_expr, interval_sec,
			run_at, timezone, executor_kind, workspace_id, payload_json,
			misfire_policy, concurrency_policy, timeout_sec, next_run_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			description = excluded.description,
			enabled = excluded.enabled,
			schedule_kind = excluded.schedule_kind,
			cron_expr = excluded.cron_expr,
			interval_sec = excluded.interval_sec,
			run_at = excluded.run_at,
			timezone = excluded.timezone,
			executor_kind = excluded.executor_kind,
			workspace_id = excluded.workspace_id,
			payload_json = excluded.payload_json,
			misfire_policy = excluded.misfire_policy,
			concurrency_policy = excluded.concurrency_policy,
			timeout_sec = excluded.timeout_sec,
			next_run_at = excluded.next_run_at,
			updated_at = excluded.updated_at
		WHERE scheduled_jobs.user_id = excluded.user_id AND NOT EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=scheduled_jobs.id AND phase!='legacy')
	`,
		j.ID, j.UserID, j.Name, j.Description, b2i(j.Enabled), j.ScheduleKind, j.CronExpr, j.IntervalSec,
		formatNullableTS(j.RunAt), j.Timezone, j.ExecutorKind, j.WorkspaceID, payloadStr,
		j.MisfirePolicy, j.ConcurrencyPolicy, j.TimeoutSec, formatNullableTS(j.NextRunAt),
		now, now,
	)
	if err == nil {
		if count, _ := result.RowsAffected(); count == 0 {
			return ErrAgendaOwned
		}
	}
	return err
}

func (s *ControlStore) GetScheduledJobForUser(userID int64, id string) (*ScheduledJobRecord, error) {
	return scanScheduledJob(s.db.QueryRow(
		`SELECT `+scheduledJobSelectCols+` FROM scheduled_jobs WHERE user_id = ? AND id = ?`,
		userID, strings.TrimSpace(id),
	))
}

func (s *ControlStore) ListScheduledJobsForUser(userID int64) ([]*ScheduledJobRecord, error) {
	rows, err := s.db.Query(
		`SELECT `+scheduledJobSelectCols+` FROM scheduled_jobs WHERE user_id = ? ORDER BY enabled DESC, created_at DESC, id ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScheduledJobRecord
	for rows.Next() {
		rec, err := scanScheduledJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ControlStore) DeleteScheduledJobForUser(userID int64, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	jobID := strings.TrimSpace(id)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM scheduled_jobs WHERE user_id = ? AND id = ? AND NOT EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=scheduled_jobs.id AND phase!='legacy')`, userID, jobID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var agendaOwned bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_jobs j JOIN agenda_ownership o ON o.job_id=j.id WHERE j.user_id = ? AND j.id = ? AND o.phase != 'legacy')`, userID, jobID).Scan(&agendaOwned); err != nil {
			return err
		}
		if agendaOwned {
			return ErrAgendaOwned
		}
		return ErrNotFound
	}
	return tx.Commit()
}

// ListDueScheduledJobs returns enabled jobs whose next_run_at is at or before now.
func (s *ControlStore) ListDueScheduledJobs(now time.Time, limit int) ([]*ScheduledJobRecord, error) {
	// SQLite LIMIT -1 is used only for startup reconciliation.
	if limit == 0 {
		limit = 64
	}
	rows, err := s.db.Query(
		`SELECT `+scheduledJobSelectCols+`
		 FROM scheduled_jobs
		 WHERE enabled = 1 AND next_run_at IS NOT NULL AND next_run_at <= ?
 AND NOT EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=scheduled_jobs.id AND phase!='legacy')
		 ORDER BY next_run_at ASC
		 LIMIT ?`,
		formatRequiredTS(now), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScheduledJobRecord
	for rows.Next() {
		rec, err := scanScheduledJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ControlStore) UpdateScheduledJobState(jobID string, enabled bool, nextRunAt *time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	now := formatRequiredTS(time.Now().UTC())
	result, err := s.db.Exec(
		`UPDATE scheduled_jobs SET enabled = ?, next_run_at = ?, updated_at = ? WHERE id = ? AND NOT EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=scheduled_jobs.id AND phase!='legacy')`,
		b2i(enabled), formatNullableTS(nextRunAt), now, jobID,
	)
	if err == nil {
		if count, _ := result.RowsAffected(); count == 0 {
			return ErrAgendaOwned
		}
	}
	return err
}

func (s *ControlStore) UpdateScheduledJobPayload(userID int64, jobID string, payload json.RawMessage) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	now := formatRequiredTS(time.Now().UTC())
	_, err := s.db.Exec(
		`UPDATE scheduled_jobs SET payload_json = ?, updated_at = ? WHERE user_id = ? AND id = ? AND NOT EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=scheduled_jobs.id AND phase!='legacy')`,
		normalizeJSONObject(payload), now, userID, jobID,
	)
	return err
}

func (s *ControlStore) UpdateScheduledJobLastRun(jobID, runID, status, errText string, ranAt time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	now := formatRequiredTS(time.Now().UTC())
	_, err := s.db.Exec(
		`UPDATE scheduled_jobs
		 SET last_run_at = ?, last_run_id = ?, last_status = ?, last_error = ?, updated_at = ?
		 WHERE id = ?`,
		formatRequiredTS(ranAt), runID, status, errText, now, jobID,
	)
	return err
}

// --- Scheduled Runs ---

const scheduledRunSelectCols = `
	id, job_id, user_id, trigger_kind, status, thread_id, started_at,
	finished_at, duration_ms, exit_code, output_summary, error_text
`

func scanScheduledRun(s rowScanner) (*ScheduledRunRecord, error) {
	var r ScheduledRunRecord
	var startedStr, finishedStr sql.NullString
	var exitCode sql.NullInt64
	err := s.Scan(
		&r.ID, &r.JobID, &r.UserID, &r.TriggerKind, &r.Status, &r.ThreadID, &startedStr,
		&finishedStr, &r.DurationMs, &exitCode, &r.OutputSummary, &r.ErrorText,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.StartedAt = parseRequiredTS(startedStr)
	r.FinishedAt = parseNullableTS(finishedStr)
	if exitCode.Valid {
		v := int(exitCode.Int64)
		r.ExitCode = &v
	}
	return &r, nil
}

func (s *ControlStore) BeginScheduledRun(r *ScheduledRunRecord, expected, next *time.Time) (bool, error) {
	if r == nil || (r.TriggerKind == RunTriggerScheduled) != (expected != nil) {
		return false, errors.New("invalid run or claim")
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var allowed bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE id=? AND user_id=? AND NOT EXISTS
 (SELECT 1 FROM agenda_ownership WHERE job_id=? AND phase!='legacy'))`, r.JobID, r.UserID, r.JobID).Scan(&allowed); err != nil {
		return false, err
	}
	if !allowed {
		return false, ErrAgendaOwned
	}
	if expected != nil {
		result, err := tx.Exec(`UPDATE scheduled_jobs SET next_run_at = ?, enabled = ?, updated_at = ?
			WHERE id = ? AND user_id = ? AND enabled = 1 AND next_run_at = ?`,
			formatNullableTS(next), b2i(next != nil), formatRequiredTS(r.StartedAt), r.JobID, r.UserID, formatRequiredTS(*expected))
		if err != nil {
			return false, err
		}
		if count, err := result.RowsAffected(); err != nil || count == 0 {
			return false, err
		}
	}
	_, err = tx.Exec(`
		INSERT INTO scheduled_runs (
			id, job_id, user_id, trigger_kind, status, thread_id, started_at,
			finished_at, duration_ms, exit_code, output_summary, error_text
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.JobID, r.UserID, r.TriggerKind, r.Status, r.ThreadID, formatRequiredTS(r.StartedAt),
		formatNullableTS(r.FinishedAt), r.DurationMs, r.ExitCode, r.OutputSummary, r.ErrorText,
	)
	if err != nil {
		return false, err
	}
	// Bound run history per job so control.db never grows without limit.
	_, err = tx.Exec(`
		DELETE FROM scheduled_runs
		WHERE job_id = ? AND status != 'running' AND id NOT IN (
			SELECT id FROM scheduled_runs WHERE job_id = ? ORDER BY started_at DESC LIMIT ?
		)`, r.JobID, r.JobID, maxRunsPerJob)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *ControlStore) UpdateScheduledRunThread(runID, threadID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`UPDATE scheduled_runs SET thread_id = ? WHERE id = ?`, threadID, runID)
	return err
}

func (s *ControlStore) FinishScheduledRun(r *ScheduledRunRecord) error {
	if r == nil {
		return errors.New("run is nil")
	}
	var exitCode any
	if r.ExitCode != nil {
		exitCode = *r.ExitCode
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`
		UPDATE scheduled_runs
		SET status = ?, thread_id = ?, finished_at = ?, duration_ms = ?,
		    exit_code = ?, output_summary = ?, error_text = ?
		WHERE id = ?`,
		r.Status, r.ThreadID, formatNullableTS(r.FinishedAt), r.DurationMs,
		exitCode, r.OutputSummary, r.ErrorText, r.ID,
	)
	return err
}

func (s *ControlStore) GetScheduledRunForUser(userID int64, runID string) (*ScheduledRunRecord, error) {
	return scanScheduledRun(s.db.QueryRow(
		`SELECT `+scheduledRunSelectCols+` FROM scheduled_runs WHERE user_id = ? AND id = ?`,
		userID, strings.TrimSpace(runID),
	))
}

func (s *ControlStore) ListScheduledRunsForJob(userID int64, jobID string, limit int) ([]*ScheduledRunRecord, error) {
	if limit <= 0 || limit > maxRunsPerJob {
		limit = 20
	}
	rows, err := s.db.Query(
		`SELECT `+scheduledRunSelectCols+`
		 FROM scheduled_runs WHERE user_id = ? AND job_id = ?
		 ORDER BY started_at DESC LIMIT ?`,
		userID, strings.TrimSpace(jobID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScheduledRunRecord
	for rows.Next() {
		rec, err := scanScheduledRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ControlStore) ListRecentScheduledRunsForUser(userID int64, limit int) ([]*ScheduledRunRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.db.Query(
		`SELECT `+scheduledRunSelectCols+`
		 FROM scheduled_runs WHERE user_id = ?
		 ORDER BY started_at DESC LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScheduledRunRecord
	for rows.Next() {
		rec, err := scanScheduledRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MarkStaleRunningRunsFailed reconciles runs that were interrupted by an unclean process exit.
func (s *ControlStore) MarkStaleRunningRunsFailed(now time.Time) (int64, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ts := formatRequiredTS(now)
	res, err := tx.Exec(
		`UPDATE scheduled_runs
		 SET status = ?, finished_at = ?, error_text = CASE WHEN error_text = '' THEN 'interrupted by server restart' ELSE error_text END
		 WHERE status = ?`,
		RunStatusFailed, ts, RunStatusRunning,
	)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(
		`UPDATE scheduled_jobs
		 SET last_status = ?, last_error = CASE WHEN last_error = '' THEN 'interrupted by server restart' ELSE last_error END, updated_at = ?
		 WHERE last_status = ?`,
		RunStatusFailed, ts, RunStatusRunning,
	); err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
