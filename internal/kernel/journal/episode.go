package journal

import "encoding/json"

type EpisodeRow struct {
	Seq                  uint64
	Record               json.RawMessage
	Corrected, Withdrawn bool
}

// EpisodePage folds corrections and withdrawals before paginating. An explicit
// ID lookup includes tombstones for idempotent retries, never for reuse.
func (e *Engine) EpisodePage(userID int64, workspace string, through, before uint64, id string, limit int) ([]EpisodeRow, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)
	const status = `EXISTS(SELECT 1 FROM events AS change
        WHERE change.kind='learn.episode.changed' AND change.workspace_id=original.workspace_id
          AND json_extract(change.payload_json,'$.id')=json_extract(original.payload_json,'$.id')
          AND change.seq>original.seq AND change.seq<=? AND json_extract(change.payload_json,'$.action')=?)`
	query := `SELECT seq,json_extract(payload_json,'$.record'),` + status + "," + status + `
        FROM events AS original
        WHERE kind='learn.episode.changed' AND workspace_id=? AND seq<=?
          AND seq>coalesce((SELECT max(seq) FROM events WHERE kind='workspace.deleted' AND workspace_id=? AND seq<=?),0)
          AND json_extract(payload_json,'$.action')='save'`
	args := []any{through, "correct", through, "withdraw", workspace, through, workspace, through}
	if id != "" {
		query += " AND json_extract(payload_json,'$.id')=?"
		args = append(args, id)
	} else {
		query += " AND NOT " + status
		args = append(args, through, "withdraw")
	}
	if before > 0 {
		query += " AND seq<?"
		args = append(args, before)
	}
	rows, err := tl.db.Query(query+" ORDER BY seq DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []EpisodeRow
	for rows.Next() {
		var r EpisodeRow
		var data string
		if err := rows.Scan(&r.Seq, &data, &r.Corrected, &r.Withdrawn); err != nil {
			return nil, err
		}
		r.Record = json.RawMessage(data)
		list = append(list, r)
	}
	return list, rows.Err()
}

// A competing edit, an agent response, or a restore may have supplied the
// crucial step. Read only event kinds, never look inside old conversations.
func (e *Engine) EpisodeInterference(userID int64, workspace, path string, after, before uint64) (bool, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return false, err
	}
	defer e.releaseLog(tl)
	var found bool
	err = tl.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM events WHERE workspace_id=? AND seq>? AND seq<? AND
        (kind IN ('turn.started','turn.text_delta','turn.tool','turn.patch','snapshot.restored','workspace.deleted','workspace.updated')
        OR (kind='workspace.file.mutated' AND json_extract(payload_json,'$.path')=?)))`, workspace, after, before, path).Scan(&found)
	return found, err
}
