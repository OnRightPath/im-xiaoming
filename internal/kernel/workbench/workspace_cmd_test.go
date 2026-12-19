package workbench_test

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func buildMinimalDocx(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	require.NoError(t, err)
	xml := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>
    <w:sectPr/>
  </w:body>
</w:document>`
	_, err = w.Write([]byte(xml))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestWorkspaceMutations_ReportJournalPersistenceFailureInsteadOfSeqZero(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))

	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	tc := &tenant.Context{
		UserID:        1,
		Username:      "alice",
		DisplayName:   "Alice",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: wsDir,
		RuntimeRoot:   filepath.Join(dir, "runtime"),
	}

	// Register workspace so tenant journal DB exists.
	regRes, err := svc.Dispatch(context.Background(), tc, "workspace.register", json.RawMessage(`{"name":"demo","path":"`+wsDir+`"}`))
	require.NoError(t, err)
	wsID := regRes["id"].(string)

	// Prepare a valid docx file with a redlined revision for resolve test.
	docxPath := filepath.Join(wsDir, "doc.docx")
	version := func() string {
		data, err := os.ReadFile(docxPath)
		require.NoError(t, err)
		return tenant.FileVersion(data)
	}
	require.NoError(t, os.WriteFile(docxPath, buildMinimalDocx(t, "hello world"), 0o644))
	// First apply redline while journal is healthy so a revision exists.
	_, err = svc.Dispatch(context.Background(), tc, "docx.apply_edits", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"doc.docx","version":"`+version()+`","redline":true,
		"edits":[{"blockId":"p-0","newText":"hello v2"}]
	}`))
	require.NoError(t, err)

	// Install trigger rejecting workspace.file.mutated journal inserts.
	jDB, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer jDB.Close()
	_, err = jDB.Exec(`CREATE TRIGGER block_file_mutated BEFORE INSERT ON events
		WHEN NEW.kind = 'workspace.file.mutated'
		BEGIN SELECT RAISE(ABORT, 'journal write rejected'); END`)
	require.NoError(t, err)

	// 1. workspace.file.write
	res, err := svc.Dispatch(context.Background(), tc, "workspace.file.write", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"note.txt","content":"abc"
	}`))
	require.ErrorContains(t, err, "journal persistence failed")
	require.ErrorContains(t, err, "journal write rejected")
	require.Nil(t, res)

	// 2. workspace.dir.create
	res, err = svc.Dispatch(context.Background(), tc, "workspace.dir.create", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"subdir"
	}`))
	require.ErrorContains(t, err, "journal persistence failed")
	require.Nil(t, res)

	// 3. workspace.file.delete
	res, err = svc.Dispatch(context.Background(), tc, "workspace.file.delete", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"note.txt"
	}`))
	require.ErrorContains(t, err, "journal persistence failed")
	require.Nil(t, res)

	// 4. docx.apply_edits
	res, err = svc.Dispatch(context.Background(), tc, "docx.apply_edits", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"doc.docx","version":"`+version()+`","redline":false,
		"edits":[{"blockId":"p-0","newText":"hello v3"}]
	}`))
	require.ErrorContains(t, err, "journal persistence failed")
	require.Nil(t, res)

	// 5. docx.resolve_revisions
	res, err = svc.Dispatch(context.Background(), tc, "docx.resolve_revisions", json.RawMessage(`{
		"workspaceId":"`+wsID+`","path":"doc.docx","version":"`+version()+`","action":"accept","all":true
	}`))
	require.ErrorContains(t, err, "journal persistence failed")
	require.Nil(t, res)

	t.Run("restore stops if backup cannot be recorded", func(t *testing.T) {
		captured, err := svc.Dispatch(t.Context(), tc, "workspace.snapshot.capture", json.RawMessage(`{"workspaceId":"`+wsID+`"}`))
		require.NoError(t, err)
		snapshot := captured["snapshot"].(*projection.SnapshotView)
		path := filepath.Join(wsDir, "unsaved.txt")
		require.NoError(t, os.WriteFile(path, []byte("keep me"), 0o644))
		_, err = jDB.Exec(`CREATE TRIGGER reject_backup BEFORE INSERT ON events
			WHEN NEW.kind = 'snapshot.created'
			BEGIN SELECT RAISE(ABORT, 'backup rejected'); END`)
		require.NoError(t, err)
		payload, err := json.Marshal(map[string]any{
			"workspaceId": wsID, "targetOid": snapshot.BeforeOID, "snapshotId": snapshot.ID, "wholeWorkspace": true,
		})
		require.NoError(t, err)
		_, err = svc.Dispatch(t.Context(), tc, "workspace.snapshot.restore", payload)
		require.ErrorContains(t, err, "backup rejected")
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "keep me", string(content))
	})
}

func TestSnapshotCapture_RejectsSkippedOrUnpinnedSnapshotWithoutPublishingEvent(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "a.txt"), []byte("hello\n"), 0o644))

	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)

	// 1. Disallowed snapshot root (/tmp) must fail manual capture and NOT publish snapshot.created.
	tcTmp := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: "/tmp",
		RuntimeRoot:   filepath.Join(dir, "runtime"),
	}
	res, err := svc.Dispatch(context.Background(), tcTmp, "workspace.snapshot.capture", json.RawMessage(`{"label":"disallowed"}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	require.Nil(t, res)

	evs, err := j.Replay(1, 0, 100)
	require.NoError(t, err)
	for _, ev := range evs {
		require.NotEqual(t, journal.EventSnapshotCreated, ev.Kind, "failed/skipped capture must never publish snapshot.created")
	}

	// 2. Failing update-ref (blocking refs/im-xiaoming with a regular file) must fail manual capture and NOT publish snapshot.created.
	tcWS := &tenant.Context{
		UserID:        2,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: wsDir,
		RuntimeRoot:   filepath.Join(dir, "runtime2"),
	}
	require.NoError(t, ws.InitGit(context.Background(), tcWS, wsDir))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".git", "refs", "im-xiaoming"), []byte("block"), 0o644))

	res, err = svc.Dispatch(context.Background(), tcWS, "workspace.snapshot.capture", json.RawMessage(`{"label":"unpinned"}`))
	require.Error(t, err)
	require.Nil(t, res)

	evs2, err := j.Replay(2, 0, 100)
	require.NoError(t, err)
	for _, ev := range evs2 {
		require.NotEqual(t, journal.EventSnapshotCreated, ev.Kind, "unpinned snapshot must never publish snapshot.created")
	}
}
