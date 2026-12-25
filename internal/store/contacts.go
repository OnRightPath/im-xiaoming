package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	ContactStatusPending  = "pending"
	ContactStatusAccepted = "accepted"
	ContactStatusRejected = "rejected"

	ContactOutcomeAlreadyContact = "already_contact"
	ContactOutcomeAutoAccepted   = "auto_accepted"
	ContactOutcomePending        = "pending"
	ContactOutcomeAlreadyPending = "already_pending"
	ContactOutcomeCooldown       = "cooldown"
)

type ContactRequestRecord struct {
	UserID      int64     `json:"userId"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"createdAt"`
}

type ThreadShareRevocation struct {
	OwnerUserID  int64
	TargetUserID int64
	ThreadID     string
}

type WorkspaceShareRevocation struct {
	OwnerUserID  int64
	TargetUserID int64
	WorkspaceID  string
}

func canonicalContactPair(a, b int64) (low, high int64, ok bool) {
	if a <= 0 || b <= 0 || a == b {
		return 0, 0, false
	}
	if a < b {
		return a, b, true
	}
	return b, a, true
}

func (s *ControlStore) AreContacts(a, b int64) (bool, error) {
	low, high, ok := canonicalContactPair(a, b)
	if !ok {
		return false, nil
	}
	var exists int
	err := s.db.QueryRow(`
		SELECT 1
		FROM user_contacts c
		JOIN users u1 ON u1.id = c.user_low_id AND u1.disabled = 0
		JOIN users u2 ON u2.id = c.user_high_id AND u2.disabled = 0
		WHERE c.user_low_id = ? AND c.user_high_id = ? AND c.status = 'accepted'`,
		low, high,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *ControlStore) ListAcceptedContacts(userID int64) ([]*UserRecord, error) {
	if userID <= 0 {
		return []*UserRecord{}, nil
	}
	rows, err := s.db.Query(`
		SELECT u.id, u.username, u.password_hash, u.display_name, u.role, u.disabled,
		       u.workspace_root, u.skills_root, u.allowed_agents_json, u.allowed_models_json,
		       u.quota_limit_2h, u.quota_limit_day, u.created_at, u.updated_at
		FROM user_contacts c
		JOIN users u ON u.id = CASE WHEN c.user_low_id = ? THEN c.user_high_id ELSE c.user_low_id END
		WHERE (c.user_low_id = ? OR c.user_high_id = ?)
		  AND c.status = 'accepted'
		  AND u.disabled = 0
		ORDER BY LOWER(CASE WHEN TRIM(u.display_name) != '' THEN u.display_name ELSE u.username END) ASC,
		         LOWER(u.username) ASC,
		         u.id ASC`,
		userID, userID, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*UserRecord{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListIncomingContactRequests(userID int64) ([]ContactRequestRecord, error) {
	if userID <= 0 {
		return []ContactRequestRecord{}, nil
	}
	rows, err := s.db.Query(`
		SELECT u.id, u.username, u.display_name, c.note, c.created_at
		FROM user_contacts c
		JOIN users u ON u.id = c.requester_id
		WHERE (c.user_low_id = ? OR c.user_high_id = ?)
		  AND c.status = 'pending'
		  AND c.requester_id != ?
		  AND u.disabled = 0
		ORDER BY c.updated_at DESC, c.created_at DESC, u.id ASC`,
		userID, userID, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ContactRequestRecord{}
	for rows.Next() {
		var rec ContactRequestRecord
		var createdRaw sql.NullString
		if err := rows.Scan(&rec.UserID, &rec.Username, &rec.DisplayName, &rec.Note, &createdRaw); err != nil {
			return nil, err
		}
		rec.DisplayName = strings.TrimSpace(rec.DisplayName)
		if rec.DisplayName == "" {
			rec.DisplayName = rec.Username
		}
		rec.CreatedAt = parseRequiredTS(createdRaw)
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListOutgoingPendingContactTargets(requesterID int64) ([]int64, error) {
	if requesterID <= 0 {
		return []int64{}, nil
	}
	rows, err := s.db.Query(`
		SELECT CASE WHEN c.user_low_id = ? THEN c.user_high_id ELSE c.user_low_id END AS target_id
		FROM user_contacts c
		JOIN users u ON u.id = CASE WHEN c.user_low_id = ? THEN c.user_high_id ELSE c.user_low_id END
		WHERE (c.user_low_id = ? OR c.user_high_id = ?)
		  AND c.status = 'pending'
		  AND c.requester_id = ?
		  AND u.disabled = 0
		ORDER BY target_id ASC`,
		requesterID, requesterID, requesterID, requesterID, requesterID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *ControlStore) UpsertContactRequest(requesterID, targetID int64, note string, rejectCooldown time.Duration) (outcome string, req *ContactRequestRecord, err error) {
	low, high, ok := canonicalContactPair(requesterID, targetID)
	if !ok {
		return "", nil, errors.New("invalid contact request pair")
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	nowStr := formatRequiredTS(now)

	var existingReqID int64
	var existingStatus string
	var existingNote string
	var createdRaw, updatedRaw sql.NullString
	err = tx.QueryRow(`
		SELECT requester_id, status, note, created_at, updated_at
		FROM user_contacts
		WHERE user_low_id = ? AND user_high_id = ?`,
		low, high,
	).Scan(&existingReqID, &existingStatus, &existingNote, &createdRaw, &updatedRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, err
	}
	exists := err == nil

	if exists {
		switch existingStatus {
		case ContactStatusAccepted:
			return ContactOutcomeAlreadyContact, nil, nil
		case ContactStatusPending:
			if existingReqID == targetID {
				// Mutual request: auto-accept immediately!
				if _, err := tx.Exec(`
					UPDATE user_contacts
					SET status = 'accepted', updated_at = ?
					WHERE user_low_id = ? AND user_high_id = ?`,
					nowStr, low, high,
				); err != nil {
					return "", nil, err
				}
				if err := tx.Commit(); err != nil {
					return "", nil, err
				}
				return ContactOutcomeAutoAccepted, nil, nil
			}
			// Already pending from same requester: refresh note & updated_at without re-spamming.
			if _, err := tx.Exec(`
				UPDATE user_contacts
				SET note = ?, updated_at = ?
				WHERE user_low_id = ? AND user_high_id = ?`,
				note, nowStr, low, high,
			); err != nil {
				return "", nil, err
			}
			if err := tx.Commit(); err != nil {
				return "", nil, err
			}
			return ContactOutcomeAlreadyPending, nil, nil
		case ContactStatusRejected:
			updatedAt := parseRequiredTS(updatedRaw)
			if existingReqID == requesterID && rejectCooldown > 0 && !updatedAt.IsZero() && now.Sub(updatedAt) < rejectCooldown {
				return ContactOutcomeCooldown, nil, nil
			}
		}
	}

	var reqUsername, reqDisplayName string
	if err := tx.QueryRow(`SELECT username, display_name FROM users WHERE id = ?`, requesterID).Scan(&reqUsername, &reqDisplayName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, ErrNotFound
		}
		return "", nil, err
	}
	reqDisplayName = strings.TrimSpace(reqDisplayName)
	if reqDisplayName == "" {
		reqDisplayName = reqUsername
	}

	if exists {
		if _, err := tx.Exec(`
			UPDATE user_contacts
			SET requester_id = ?, status = 'pending', note = ?, created_at = ?, updated_at = ?
			WHERE user_low_id = ? AND user_high_id = ?`,
			requesterID, note, nowStr, nowStr, low, high,
		); err != nil {
			return "", nil, err
		}
	} else {
		if _, err := tx.Exec(`
			INSERT INTO user_contacts (user_low_id, user_high_id, requester_id, status, note, created_at, updated_at)
			VALUES (?, ?, ?, 'pending', ?, ?, ?)`,
			low, high, requesterID, note, nowStr, nowStr,
		); err != nil {
			return "", nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return ContactOutcomePending, &ContactRequestRecord{
		UserID:      requesterID,
		Username:    reqUsername,
		DisplayName: reqDisplayName,
		Note:        note,
		CreatedAt:   now.Truncate(time.Millisecond),
	}, nil
}

func (s *ControlStore) AcceptContactRequest(accepterID, requesterID int64) (bool, error) {
	low, high, ok := canonicalContactPair(accepterID, requesterID)
	if !ok {
		return false, nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	nowStr := formatRequiredTS(time.Now().UTC())
	res, err := s.db.Exec(`
		UPDATE user_contacts
		SET status = 'accepted', updated_at = ?
		WHERE user_low_id = ? AND user_high_id = ?
		  AND status = 'pending'
		  AND requester_id = ?
		  AND EXISTS (SELECT 1 FROM users WHERE id = ? AND disabled = 0)`,
		nowStr, low, high, requesterID, requesterID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *ControlStore) RejectContactRequest(rejecterID, requesterID int64) (bool, error) {
	low, high, ok := canonicalContactPair(rejecterID, requesterID)
	if !ok {
		return false, nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	nowStr := formatRequiredTS(time.Now().UTC())
	res, err := s.db.Exec(`
		UPDATE user_contacts
		SET status = 'rejected', updated_at = ?
		WHERE user_low_id = ? AND user_high_id = ?
		  AND status = 'pending'
		  AND requester_id = ?`,
		nowStr, low, high, requesterID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *ControlStore) RemoveContact(a, b int64) (bool, error) {
	low, high, ok := canonicalContactPair(a, b)
	if !ok {
		return false, nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	res, err := s.db.Exec(`
		DELETE FROM user_contacts
		WHERE user_low_id = ? AND user_high_id = ? AND status = 'accepted'`,
		low, high,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *ControlStore) DeleteSharesBetweenUsers(a, b int64) ([]ThreadShareRevocation, []WorkspaceShareRevocation, error) {
	if a <= 0 || b <= 0 || a == b {
		return nil, nil, nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	var thRevs []ThreadShareRevocation
	thRows, err := tx.Query(`
		SELECT owner_user_id, target_user_id, thread_id
		FROM thread_shares
		WHERE (owner_user_id = ? AND target_user_id = ?) OR (owner_user_id = ? AND target_user_id = ?)
		ORDER BY owner_user_id ASC, thread_id ASC, target_user_id ASC`,
		a, b, b, a,
	)
	if err != nil {
		return nil, nil, err
	}
	for thRows.Next() {
		var r ThreadShareRevocation
		if err := thRows.Scan(&r.OwnerUserID, &r.TargetUserID, &r.ThreadID); err != nil {
			_ = thRows.Close()
			return nil, nil, err
		}
		thRevs = append(thRevs, r)
	}
	if err := thRows.Err(); err != nil {
		_ = thRows.Close()
		return nil, nil, err
	}
	_ = thRows.Close()

	var wsRevs []WorkspaceShareRevocation
	wsRows, err := tx.Query(`
		SELECT owner_user_id, target_user_id, workspace_id
		FROM workspace_shares
		WHERE (owner_user_id = ? AND target_user_id = ?) OR (owner_user_id = ? AND target_user_id = ?)
		ORDER BY owner_user_id ASC, workspace_id ASC, target_user_id ASC`,
		a, b, b, a,
	)
	if err != nil {
		return nil, nil, err
	}
	for wsRows.Next() {
		var r WorkspaceShareRevocation
		if err := wsRows.Scan(&r.OwnerUserID, &r.TargetUserID, &r.WorkspaceID); err != nil {
			_ = wsRows.Close()
			return nil, nil, err
		}
		wsRevs = append(wsRevs, r)
	}
	if err := wsRows.Err(); err != nil {
		_ = wsRows.Close()
		return nil, nil, err
	}
	_ = wsRows.Close()

	if _, err := tx.Exec(`
		DELETE FROM thread_shares
		WHERE (owner_user_id = ? AND target_user_id = ?) OR (owner_user_id = ? AND target_user_id = ?)`,
		a, b, b, a,
	); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(`
		DELETE FROM workspace_shares
		WHERE (owner_user_id = ? AND target_user_id = ?) OR (owner_user_id = ? AND target_user_id = ?)`,
		a, b, b, a,
	); err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return thRevs, wsRevs, nil
}
