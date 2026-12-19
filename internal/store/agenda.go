package store

import (
	"time"
)

type AgendaDue struct {
	UserID   int64
	ItemID   string
	ActionID string
	Revision int
	Key      string
	At       int64
	LegacyID string
}

func (s *ControlStore) IndexAgenda(userID int64, seq uint64, entries []AgendaDue) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO agenda_cursor(user_id,seq) VALUES(?,?)
  ON CONFLICT(user_id) DO UPDATE SET seq=excluded.seq WHERE agenda_cursor.seq<=excluded.seq`, userID, seq)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	if _, err := tx.Exec("DELETE FROM agenda_due WHERE user_id=?", userID); err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := tx.Exec(`INSERT INTO agenda_due(user_id,item_id,action_id,revision,trigger_key,due_ms,legacy_id)
  VALUES(?,?,?,?,?,?,?)`, userID, entry.ItemID, entry.ActionID, entry.Revision, entry.Key, entry.At, entry.LegacyID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) DueAgenda(now time.Time) ([]AgendaDue, error) {
	rows, err := s.db.Query(`SELECT d.user_id,d.item_id,d.action_id,d.revision,d.trigger_key,d.due_ms,d.legacy_id
 FROM agenda_due d JOIN users u ON d.user_id=u.id
 LEFT JOIN agenda_ownership o ON d.legacy_id=o.job_id
 WHERE u.disabled=0 AND d.due_ms<=? AND (d.legacy_id='' OR o.phase='agenda') ORDER BY d.due_ms LIMIT 128`, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []AgendaDue
	for rows.Next() {
		var entry AgendaDue
		if err := rows.Scan(&entry.UserID, &entry.ItemID, &entry.ActionID, &entry.Revision, &entry.Key, &entry.At, &entry.LegacyID); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
