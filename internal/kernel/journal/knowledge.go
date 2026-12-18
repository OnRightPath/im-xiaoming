package journal

import "encoding/json"

// ReplayKnowledge reads the private revisions of this workspace incarnation.
func (e *Engine) ReplayKnowledge(userID int64, workspace string, through uint64, apply func(json.RawMessage) error) (uint64, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return 0, err
	}
	defer e.releaseLog(tl)
	rows, err := tl.db.Query(`SELECT seq,payload_json FROM events
 WHERE kind='learn.graph.revised' AND workspace_id=? AND seq<=?
 AND seq>coalesce((SELECT max(seq) FROM events WHERE kind='workspace.deleted' AND workspace_id=? AND seq<=?),0)
 ORDER BY seq`, workspace, through, workspace, through)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var revision uint64
	for rows.Next() {
		var data string
		if err := rows.Scan(&revision, &data); err != nil {
			return 0, err
		}
		if err := apply(json.RawMessage(data)); err != nil {
			return 0, err
		}
	}
	return revision, rows.Err()
}
