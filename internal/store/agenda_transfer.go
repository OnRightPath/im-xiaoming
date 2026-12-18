package store

import (
	"database/sql"
	"errors"
	"time"
)

type AgendaTransfer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Enabled bool   `json:"enabled"`
}

func (s *ControlStore) AgendaTransfers(userID int64) ([]AgendaTransfer, error) {
	rows, err := s.db.Query(`SELECT j.id, j.name, COALESCE(o.phase, 'waiting'), j.enabled
		FROM scheduled_jobs j LEFT JOIN agenda_ownership o ON o.job_id=j.id
		WHERE j.user_id=? AND (o.phase IS NULL OR o.phase!='agenda') ORDER BY j.created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var transfers []AgendaTransfer
	for rows.Next() {
		var transfer AgendaTransfer
		if err := rows.Scan(&transfer.ID, &transfer.Name, &transfer.Phase, &transfer.Enabled); err != nil {
			return nil, err
		}
		transfers = append(transfers, transfer)
	}
	return transfers, rows.Err()
}

func (s *ControlStore) FreezeScheduledJob(userID int64, id string) (*ScheduledJobRecord, string, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT OR IGNORE INTO agenda_ownership(job_id,phase)
 SELECT id,'frozen' FROM scheduled_jobs WHERE id=? AND user_id=? AND NOT EXISTS
 (SELECT 1 FROM scheduled_runs WHERE job_id=? AND status='running')`, id, userID, id)
	if err != nil {
		return nil, "", err
	}
	var phase string
	err = tx.QueryRow(`SELECT phase FROM agenda_ownership JOIN scheduled_jobs ON job_id=id WHERE id=? AND user_id=?`, id, userID).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	job, err := scanScheduledJob(tx.QueryRow("SELECT "+scheduledJobSelectCols+" FROM scheduled_jobs WHERE id=? AND user_id=?", id, userID))
	if err != nil {
		return nil, "", err
	}
	return job, phase, tx.Commit()
}

func (s *ControlStore) AgendaOwns(userID int64, id string) bool {
	var phase string
	err := s.db.QueryRow(`SELECT phase FROM agenda_ownership JOIN scheduled_jobs ON job_id=id WHERE id=? AND user_id=?`, id, userID).Scan(&phase)
	return err == nil && phase == "agenda"
}

func (s *ControlStore) TransferScheduledJob(userID int64, id, from, to string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	result, err := s.db.Exec(`UPDATE agenda_ownership SET phase=? WHERE job_id=? AND phase=? AND EXISTS
 (SELECT 1 FROM scheduled_jobs WHERE id=? AND user_id=?)`, to, id, from, id, userID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrAgendaOwned
	}
	return nil
}

func (s *ControlStore) RestoreScheduledJob(job *ScheduledJobRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE scheduled_jobs SET name=?,description=?,enabled=?,schedule_kind=?,cron_expr=?,interval_sec=?,run_at=?,timezone=?,
 executor_kind=?,workspace_id=?,payload_json=?,misfire_policy=?,concurrency_policy=?,timeout_sec=?,next_run_at=?,updated_at=?
 WHERE id=? AND user_id=? AND EXISTS (SELECT 1 FROM agenda_ownership WHERE job_id=? AND phase='returning')`,
		job.Name, job.Description, boolToInt(job.Enabled), job.ScheduleKind, job.CronExpr, job.IntervalSec, formatNullableTS(job.RunAt), job.Timezone,
		job.ExecutorKind, job.WorkspaceID, normalizeJSONObject(job.PayloadJSON), job.MisfirePolicy, job.ConcurrencyPolicy, job.TimeoutSec,
		formatNullableTS(job.NextRunAt), formatRequiredTS(time.Now()), job.ID, job.UserID, job.ID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrAgendaOwned
	}
	if _, err := tx.Exec("UPDATE agenda_ownership SET phase='legacy' WHERE job_id=?", job.ID); err != nil {
		return err
	}
	return tx.Commit()
}
