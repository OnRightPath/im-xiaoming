package journal

import "encoding/json"

// PracticeRow is a private query over the tenant log. The partial SQLite
// indexes are maintained in the same transaction as each append. Never put
// answer data into the bootstrap, thread history or public event stream.
type PracticeRow struct {
	Seq       uint64
	ID        string
	Record    json.RawMessage
	Assisted  bool
	Withdrawn bool
}

// PracticePage returns immutable submissions as of through, with subsequent
// corrections applied even when they lie outside the requested page.
func (e *Engine) PracticePage(userID int64, workspace string, through, before uint64, id string, limit int) ([]PracticeRow, error) {
	return e.practicePage(userID, workspace, through, before, id, nil, false, false, limit)
}

func (e *Engine) PracticeActivePage(userID int64, workspace string, through, before uint64, limit int) ([]PracticeRow, error) {
	return e.practicePage(userID, workspace, through, before, "", nil, true, false, limit)
}

func (e *Engine) PracticeGoalPage(userID int64, workspace string, through uint64, topics []string, limit int) ([]PracticeRow, error) {
	if len(topics) == 0 {
		return nil, nil
	}
	return e.practicePage(userID, workspace, through, 0, "", topics, true, false, limit)
}

// PracticeTimeline orders by the last actual submission, including when
// an older answer was saved later than a newer one.
func (e *Engine) PracticeTimeline(userID int64, workspace string, through uint64, topic string, limit int) ([]PracticeRow, error) {
	return e.practicePage(userID, workspace, through, 0, "", []string{topic}, true, true, limit)
}

func (e *Engine) practicePage(userID int64, workspace string, through, before uint64, id string, topics []string, activeOnly, byAttempt bool, limit int) ([]PracticeRow, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)
	const status = `EXISTS(SELECT 1 FROM events AS change
        WHERE change.kind='learn.practice.changed' AND change.workspace_id=original.workspace_id
          AND json_extract(change.payload_json,'$.id')=json_extract(original.payload_json,'$.id')
          AND change.seq>original.seq AND change.seq<=? AND json_extract(change.payload_json,'$.action')=?)`
	query := `SELECT seq,json_extract(payload_json,'$.id'),json_extract(payload_json,'$.record'),` + status + "," + status + `
        FROM events AS original
        WHERE kind='learn.practice.changed' AND workspace_id=? AND seq<=?
          AND seq>coalesce((SELECT max(seq) FROM events WHERE kind='workspace.deleted' AND workspace_id=? AND seq<=?),0)
          AND json_extract(payload_json,'$.action')='save'`
	args := []any{through, "correct", through, "withdraw", workspace, through, workspace, through}
	if before > 0 {
		query += " AND seq<?"
		args = append(args, before)
	}
	if id != "" {
		query += " AND json_extract(payload_json,'$.id')=?"
		args = append(args, id)
	}
	if activeOnly {
		query += " AND NOT " + status
		args = append(args, through, "withdraw")
	}
	if len(topics) > 0 {
		query += " AND json_extract(original.payload_json,'$.record.topic') IN ("
		for index, topic := range topics {
			if index > 0 {
				query += ","
			}
			query += "?"
			args = append(args, topic)
		}
		query += ")"
	}
	if byAttempt {
		query += ` ORDER BY (SELECT max(julianday(json_extract(step.value,'$.at'))) FROM json_each(original.payload_json,'$.record.steps') step WHERE json_extract(step.value,'$.kind')='submit') DESC, seq DESC`
	} else {
		query += " ORDER BY seq DESC"
	}
	rows, err := tl.db.Query(query+" LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PracticeRow
	for rows.Next() {
		var row PracticeRow
		var raw string
		if err := rows.Scan(&row.Seq, &row.ID, &raw, &row.Assisted, &row.Withdrawn); err != nil {
			return nil, err
		}
		if !row.Withdrawn {
			row.Record = json.RawMessage(raw)
		}
		list = append(list, row)
	}
	return list, rows.Err()
}

// PracticeSeen excludes revoked records, even outside the current history page.
func (e *Engine) PracticeSeen(userID int64, workspace string, through uint64, fingerprint string) (bool, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return false, err
	}
	defer e.releaseLog(tl)
	var seen bool
	err = tl.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM events AS original
 WHERE kind='learn.practice.changed' AND workspace_id=? AND seq<=? AND json_extract(payload_json,'$.fingerprint')=?
 AND seq>coalesce((SELECT max(seq) FROM events WHERE kind='workspace.deleted' AND workspace_id=? AND seq<=?),0)
 AND NOT EXISTS(SELECT 1 FROM events AS change
  WHERE change.kind='learn.practice.changed' AND change.workspace_id=original.workspace_id
    AND json_extract(change.payload_json,'$.id')=json_extract(original.payload_json,'$.id')
    AND change.seq>original.seq AND change.seq<=? AND json_extract(change.payload_json,'$.action')='withdraw'))`, workspace, through, fingerprint, workspace, through, through).Scan(&seen)
	return seen, err
}
