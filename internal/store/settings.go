package store

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
)

const (
	SettingACPIdleSec            = "acp_idle_sec"
	SettingThreadAutoArchiveDays = "thread_auto_archive_days"
	SettingNonAdminAuthPolicy    = "non_admin_auth_policy"
	SettingMCPSeeded             = "mcp_seeded"
)

func (s *ControlStore) GetSystemSetting(key string) (string, bool, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM system_settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *ControlStore) SetSystemSetting(key, value string) error {
	return s.SetSystemSettings(map[string]string{key: value})
}

// SetSystemSettings persists multiple system settings atomically in a single transaction.
func (s *ControlStore) SetSystemSettings(settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	keys := make([]string, 0, len(settings))
	normalized := make(map[string]string, len(settings))
	for rawKey, val := range settings {
		k := strings.TrimSpace(rawKey)
		if k == "" {
			return errors.New("system setting key required")
		}
		if _, exists := normalized[k]; !exists {
			keys = append(keys, k)
		}
		normalized[k] = val
	}
	sort.Strings(keys)

	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO system_settings (key, value, updated_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = CURRENT_TIMESTAMP
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, k := range keys {
		if _, err := stmt.Exec(k, normalized[k]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) ListSystemSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
