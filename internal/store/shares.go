package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	SharePermissionView        = "view"
	SharePermissionCollaborate = "collaborate"

	ShareTargetThread    = "thread"
	ShareTargetWorkspace = "workspace"

	ShareSummaryStatusIdle       = "idle"
	ShareSummaryStatusGenerating = "generating"
	ShareSummaryStatusReady      = "ready"
	ShareSummaryStatusError      = "error"
)

type ThreadShareRecord struct {
	OwnerUserID  int64     `json:"ownerUserId"`
	ThreadID     string    `json:"threadId"`
	TargetUserID int64     `json:"targetUserId"`
	Permission   string    `json:"permission"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type WorkspaceShareRecord struct {
	OwnerUserID            int64     `json:"ownerUserId"`
	WorkspaceID            string    `json:"workspaceId"`
	TargetUserID           int64     `json:"targetUserId"`
	Permission             string    `json:"permission"`
	IncludeExistingThreads bool      `json:"includeExistingThreads"`
	SharedSinceSeq         uint64    `json:"sharedSinceSeq"`
	CreatedAt              time.Time `json:"createdAt"`
	UpdatedAt              time.Time `json:"updatedAt"`
}

type ShareSummaryRecord struct {
	OwnerUserID  int64      `json:"ownerUserId"`
	TargetType   string     `json:"targetType"`
	TargetID     string     `json:"targetId"`
	Status       string     `json:"status"`
	Summary      string     `json:"summary"`
	Highlights   []string   `json:"highlights"`
	SourceSeq    uint64     `json:"sourceSeq"`
	EditedByUser bool       `json:"editedByUser"`
	GeneratedAt  *time.Time `json:"generatedAt,omitempty"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

func normalizeSharePermission(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SharePermissionView:
		return SharePermissionView, true
	case SharePermissionCollaborate:
		return SharePermissionCollaborate, true
	default:
		return "", false
	}
}

func scanThreadShare(r rowScanner) (*ThreadShareRecord, error) {
	rec := &ThreadShareRecord{}
	if err := r.Scan(&rec.OwnerUserID, &rec.ThreadID, &rec.TargetUserID, &rec.Permission, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return rec, nil
}

func scanWorkspaceShare(r rowScanner) (*WorkspaceShareRecord, error) {
	rec := &WorkspaceShareRecord{}
	var includeExisting int
	var sinceSeq int64
	if err := r.Scan(&rec.OwnerUserID, &rec.WorkspaceID, &rec.TargetUserID, &rec.Permission, &includeExisting, &sinceSeq, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rec.IncludeExistingThreads = includeExisting != 0
	if sinceSeq > 0 {
		rec.SharedSinceSeq = uint64(sinceSeq)
	}
	return rec, nil
}

func scanShareSummary(r rowScanner) (*ShareSummaryRecord, error) {
	rec := &ShareSummaryRecord{}
	var hlJSON string
	var sourceSeq int64
	var edited int
	var genAt sql.NullTime
	if err := r.Scan(&rec.OwnerUserID, &rec.TargetType, &rec.TargetID, &rec.Status, &rec.Summary, &hlJSON, &sourceSeq, &edited, &genAt, &rec.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if sourceSeq > 0 {
		rec.SourceSeq = uint64(sourceSeq)
	}
	rec.EditedByUser = edited != 0
	if genAt.Valid {
		ts := genAt.Time.UTC()
		rec.GeneratedAt = &ts
	}
	_ = json.Unmarshal([]byte(hlJSON), &rec.Highlights)
	if rec.Highlights == nil {
		rec.Highlights = []string{}
	}
	return rec, nil
}

const threadShareCols = `owner_user_id, thread_id, target_user_id, permission, created_at, updated_at`
const workspaceShareCols = `owner_user_id, workspace_id, target_user_id, permission, include_existing_threads, shared_since_seq, created_at, updated_at`
const shareSummaryCols = `owner_user_id, target_type, target_id, status, summary, highlights_json, source_seq, edited_by_user, generated_at, updated_at`

func (s *ControlStore) UpsertThreadShare(ownerUserID int64, threadID string, targetUserID int64, permission string) (created bool, rec *ThreadShareRecord, err error) {
	perm, ok := normalizeSharePermission(permission)
	if !ok {
		return false, nil, errors.New("invalid share permission")
	}
	threadID = strings.TrimSpace(threadID)
	if ownerUserID <= 0 || targetUserID <= 0 || ownerUserID == targetUserID || threadID == "" {
		return false, nil, errors.New("invalid thread share parameters")
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	var existing int
	err = s.db.QueryRow(`SELECT 1 FROM thread_shares WHERE owner_user_id = ? AND thread_id = ? AND target_user_id = ?`, ownerUserID, threadID, targetUserID).Scan(&existing)
	created = errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return false, nil, err
	}

	_, err = s.db.Exec(`
		INSERT INTO thread_shares (owner_user_id, thread_id, target_user_id, permission)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(owner_user_id, thread_id, target_user_id) DO UPDATE SET
			permission = excluded.permission,
			updated_at = CURRENT_TIMESTAMP`,
		ownerUserID, threadID, targetUserID, perm,
	)
	if err != nil {
		return false, nil, err
	}
	rec, err = scanThreadShare(s.db.QueryRow(`SELECT `+threadShareCols+` FROM thread_shares WHERE owner_user_id = ? AND thread_id = ? AND target_user_id = ?`, ownerUserID, threadID, targetUserID))
	return created, rec, err
}

func (s *ControlStore) DeleteThreadShare(ownerUserID int64, threadID string, targetUserID int64) (bool, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	res, err := s.db.Exec(`DELETE FROM thread_shares WHERE owner_user_id = ? AND thread_id = ? AND target_user_id = ?`, ownerUserID, strings.TrimSpace(threadID), targetUserID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *ControlStore) DeleteThreadSharesByThread(ownerUserID int64, threadID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tid := strings.TrimSpace(threadID)
	if _, err := s.db.Exec(`DELETE FROM thread_shares WHERE owner_user_id = ? AND thread_id = ?`, ownerUserID, tid); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM share_summaries WHERE owner_user_id = ? AND target_type = 'thread' AND target_id = ?`, ownerUserID, tid)
	return err
}

func (s *ControlStore) ListAllThreadShares() ([]*ThreadShareRecord, error) {
	rows, err := s.db.Query(`SELECT ` + threadShareCols + ` FROM thread_shares ORDER BY updated_at DESC, owner_user_id ASC, thread_id ASC, target_user_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*ThreadShareRecord
	for rows.Next() {
		rec, err := scanThreadShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListThreadSharesForThread(ownerUserID int64, threadID string) ([]*ThreadShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+threadShareCols+` FROM thread_shares WHERE owner_user_id = ? AND thread_id = ? ORDER BY target_user_id ASC`, ownerUserID, strings.TrimSpace(threadID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*ThreadShareRecord
	for rows.Next() {
		rec, err := scanThreadShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListThreadSharesByOwner(ownerUserID int64) ([]*ThreadShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+threadShareCols+` FROM thread_shares WHERE owner_user_id = ? ORDER BY updated_at DESC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*ThreadShareRecord
	for rows.Next() {
		rec, err := scanThreadShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListThreadSharesByTarget(targetUserID int64) ([]*ThreadShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+threadShareCols+` FROM thread_shares WHERE target_user_id = ? ORDER BY updated_at DESC`, targetUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*ThreadShareRecord
	for rows.Next() {
		rec, err := scanThreadShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

// UpsertWorkspaceShare inserts or updates a workspace share.
// shared_since_seq is captured on initial INSERT and strictly preserved on ON CONFLICT DO UPDATE.
func (s *ControlStore) UpsertWorkspaceShare(ownerUserID int64, workspaceID string, targetUserID int64, permission string, includeExisting bool, sharedSinceSeq uint64) (created bool, rec *WorkspaceShareRecord, err error) {
	perm, ok := normalizeSharePermission(permission)
	if !ok {
		return false, nil, errors.New("invalid share permission")
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if ownerUserID <= 0 || targetUserID <= 0 || ownerUserID == targetUserID || workspaceID == "" {
		return false, nil, errors.New("invalid workspace share parameters")
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	var existing int
	err = s.db.QueryRow(`SELECT 1 FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ? AND target_user_id = ?`, ownerUserID, workspaceID, targetUserID).Scan(&existing)
	created = errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return false, nil, err
	}

	_, err = s.db.Exec(`
		INSERT INTO workspace_shares (owner_user_id, workspace_id, target_user_id, permission, include_existing_threads, shared_since_seq)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_user_id, workspace_id, target_user_id) DO UPDATE SET
			permission = excluded.permission,
			include_existing_threads = excluded.include_existing_threads,
			updated_at = CURRENT_TIMESTAMP`,
		ownerUserID, workspaceID, targetUserID, perm, b2i(includeExisting), int64(sharedSinceSeq),
	)
	if err != nil {
		return false, nil, err
	}
	rec, err = scanWorkspaceShare(s.db.QueryRow(`SELECT `+workspaceShareCols+` FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ? AND target_user_id = ?`, ownerUserID, workspaceID, targetUserID))
	return created, rec, err
}

func (s *ControlStore) GetWorkspaceShare(ownerUserID int64, workspaceID string, targetUserID int64) (*WorkspaceShareRecord, error) {
	return scanWorkspaceShare(s.db.QueryRow(`SELECT `+workspaceShareCols+` FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ? AND target_user_id = ?`, ownerUserID, strings.TrimSpace(workspaceID), targetUserID))
}

func (s *ControlStore) DeleteWorkspaceShare(ownerUserID int64, workspaceID string, targetUserID int64) (bool, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	res, err := s.db.Exec(`DELETE FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ? AND target_user_id = ?`, ownerUserID, strings.TrimSpace(workspaceID), targetUserID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *ControlStore) DeleteWorkspaceSharesByWorkspace(ownerUserID int64, workspaceID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	wsID := strings.TrimSpace(workspaceID)
	if _, err := s.db.Exec(`DELETE FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ?`, ownerUserID, wsID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM share_summaries WHERE owner_user_id = ? AND target_type = 'workspace' AND target_id = ?`, ownerUserID, wsID)
	return err
}

func (s *ControlStore) ListAllWorkspaceShares() ([]*WorkspaceShareRecord, error) {
	rows, err := s.db.Query(`SELECT ` + workspaceShareCols + ` FROM workspace_shares ORDER BY updated_at DESC, owner_user_id ASC, workspace_id ASC, target_user_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*WorkspaceShareRecord
	for rows.Next() {
		rec, err := scanWorkspaceShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListWorkspaceSharesForWorkspace(ownerUserID int64, workspaceID string) ([]*WorkspaceShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+workspaceShareCols+` FROM workspace_shares WHERE owner_user_id = ? AND workspace_id = ? ORDER BY target_user_id ASC`, ownerUserID, strings.TrimSpace(workspaceID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*WorkspaceShareRecord
	for rows.Next() {
		rec, err := scanWorkspaceShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListWorkspaceSharesByOwner(ownerUserID int64) ([]*WorkspaceShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+workspaceShareCols+` FROM workspace_shares WHERE owner_user_id = ? ORDER BY updated_at DESC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*WorkspaceShareRecord
	for rows.Next() {
		rec, err := scanWorkspaceShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) ListWorkspaceSharesByTarget(targetUserID int64) ([]*WorkspaceShareRecord, error) {
	rows, err := s.db.Query(`SELECT `+workspaceShareCols+` FROM workspace_shares WHERE target_user_id = ? ORDER BY updated_at DESC`, targetUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*WorkspaceShareRecord
	for rows.Next() {
		rec, err := scanWorkspaceShare(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *ControlStore) GetShareSummary(ownerUserID int64, targetType, targetID string) (*ShareSummaryRecord, error) {
	return scanShareSummary(s.db.QueryRow(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, strings.TrimSpace(targetID)))
}

func (s *ControlStore) ListShareSummariesByOwner(ownerUserID int64) ([]*ShareSummaryRecord, error) {
	rows, err := s.db.Query(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ?`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*ShareSummaryRecord
	for rows.Next() {
		rec, err := scanShareSummary(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, rec)
	}
	return list, rows.Err()
}

// BeginShareSummaryGeneration marks a summary row as 'generating' if needed.
// When force is false, existing ready/generating or user-edited summaries are preserved.
// When force is true, edited_by_user is reset to 0 and source_seq is updated.
func (s *ControlStore) BeginShareSummaryGeneration(ownerUserID int64, targetType, targetID string, sourceSeq uint64, force bool) (bool, *ShareSummaryRecord, error) {
	targetID = strings.TrimSpace(targetID)
	if ownerUserID <= 0 || targetID == "" || (targetType != ShareTargetThread && targetType != ShareTargetWorkspace) {
		return false, nil, errors.New("invalid share summary target")
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	existing, err := scanShareSummary(s.db.QueryRow(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, targetID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, nil, err
	}
	if err == nil && !force {
		if existing.EditedByUser || existing.Status == ShareSummaryStatusReady || existing.Status == ShareSummaryStatusGenerating {
			return false, existing, nil
		}
	}

	if errors.Is(err, ErrNotFound) {
		_, err = s.db.Exec(`
			INSERT INTO share_summaries (owner_user_id, target_type, target_id, status, summary, highlights_json, source_seq, edited_by_user)
			VALUES (?, ?, ?, 'generating', '', '[]', ?, 0)`,
			ownerUserID, targetType, targetID, int64(sourceSeq),
		)
	} else {
		_, err = s.db.Exec(`
			UPDATE share_summaries
			SET status = 'generating', source_seq = ?, edited_by_user = 0, updated_at = CURRENT_TIMESTAMP
			WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`,
			int64(sourceSeq), ownerUserID, targetType, targetID,
		)
	}
	if err != nil {
		return false, nil, err
	}
	rec, err := scanShareSummary(s.db.QueryRow(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, targetID))
	return err == nil, rec, err
}

// CommitGeneratedShareSummary persists an asynchronously generated summary with a stale-write guard:
// it aborts if the user manually edited the summary or if a newer source_seq superseded this run.
func (s *ControlStore) CommitGeneratedShareSummary(ownerUserID int64, targetType, targetID string, sourceSeq uint64, status, summary string, highlights []string) (bool, *ShareSummaryRecord, error) {
	targetID = strings.TrimSpace(targetID)
	hlJSON, err := json.Marshal(nonNil(highlights))
	if err != nil {
		return false, nil, err
	}
	if status != ShareSummaryStatusReady && status != ShareSummaryStatusError {
		status = ShareSummaryStatusReady
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	res, err := s.db.Exec(`
		UPDATE share_summaries
		SET status = ?, summary = ?, highlights_json = ?, source_seq = ?,
		    generated_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE owner_user_id = ? AND target_type = ? AND target_id = ?
		  AND edited_by_user = 0 AND source_seq <= ?`,
		status, strings.TrimSpace(summary), string(hlJSON), int64(sourceSeq),
		ownerUserID, targetType, targetID, int64(sourceSeq),
	)
	if err != nil {
		return false, nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil, nil
	}
	rec, err := scanShareSummary(s.db.QueryRow(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, targetID))
	return true, rec, err
}

// UpdateShareSummaryByUser records an owner's manual summary edit, locking out async overwrites.
func (s *ControlStore) UpdateShareSummaryByUser(ownerUserID int64, targetType, targetID string, sourceSeq uint64, summary string, highlights []string) (*ShareSummaryRecord, error) {
	targetID = strings.TrimSpace(targetID)
	if ownerUserID <= 0 || targetID == "" || (targetType != ShareTargetThread && targetType != ShareTargetWorkspace) {
		return nil, errors.New("invalid share summary target")
	}
	hlJSON, err := json.Marshal(nonNil(highlights))
	if err != nil {
		return nil, err
	}

	s.wmu.Lock()
	defer s.wmu.Unlock()

	_, err = s.db.Exec(`
		INSERT INTO share_summaries (owner_user_id, target_type, target_id, status, summary, highlights_json, source_seq, edited_by_user, generated_at)
		VALUES (?, ?, ?, 'ready', ?, ?, ?, 1, CURRENT_TIMESTAMP)
		ON CONFLICT(owner_user_id, target_type, target_id) DO UPDATE SET
			status = 'ready',
			summary = excluded.summary,
			highlights_json = excluded.highlights_json,
			source_seq = MAX(share_summaries.source_seq, excluded.source_seq),
			edited_by_user = 1,
			generated_at = CURRENT_TIMESTAMP,
			updated_at = CURRENT_TIMESTAMP`,
		ownerUserID, targetType, targetID, strings.TrimSpace(summary), string(hlJSON), int64(sourceSeq),
	)
	if err != nil {
		return nil, err
	}
	return scanShareSummary(s.db.QueryRow(`SELECT `+shareSummaryCols+` FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, targetID))
}

func (s *ControlStore) DeleteShareSummary(ownerUserID int64, targetType, targetID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM share_summaries WHERE owner_user_id = ? AND target_type = ? AND target_id = ?`, ownerUserID, targetType, strings.TrimSpace(targetID))
	return err
}
