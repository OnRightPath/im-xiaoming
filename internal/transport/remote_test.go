package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/remote"
)

func TestRemoteAdminRequired(t *testing.T) {
	s := &Server{remoteHub: remote.NewHub()}
	w := httptest.NewRecorder()
	s.manageRemote(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"action":"issue"}`)), &tenant.Context{UserID: 2, Role: tenant.RoleUser})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected admin boundary, got %d", w.Code)
	}
}

func TestRemoteAgentEndToEnd(t *testing.T) {
	hub := remote.NewHub()
	s := &Server{remoteHub: hub, mux: http.NewServeMux()}
	s.mux.HandleFunc("/api/remote/exchange", s.exchangeRemote)
	s.mux.HandleFunc("/api/remote/ws", s.handleRemoteWS)
	ts := httptest.NewServer(s.mux)
	defer ts.Close()
	pair := hub.Issue(42)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- remote.RunAgent(ctx, remote.AgentConfig{
			Server: ts.URL, Code: pair.Code, Name: "test-node", ApproveAll: true,
			Input: strings.NewReader(""), Output: io.Discard, Error: io.Discard,
		})
	}()
	var node remote.NodeInfo
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		nodes := hub.List(42)
		if len(nodes) == 1 && nodes[0].Online {
			node = nodes[0]
			break
		}
		select {
		case err := <-agentDone:
			t.Fatalf("agent exited early: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if node.ID == "" {
		t.Fatal("agent did not connect")
	}
	if node.Name != "test-node" || node.OS == "" || node.Confirm {
		t.Fatalf("unexpected node metadata: %+v", node)
	}
	var started remote.TaskSnapshot
	requestCtx, requestCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer requestCancel()
	if err := hub.Request(requestCtx, 42, node.ID, remote.MethodExecStart, remote.ExecRequest{Command: "printf remote-ok", TimeoutSeconds: 5}, &started); err != nil {
		t.Fatal(err)
	}
	var finished remote.TaskSnapshot
	if err := hub.Request(requestCtx, 42, node.ID, remote.MethodTask, remote.TaskRequest{TaskID: started.TaskID, Action: "wait", WaitSeconds: 5}, &finished); err != nil {
		t.Fatal(err)
	}
	if finished.Status != "completed" || finished.Stdout != "remote-ok" || finished.ExitCode == nil || *finished.ExitCode != 0 {
		t.Fatalf("unexpected exec result: %+v", finished)
	}
	path := filepath.Join(t.TempDir(), "note.txt")
	var written remote.WriteResult
	if err := hub.Request(requestCtx, 42, node.ID, remote.MethodWrite, remote.WriteRequest{Path: path, Content: "from xiaoming"}, &written); err != nil {
		t.Fatal(err)
	}
	var read remote.ReadResult
	if err := hub.Request(requestCtx, 42, node.ID, remote.MethodRead, remote.ReadRequest{Path: path}, &read); err != nil {
		t.Fatal(err)
	}
	if read.Content != "from xiaoming" || written.Bytes != len(read.Content) {
		t.Fatalf("unexpected file result: %+v %+v", written, read)
	}
	if !hub.Revoke(42, node.ID) {
		t.Fatal("revoke failed")
	}
	select {
	case err := <-agentDone:
		if err == nil || !strings.Contains(err.Error(), "撤销") {
			t.Fatalf("unexpected revoke result: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not exit after revoke")
	}
}
