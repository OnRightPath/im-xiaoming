package journal

import (
	"database/sql"
	"encoding/json"
	"errors"

	"im-xiaoming/internal/kernel/agenda"
)

func (engine *Engine) HasAgenda(userID int64) (bool, error) {
	log, err := engine.acquireLog(userID)
	if err != nil {
		return false, err
	}
	defer engine.releaseLog(log)
	var exists bool
	err = log.db.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE kind IN (?,?,?))", EventAgendaItemSaved, EventAgendaItemImported, EventAgendaRunClaimed).Scan(&exists)
	return exists, err
}

func (engine *Engine) SaveAgendaResult(userID int64, runID, body string) error {
	log, err := engine.acquireLog(userID)
	if err != nil {
		return err
	}
	defer engine.releaseLog(log)
	log.wmu.Lock()
	defer log.wmu.Unlock()
	_, err = log.db.Exec("INSERT OR IGNORE INTO agenda_results(run_id,body) VALUES (?,?)", runID, body)
	return err
}

func (engine *Engine) AgendaResult(userID int64, runID string) (string, error) {
	log, err := engine.acquireLog(userID)
	if err != nil {
		return "", err
	}
	defer engine.releaseLog(log)
	var result string
	err = log.db.QueryRow("SELECT body FROM agenda_results WHERE run_id=?", runID).Scan(&result)
	return result, err
}

func (engine *Engine) AgendaHistory(userID int64, itemID string, before uint64) ([]agenda.Run, uint64, error) {
	log, err := engine.acquireLog(userID)
	if err != nil {
		return nil, 0, err
	}
	defer engine.releaseLog(log)
	if before == 0 {
		before = 1<<63 - 1
	}
	rows, err := log.db.Query(`SELECT seq,payload_json FROM events WHERE kind=? AND seq<? AND json_extract(payload_json,'$.run.itemId')=?
 ORDER BY seq DESC LIMIT 21`, EventAgendaRunFinished, before, itemID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	runs := []agenda.Run{}
	var cursor uint64
	for rows.Next() {
		if len(runs) == 20 {
			return runs, cursor, nil
		}
		var payload []byte
		var fact agenda.Fact
		if err := rows.Scan(&cursor, &payload); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(payload, &fact); err != nil {
			return nil, 0, err
		}
		if fact.Run != nil {
			runs = append(runs, *fact.Run)
		}
	}
	return runs, 0, rows.Err()
}

// AgendaRetrySource checks durable history, including attempts that have
// rolled out of the bounded projection. The caller commits with AppendAtSeq.
func (engine *Engine) AgendaRetrySource(userID int64, itemID, runID string) (*agenda.Run, error) {
	log, err := engine.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer engine.releaseLog(log)
	var payload []byte
	err = log.db.QueryRow(`WITH previous AS (
 SELECT payload_json AS body FROM events WHERE kind='agenda.run.finished'
 AND json_extract(payload_json,'$.run.itemId')=? AND json_extract(payload_json,'$.run.id')=?
 ORDER BY seq DESC LIMIT 1
 )
 SELECT body FROM previous WHERE NOT EXISTS (
 SELECT 1 FROM events WHERE kind IN ('agenda.run.claimed','agenda.run.finished')
 AND json_extract(payload_json,'$.run.itemId')=?
 AND json_extract(payload_json,'$.run.key')=json_extract(body,'$.run.key')
 AND json_extract(payload_json,'$.run.attempt')>json_extract(body,'$.run.attempt')
 )`, itemID, runID, itemID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fact agenda.Fact
	if err := json.Unmarshal(payload, &fact); err != nil {
		return nil, err
	}
	if run := fact.Run; run != nil && (run.Status == "failed" || run.Status == "cancelled" || run.Status == "uncertain") {
		return run, nil
	}
	return nil, nil
}
