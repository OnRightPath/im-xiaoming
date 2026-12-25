package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const userSelectColumns = `id, username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, created_at, updated_at`

type UserRecord struct {
	ID            int64     `json:"id"`
	Username      string    `json:"username"`
	PasswordHash  string    `json:"-"`
	DisplayName   string    `json:"displayName"`
	Role          string    `json:"role"`
	Disabled      bool      `json:"disabled"`
	WorkspaceRoot string    `json:"workspaceRoot"`
	SkillsRoot    string    `json:"skillsRoot"`
	AllowedAgents []string  `json:"allowedAgents"`
	AllowedModels []string  `json:"allowedModels"`
	QuotaLimit2h  float64   `json:"quotaLimit2h"`
	QuotaLimitDay float64   `json:"quotaLimitDay"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// UserPatch describes partial updates to a user record applied atomically in a single transaction.
// Unset (nil) fields are left untouched in SQLite so concurrent updates to independent fields
// (such as quota_limit_day vs display_name) never overwrite each other.
type UserPatch struct {
	DisplayName   *string
	PasswordHash  *string
	Role          *string
	Disabled      *bool
	WorkspaceRoot *string
	SkillsRoot    *string
	AllowedAgents *[]string
	AllowedModels *[]string
	QuotaLimit2h  *float64
	QuotaLimitDay *float64
	RevokeTokens  bool
}

func scanUser(r rowScanner) (*UserRecord, error) {
	u := &UserRecord{}
	var disabled int
	var ag, md string
	if err := r.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.Role, &disabled, &u.WorkspaceRoot, &u.SkillsRoot, &ag, &md, &u.QuotaLimit2h, &u.QuotaLimitDay, &u.CreatedAt, &u.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Disabled = disabled != 0
	_ = json.Unmarshal([]byte(ag), &u.AllowedAgents)
	_ = json.Unmarshal([]byte(md), &u.AllowedModels)
	return u, nil
}

func (s *ControlStore) CountUsers() (int, error) {
	var n int
	return n, s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
}

func (s *ControlStore) CreateUser(u *UserRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ag, _ := json.Marshal(defaultSlice(u.AllowedAgents, "*"))
	md, _ := json.Marshal(defaultSlice(u.AllowedModels, "*"))
	res, err := s.db.Exec(`
		INSERT INTO users (username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Username, u.PasswordHash, u.DisplayName, u.Role, b2i(u.Disabled),
		u.WorkspaceRoot, u.SkillsRoot, string(ag), string(md), u.QuotaLimit2h, u.QuotaLimitDay,
	)
	if err != nil {
		return err
	}
	u.ID, _ = res.LastInsertId()
	return nil
}

func (s *ControlStore) PatchUser(id int64, patch UserPatch) (*UserRecord, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	const selectUserSQL = `SELECT ` + userSelectColumns + ` FROM users WHERE id = ?`
	if _, err := scanUser(tx.QueryRow(selectUserSQL, id)); err != nil {
		return nil, err
	}

	var sets []string
	var args []any
	if patch.DisplayName != nil {
		sets = append(sets, "display_name=?")
		args = append(args, *patch.DisplayName)
	}
	if patch.PasswordHash != nil {
		sets = append(sets, "password_hash=?")
		args = append(args, *patch.PasswordHash)
	}
	if patch.Role != nil {
		sets = append(sets, "role=?")
		args = append(args, *patch.Role)
	}
	if patch.Disabled != nil {
		sets = append(sets, "disabled=?")
		args = append(args, b2i(*patch.Disabled))
	}
	if patch.WorkspaceRoot != nil {
		sets = append(sets, "workspace_root=?")
		args = append(args, *patch.WorkspaceRoot)
	}
	if patch.SkillsRoot != nil {
		sets = append(sets, "skills_root=?")
		args = append(args, *patch.SkillsRoot)
	}
	if patch.AllowedAgents != nil {
		ag, err := json.Marshal(defaultSlice(*patch.AllowedAgents, "*"))
		if err != nil {
			return nil, err
		}
		sets = append(sets, "allowed_agents_json=?")
		args = append(args, string(ag))
	}
	if patch.AllowedModels != nil {
		md, err := json.Marshal(defaultSlice(*patch.AllowedModels, "*"))
		if err != nil {
			return nil, err
		}
		sets = append(sets, "allowed_models_json=?")
		args = append(args, string(md))
	}
	if patch.QuotaLimit2h != nil {
		sets = append(sets, "quota_limit_2h=?")
		args = append(args, *patch.QuotaLimit2h)
	}
	if patch.QuotaLimitDay != nil {
		sets = append(sets, "quota_limit_day=?")
		args = append(args, *patch.QuotaLimitDay)
	}

	if len(sets) > 0 {
		sets = append(sets, "updated_at=CURRENT_TIMESTAMP")
		args = append(args, id)
		if _, err := tx.Exec(`UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
			return nil, err
		}
	}

	if patch.RevokeTokens {
		if _, err := tx.Exec(`DELETE FROM auth_tokens WHERE user_id = ?`, id); err != nil {
			return nil, err
		}
	}

	updated, err := scanUser(tx.QueryRow(selectUserSQL, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *ControlStore) UpdateUser(u *UserRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ag, _ := json.Marshal(defaultSlice(u.AllowedAgents, "*"))
	md, _ := json.Marshal(defaultSlice(u.AllowedModels, "*"))
	_, err := s.db.Exec(`
		UPDATE users SET display_name=?, role=?, disabled=?, workspace_root=?, skills_root=?,
		allowed_agents_json=?, allowed_models_json=?, quota_limit_2h=?, quota_limit_day=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		u.DisplayName, u.Role, b2i(u.Disabled), u.WorkspaceRoot, u.SkillsRoot,
		string(ag), string(md), u.QuotaLimit2h, u.QuotaLimitDay, u.ID,
	)
	return err
}

// DeleteMember checks the role at write time. Foreign keys revoke all login tokens.
func (s *ControlStore) DeleteMember(id int64) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	res, err := s.db.Exec(`DELETE FROM users WHERE id = ? AND role = 'user'`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ControlStore) GetUserByUsername(username string) (*UserRecord, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE username = ?`, username))
}

func (s *ControlStore) GetUserByID(id int64) (*UserRecord, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id = ?`, id))
}

func (s *ControlStore) ListUsers() ([]*UserRecord, error) {
	rows, err := s.db.Query(`SELECT ` + userSelectColumns + ` FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*UserRecord
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListActiveUsers() ([]*UserRecord, error) {
	rows, err := s.db.Query(`SELECT ` + userSelectColumns + ` FROM users WHERE disabled = 0 ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*UserRecord
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *ControlStore) SaveToken(token string, userID int64, expiresAt time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`INSERT INTO auth_tokens (token, user_id, expires_at) VALUES (?, ?, ?)`, hashToken(token), userID, expiresAt.UTC())
	return err
}

func (s *ControlStore) ResolveToken(token string) (*UserRecord, error) {
	hashed := hashToken(token)
	var userID int64
	var exp time.Time
	err := s.db.QueryRow(`SELECT user_id, expires_at FROM auth_tokens WHERE token = ?`, hashed).Scan(&userID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if time.Now().UTC().After(exp) {
		_ = s.DeleteToken(token)
		return nil, ErrNotFound
	}
	return s.GetUserByID(userID)
}

func (s *ControlStore) DeleteToken(token string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE token = ?`, hashToken(token))
	return err
}

func (s *ControlStore) PurgeExpiredTokens() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE expires_at <= ?`, time.Now().UTC())
	return err
}
