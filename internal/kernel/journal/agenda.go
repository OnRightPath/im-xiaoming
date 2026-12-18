package journal

import (
	"encoding/json"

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
