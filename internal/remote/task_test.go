package remote

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTaskLifecycleAndOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is POSIX specific")
	}
	m := newTaskManager()
	started, err := m.start(ExecRequest{Command: "printf hello; printf warning >&2; exit 7", TimeoutSeconds: 5})
	if err != nil || started.TaskID == "" || started.Status != "running" {
		t.Fatalf("start failed: %+v %v", started, err)
	}
	finished, err := m.handle(TaskRequest{TaskID: started.TaskID, Action: "wait", WaitSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != "failed" || finished.ExitCode == nil || *finished.ExitCode != 7 || finished.Stdout != "hello" || finished.Stderr != "warning" {
		t.Fatalf("unexpected task result: %+v", finished)
	}
	if _, err := m.handle(TaskRequest{TaskID: started.TaskID, Action: "invalid"}); err == nil {
		t.Fatal("invalid action accepted")
	}
}

func TestTaskCloseTerminatesProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is POSIX specific")
	}
	m := newTaskManager()
	started, err := m.start(ExecRequest{Command: "sleep 30", TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	m.close()
	if time.Since(begin) > 3*time.Second {
		t.Fatal("task manager close left process running")
	}
	task, err := m.get(started.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := task.snapshot(); snapshot.Status != "canceled" {
		t.Fatalf("unexpected close status: %+v", snapshot)
	}
}

type approvalReader struct {
	reader  *io.PipeReader
	entered chan struct{}
	once    sync.Once
}

func (r *approvalReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	return r.reader.Read(p)
}

func TestLocalApprovalDecision(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is POSIX specific")
	}
	for _, test := range []struct {
		answer string
		allow  bool
	}{{"yes\n", true}, {"no\n", false}} {
		manager := newTaskManager()
		agent := &Agent{input: bufio.NewReader(strings.NewReader(test.answer)), output: io.Discard, tasks: manager}
		result, err := agent.execute(t.Context(), MethodExecStart, ExecRequest{Command: "printf approved", TimeoutSeconds: 5})
		if !test.allow {
			if err == nil || !strings.Contains(err.Error(), "denied") {
				t.Fatalf("expected local denial, got %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		started := result.(TaskSnapshot)
		finished, err := manager.handle(TaskRequest{TaskID: started.TaskID, Action: "wait", WaitSeconds: 5})
		if err != nil || finished.Stdout != "approved" {
			t.Fatalf("approved command did not run: %+v %v", finished, err)
		}
	}
}

func TestCanceledApprovalDoesNotExecute(t *testing.T) {
	pipeReader, pipeWriter := io.Pipe()
	defer pipeReader.Close()
	defer pipeWriter.Close()
	reader := &approvalReader{reader: pipeReader, entered: make(chan struct{})}
	manager := newTaskManager()
	agent := &Agent{input: bufio.NewReader(reader), output: io.Discard, tasks: manager}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := agent.execute(ctx, MethodExecStart, ExecRequest{Command: "printf must-not-run"})
		done <- err
	}()
	<-reader.entered
	cancel()
	_, _ = io.WriteString(pipeWriter, "yes\n")
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected canceled approval result: %v", err)
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if len(manager.tasks) != 0 {
		t.Fatal("canceled request started a task")
	}
}

func TestRemoteFileReadWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote.log")
	if _, err := writeRemoteFile(WriteRequest{Path: path, Content: "你好"}); err != nil {
		t.Fatal(err)
	}
	if _, err := writeRemoteFile(WriteRequest{Path: path, Content: "\nsecond", Append: true}); err != nil {
		t.Fatal(err)
	}
	read, err := readRemoteFile(path)
	if err != nil || read.Content != "你好\nsecond" || read.Encoding != "utf-8" || read.Size != int64(len(read.Content)) {
		t.Fatalf("unexpected read: %+v %v", read, err)
	}
	binaryPath := filepath.Join(filepath.Dir(path), "binary")
	if err := os.WriteFile(binaryPath, []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	binary, err := readRemoteFile(binaryPath)
	if err != nil || binary.Encoding != "base64" || binary.Content != base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 3}) {
		t.Fatalf("unexpected binary read: %+v %v", binary, err)
	}
	largePath := filepath.Join(filepath.Dir(path), "large")
	if err := os.WriteFile(largePath, []byte(strings.Repeat("x", MaxFileBytes+10)), 0o644); err != nil {
		t.Fatal(err)
	}
	large, err := readRemoteFile(largePath)
	if err != nil || !large.Truncated || len(large.Content) != MaxFileBytes {
		t.Fatalf("unexpected truncated read: %+v %v", large, err)
	}
}
