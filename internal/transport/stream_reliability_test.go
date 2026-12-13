package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type blockedWritePTY struct {
	writeStarted chan struct{}
	writeOnce    sync.Once
	closed       chan struct{}
	closeOnce    sync.Once
	closeCount   atomic.Int32
}

func newBlockedWritePTY() *blockedWritePTY {
	return &blockedWritePTY{
		writeStarted: make(chan struct{}),
		closed:       make(chan struct{}),
	}
}

func (p *blockedWritePTY) Read(_ []byte) (int, error) {
	<-p.closed
	return 0, io.EOF
}

func (p *blockedWritePTY) Write(_ []byte) (int, error) {
	p.writeOnce.Do(func() { close(p.writeStarted) })
	// Simulate PTY input buffer completely full until session is closed.
	<-p.closed
	return 0, io.ErrClosedPipe
}

func (p *blockedWritePTY) Resize(_, _ uint16) error { return nil }

func (p *blockedWritePTY) Close() error {
	p.closeOnce.Do(func() {
		p.closeCount.Add(1)
		close(p.closed)
	})
	return nil
}

// [T-19] Disconnecting a WebSocket client while PTY Write is blocked must cleanly tear down
// the handler, writer goroutine, reader goroutine, and PTY session within a bounded deadline.
func TestBridgePTYStream_BlockedWriteDisconnectsCleanly(t *testing.T) {
	fakePTY := newBlockedWritePTY()
	handlerDone := make(chan struct{})

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		defer close(handlerDone)
		bridgePTYStream(conn, fakePTY)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)

	// Send input so the PTY writer goroutine blocks inside fakePTY.Write.
	require.NoError(t, clientConn.WriteMessage(websocket.TextMessage, []byte(`{"type":"input","data":"blocked-input"}`)))
	select {
	case <-fakePTY.writeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not reach blocked PTY Write")
	}

	// Also queue a couple more messages while blocked, then disconnect the client.
	require.NoError(t, clientConn.WriteMessage(websocket.TextMessage, []byte(`{"type":"input","data":"more"}`)))
	require.NoError(t, clientConn.Close())

	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("bridgePTYStream hung after client disconnect while PTY Write was blocked")
	}
	require.Equal(t, int32(1), fakePTY.closeCount.Load(), "PTY session must be closed on teardown")
}

// [T-21] When file write succeeds on disk but journal.Append fails, HandleWorkspaceUpload must
// return a non-200 error response that explicitly reports the committed file and journal failure.
func TestHandleWorkspaceUpload_JournalFailureReportsDiskState(t *testing.T) {
	tmp := t.TempDir()
	ctrl, err := store.NewControlStore(tmp)
	require.NoError(t, err)
	defer ctrl.Close()

	jEngine := journal.NewEngine(filepath.Join(tmp, "journal"))
	proj := projection.NewEngine(jEngine)
	defer proj.Close()
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	gate := policy.NewGate(proj)
	wsMgr := workspace.NewManager(gate, sb)
	wb := workbench.NewService(config.Default(), ctrl, jEngine, proj, wsMgr, gate, nil, nil)

	wsDir := filepath.Join(tmp, "ws-root")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: wsDir,
		AllowedAgents: []string{"*"},
	}

	// Register a workspace before closing the journal DB.
	regRes, err := wb.Dispatch(context.Background(), tc, "workspace.register", json.RawMessage(`{"name":"work","path":""}`))
	require.NoError(t, err)
	wsID, _ := regRes["id"].(string)
	wsPath, _ := regRes["path"].(string)
	require.NotEmpty(t, wsID)
	require.NotEmpty(t, wsPath)

	// Ensure projection state is hydrated, then close the journal engine to inject Append failure!
	_, err = proj.StateFor(tc.UserID)
	require.NoError(t, err)
	require.NoError(t, jEngine.Close())

	srv := &Server{
		journal:   jEngine,
		workspace: wsMgr,
		workbench: wb,
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	require.NoError(t, mw.WriteField("workspaceId", wsID))
	p, err := mw.CreateFormFile("files", "saved.txt")
	require.NoError(t, err)
	_, err = io.WriteString(p, "persisted-on-disk")
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	req := httptest.NewRequest(http.MethodPost, "/api/workspace/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	srv.HandleWorkspaceUpload(rec, req, tc)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	var resp struct {
		OK            bool                 `json:"ok"`
		Partial       bool                 `json:"partial"`
		JournalFailed bool                 `json:"journalFailed"`
		Error         string               `json:"error"`
		Uploaded      []uploadedFileResult `json:"uploaded"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.False(t, resp.OK)
	require.True(t, resp.Partial)
	require.True(t, resp.JournalFailed)
	require.Len(t, resp.Uploaded, 1)
	require.Equal(t, "saved.txt", resp.Uploaded[0].Name)
	require.True(t, resp.Uploaded[0].JournalFailed)

	// Confirm the file really was written to disk (response matches reality).
	diskBytes, err := os.ReadFile(filepath.Join(wsPath, "saved.txt"))
	require.NoError(t, err)
	require.Equal(t, "persisted-on-disk", string(diskBytes))
}
