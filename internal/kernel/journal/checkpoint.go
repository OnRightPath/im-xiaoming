package journal

import (
	"compress/gzip"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/tenant"
)

const (
	checkpointMagic      = "CBCP"
	checkpointHeaderSize = 16 // 4-byte magic + 4-byte schemaVersion + 8-byte seq
)

func (e *Engine) checkpointPath(userID int64) string {
	return filepath.Join(e.dataDir, "tenants", fmt.Sprintf("u%d", userID), "checkpoint.bin")
}

func (e *Engine) checkpointMutex(userID int64) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cpLocks == nil {
		e.cpLocks = make(map[int64]*sync.Mutex)
	}
	m, ok := e.cpLocks[userID]
	if !ok {
		m = &sync.Mutex{}
		e.cpLocks[userID] = m
	}
	return m
}

func readCheckpointHeader(path string) (ver int, seq uint64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	var hdr [checkpointHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, 0, false
	}
	if string(hdr[0:4]) != checkpointMagic {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint32(hdr[4:8])), binary.BigEndian.Uint64(hdr[8:16]), true
}

func validateCheckpointPayloadSeq(expectedSeq uint64, raw []byte) bool {
	var meta struct {
		LastSeq *uint64 `json:"lastSeq"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return false
	}
	return meta.LastSeq != nil && *meta.LastSeq == expectedSeq
}

func quarantineSidecarFile(finalPath string) error {
	if _, err := os.Stat(finalPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	quarantinePath := fmt.Sprintf("%s.corrupt.%d", finalPath, time.Now().UTC().UnixNano())
	if err := os.Rename(finalPath, quarantinePath); err != nil {
		if removeErr := os.Remove(finalPath); removeErr != nil && !os.IsNotExist(removeErr) {
			return err
		}
	}
	return nil
}

func readAndValidateSidecar(path string, expectedVer int) (seq uint64, raw []byte, found bool, versionMismatch bool, corrupt bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, false, false, false
	}
	defer f.Close()
	var hdr [checkpointHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[0:4]) != checkpointMagic {
		return 0, nil, false, false, true
	}
	ver := int(binary.BigEndian.Uint32(hdr[4:8]))
	seq = binary.BigEndian.Uint64(hdr[8:16])
	if ver != expectedVer {
		return 0, nil, false, true, false
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, nil, false, false, true
	}
	raw, readErr := io.ReadAll(gz)
	closeErr := gz.Close()
	if readErr != nil || closeErr != nil {
		return 0, nil, false, false, true
	}
	if !validateCheckpointPayloadSeq(seq, raw) {
		return 0, nil, false, false, true
	}
	return seq, raw, true, false, false
}

// QuarantineCheckpoint moves any invalid checkpoint sidecar aside and clears legacy SQLite
// checkpoint state so it can neither be reloaded nor block future valid checkpoints.
func (e *Engine) QuarantineCheckpoint(userID int64) error {
	if userID <= 0 {
		return tenant.ErrUnauthenticated
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	sidecarErr := quarantineSidecarFile(e.checkpointPath(userID))
	cpMu.Unlock()

	tl, err := e.acquireLog(userID)
	if err != nil {
		if sidecarErr != nil {
			return sidecarErr
		}
		return err
	}
	defer e.releaseLog(tl)

	tl.wmu.Lock()
	_, dbErr := tl.db.Exec(`DELETE FROM projection_checkpoints WHERE id = 1`)
	tl.wmu.Unlock()
	if sidecarErr != nil {
		return sidecarErr
	}
	return dbErr
}

// SaveCheckpoint persists a materialized projection snapshot to an atomic, gzip-compressed
// per-tenant sidecar file strictly outside journal.db and tl.wmu so Append/SendMessage never
// stall on multi-megabyte checkpoint serialization or SQLite WAL writes.
func (e *Engine) SaveCheckpoint(userID int64, schemaVersion int, seq uint64, stateJSON []byte) error {
	schemaVersion = e.legacy.version(schemaVersion)
	if userID <= 0 {
		return tenant.ErrUnauthenticated
	}
	if !validateCheckpointPayloadSeq(seq, stateJSON) {
		return fmt.Errorf("checkpoint payload lastSeq does not match header seq %d", seq)
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	defer cpMu.Unlock()

	finalPath := e.checkpointPath(userID)
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return err
	}

	if existingVer, existingSeq, ok := readCheckpointHeader(finalPath); ok {
		if existingVer == schemaVersion && seq < existingSeq {
			if validSeq, _, found, _, corrupt := readAndValidateSidecar(finalPath, schemaVersion); found && !corrupt && validSeq == existingSeq {
				return nil
			}
			_ = quarantineSidecarFile(finalPath)
		}
	}

	tmpPath := fmt.Sprintf("%s.tmp.%s", finalPath, uuid.NewString())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}

	var hdr [checkpointHeaderSize]byte
	copy(hdr[0:4], checkpointMagic)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(schemaVersion))
	binary.BigEndian.PutUint64(hdr[8:16], seq)
	if _, err := f.Write(hdr[:]); err != nil {
		cleanup()
		return err
	}

	gz, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		cleanup()
		return err
	}
	if _, err := gz.Write(stateJSON); err != nil {
		_ = gz.Close()
		cleanup()
		return err
	}
	if err := gz.Close(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// LoadCheckpoint loads the latest projection snapshot matching schemaVersion, preferring the
// lock-free atomic sidecar file and falling back seamlessly to legacy SQLite checkpoints.
func (e *Engine) LoadCheckpoint(userID int64, schemaVersion int) (uint64, []byte, bool, error) {
	schemaVersion = e.legacy.version(schemaVersion)
	if userID <= 0 {
		return 0, nil, false, tenant.ErrUnauthenticated
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	finalPath := e.checkpointPath(userID)
	seq, raw, found, verMismatch, corrupt := readAndValidateSidecar(finalPath, schemaVersion)
	if corrupt {
		_ = quarantineSidecarFile(finalPath)
	}
	cpMu.Unlock()
	if verMismatch {
		return 0, nil, false, nil
	}
	if found {
		return seq, raw, true, nil
	}

	tl, err := e.acquireLog(userID)
	if err != nil {
		return 0, nil, false, err
	}
	defer e.releaseLog(tl)

	var ver int
	var stateStr string
	err = tl.db.QueryRow(`SELECT schema_version, seq, state_json FROM projection_checkpoints WHERE id = 1`).Scan(&ver, &seq, &stateStr)
	if err == sql.ErrNoRows {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	if ver != schemaVersion {
		return 0, nil, false, nil
	}
	if !validateCheckpointPayloadSeq(seq, []byte(stateStr)) {
		tl.wmu.Lock()
		_, _ = tl.db.Exec(`DELETE FROM projection_checkpoints WHERE id = 1`)
		tl.wmu.Unlock()
		return 0, nil, false, nil
	}
	return seq, []byte(stateStr), true, nil
}
