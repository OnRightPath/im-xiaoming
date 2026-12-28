package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	original := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buf.Write(p)
	}
	if original > remaining {
		b.truncated = true
	}
	return original, nil
}

func (b *limitedBuffer) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String(), b.truncated
}

type agentTask struct {
	id      string
	command string
	cancel  context.CancelFunc
	done    chan struct{}
	stdout  *limitedBuffer
	stderr  *limitedBuffer

	mu         sync.Mutex
	createdAt  time.Time
	finishedAt *time.Time
	exitCode   *int
	status     string
	err        string
}

func (t *agentTask) snapshot() TaskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	stdout, stdoutTruncated := t.stdout.snapshot()
	stderr, stderrTruncated := t.stderr.snapshot()
	command := t.command
	if len(command) > 2048 {
		command = command[:2048] + "…"
	}
	return TaskSnapshot{
		TaskID:          t.id,
		Command:         command,
		Status:          t.status,
		CreatedAt:       t.createdAt,
		FinishedAt:      t.finishedAt,
		ExitCode:        t.exitCode,
		Stdout:          stdout,
		Stderr:          stderr,
		OutputTruncated: stdoutTruncated || stderrTruncated,
		Error:           t.err,
	}
}

type taskManager struct {
	mu     sync.Mutex
	tasks  map[string]*agentTask
	closed bool
}

func newTaskManager() *taskManager {
	return &taskManager{tasks: make(map[string]*agentTask)}
}

func (m *taskManager) start(req ExecRequest) (TaskSnapshot, error) {
	if strings.TrimSpace(req.Command) == "" || len(req.Command) > MaxCommandBytes {
		return TaskSnapshot{}, errors.New("command is empty or too large")
	}
	if len(req.Cwd) > 4096 {
		return TaskSnapshot{}, errors.New("working directory is too long")
	}
	if req.TimeoutSeconds <= 0 {
		req.TimeoutSeconds = DefaultTimeoutSec
	}
	if req.TimeoutSeconds > MaxTimeoutSec {
		return TaskSnapshot{}, errors.New("command timeout exceeds 24 hours")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return TaskSnapshot{}, errors.New("agent is shutting down")
	}
	if len(m.tasks) >= 32 {
		m.reclaimFinishedLocked()
	}
	if len(m.tasks) >= 32 {
		m.mu.Unlock()
		return TaskSnapshot{}, errors.New("too many active remote tasks")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.TimeoutSeconds)*time.Second)
	t := &agentTask{
		id:        "task-" + randomToken(12),
		command:   req.Command,
		cancel:    cancel,
		done:      make(chan struct{}),
		stdout:    &limitedBuffer{limit: MaxOutputBytes},
		stderr:    &limitedBuffer{limit: MaxOutputBytes},
		createdAt: time.Now().UTC(),
		status:    "running",
	}
	m.tasks[t.id] = t
	m.mu.Unlock()

	cmd := shellCommand(ctx, req.Command)
	cmd.Dir = req.Cwd
	cmd.Stdout = t.stdout
	cmd.Stderr = t.stderr
	configureProcess(cmd)
	go func() {
		defer close(t.done)
		defer cancel()
		err := cmd.Run()
		finishedAt := time.Now().UTC()
		exitCode := 0
		status := "completed"
		errText := ""
		if err != nil {
			exitCode = -1
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			}
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				status = "timeout"
			case errors.Is(ctx.Err(), context.Canceled):
				status = "canceled"
			default:
				status = "failed"
			}
			errText = err.Error()
		}
		t.mu.Lock()
		t.finishedAt = &finishedAt
		t.exitCode = &exitCode
		t.status = status
		t.err = errText
		t.mu.Unlock()
	}()
	return t.snapshot(), nil
}

func (m *taskManager) reclaimFinishedLocked() {
	type finishedTask struct {
		id        string
		createdAt time.Time
	}
	finished := make([]finishedTask, 0, len(m.tasks))
	for id, t := range m.tasks {
		t.mu.Lock()
		done := t.finishedAt != nil
		t.mu.Unlock()
		if done {
			finished = append(finished, finishedTask{id: id, createdAt: t.createdAt})
		}
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].createdAt.Before(finished[j].createdAt) })
	for _, item := range finished {
		delete(m.tasks, item.id)
		if len(m.tasks) < 32 {
			return
		}
	}
}

func (m *taskManager) get(id string) (*agentTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[strings.TrimSpace(id)]
	if t == nil {
		return nil, errors.New("remote task not found")
	}
	return t, nil
}

func (m *taskManager) handle(req TaskRequest) (TaskSnapshot, error) {
	return m.handleContext(context.Background(), req)
}

func (m *taskManager) handleContext(ctx context.Context, req TaskRequest) (TaskSnapshot, error) {
	t, err := m.get(req.TaskID)
	if err != nil {
		return TaskSnapshot{}, err
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		action = "status"
	}
	switch action {
	case "status":
		return t.snapshot(), nil
	case "wait":
		wait := req.WaitSeconds
		if wait < 0 || wait > 60 {
			return TaskSnapshot{}, errors.New("wait must be from 0 to 60 seconds")
		}
		if wait == 0 {
			return t.snapshot(), nil
		}
		timer := time.NewTimer(time.Duration(wait) * time.Second)
		defer timer.Stop()
		select {
		case <-t.done:
		case <-timer.C:
		case <-ctx.Done():
			return t.snapshot(), ctx.Err()
		}
		return t.snapshot(), nil
	case "kill":
		t.cancel()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-t.done:
		case <-timer.C:
		}
		return t.snapshot(), nil
	default:
		return TaskSnapshot{}, fmt.Errorf("unknown task action %q", action)
	}
}

func (m *taskManager) close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	tasks := make([]*agentTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		t.cancel()
		tasks = append(tasks, t)
	}
	m.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for _, t := range tasks {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		timer := time.NewTimer(remaining)
		select {
		case <-t.done:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			return
		}
	}
}
