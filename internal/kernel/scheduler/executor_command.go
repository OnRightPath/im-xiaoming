package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const maxCommandCaptureBytes = 64 * 1024

// boundedBuffer retains up to limit bytes safely across concurrent stdout/stderr writers.
type boundedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.buf.String()
	if b.truncated {
		out += "\n… [output truncated at 64 KiB]"
	}
	return out
}

func (s *Service) resolveWorkspaceDir(tc *tenant.Context, workspaceID string) (string, string, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		safeRoot, _, err := s.policy.AuthorizeWorkspacePath(tc, "", "")
		return "", safeRoot, err
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return "", "", err
	}
	ws, ok := st.GetWorkspace(wsID)
	if !ok {
		return "", "", fmt.Errorf("workspace %q not found", wsID)
	}
	safeRoot, _, err := s.policy.AuthorizeWorkspacePath(tc, ws.Path, "")
	if err != nil {
		return "", "", err
	}
	return wsID, safeRoot, nil
}

func (s *Service) executeCommand(
	ctx context.Context,
	tc *tenant.Context,
	job *store.ScheduledJobRecord,
	active *activeJobRun,
	startedAt time.Time,
) execOutcome {
	if !tc.IsAdmin() && !s.sandbox.CanIsolate() {
		return execOutcome{status: store.RunStatusFailed, errText: sandbox.ErrSandboxUnavailable.Error()}
	}
	var payload store.CommandPayload
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: fmt.Sprintf("invalid command payload: %v", err)}
	}
	wsID, cwd, err := s.resolveWorkspaceDir(tc, job.WorkspaceID)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}

	mode := strings.ToLower(strings.TrimSpace(payload.Mode))
	if mode == "" {
		mode = store.CommandModeShell
	}

	var outcome execOutcome
	switch mode {
	case store.CommandModeWorkspaceSnapshot:
		outcome = s.runWorkspaceSnapshotBackup(ctx, tc, job, cwd, payload, startedAt)
	case store.CommandModeShell:
		outcome = s.runSandboxedShellCommand(ctx, tc, cwd, payload.Command, active.output)
	default:
		return execOutcome{status: store.RunStatusFailed, errText: fmt.Sprintf("unsupported command mode %q", mode)}
	}

	// Optional failure diagnostic escalation: spawn an AI thread ONLY when the command fails.
	if outcome.status == store.RunStatusFailed && payload.OnFailureAgent && s.actor != nil && !active.agenda {
		diagThreadID := s.spawnFailureDiagnosis(tc, job, wsID, payload, outcome, startedAt)
		if diagThreadID != "" {
			outcome.threadID = diagThreadID
			_ = s.control.UpdateScheduledRunThread(active.runID, diagThreadID)
		}
	}
	return outcome
}

func (s *Service) runWorkspaceSnapshotBackup(
	ctx context.Context,
	tc *tenant.Context,
	job *store.ScheduledJobRecord,
	cwd string,
	payload store.CommandPayload,
	startedAt time.Time,
) execOutcome {
	if s.workspace == nil {
		return execOutcome{status: store.RunStatusFailed, errText: "workspace manager unavailable"}
	}
	label := strings.TrimSpace(payload.SnapshotLabel)
	if label == "" {
		label = fmt.Sprintf("scheduled-backup:%s", job.Name)
	}
	res, err := s.workspace.CaptureSnapshot(ctx, tc, cwd, fmt.Sprintf("%s (%s)", label, startedAt.UTC().Format("2006-01-02 15:04Z")))
	if err != nil {
		return execOutcome{
			status:  store.RunStatusFailed,
			errText: err.Error(),
			summary: err.Error(),
		}
	}
	exitZero := 0
	if res.Skipped {
		body := fmt.Sprintf("工作区快照已跳过：%s", res.SkipReason)
		return execOutcome{
			status:       store.RunStatusFailed,
			errText:      body,
			bodyMarkdown: body,
			summary:      body,
		}
	}
	shortOID := res.OID
	if len(shortOID) > 10 {
		shortOID = shortOID[:10]
	}
	summary := fmt.Sprintf("工作区快照 %s（%s）", shortOID, res.Branch)
	return execOutcome{
		status:   store.RunStatusSucceeded,
		exitCode: &exitZero,
		summary:  summary,
	}
}

func (s *Service) runSandboxedShellCommand(ctx context.Context, tc *tenant.Context, cwd, script string, outBuf *boundedBuffer) execOutcome {
	script = strings.TrimSpace(script)
	if script == "" {
		return execOutcome{status: store.RunStatusFailed, errText: "shell command is empty"}
	}
	if s.sandbox == nil {
		return execOutcome{status: store.RunStatusFailed, errText: "sandbox engine unavailable"}
	}
	spec, err := s.sandbox.WrapCommand(tc, cwd, "/bin/sh", []string{"-lc", script}, nil)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}

	if err := ctx.Err(); err != nil {
		return execOutcome{status: store.RunStatusCancelled, errText: err.Error()}
	}
	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

	if err := cmd.Start(); err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: fmt.Sprintf("start command: %v", err)}
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	cancelled := false
	timedOut := false

	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
		} else {
			cancelled = true
		}
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		select {
		case waitErr = <-waitCh:
		case <-time.After(2 * time.Second):
		}
	}

	output := strings.TrimSpace(outBuf.String())
	if timedOut {
		return execOutcome{
			status:       store.RunStatusFailed,
			bodyMarkdown: formatCommandMarkdown(script, -1, output, "command timed out"),
			summary:      truncateRunText("执行超时\n"+output, 600),
			errText:      "command timed out",
		}
	}
	if cancelled {
		return execOutcome{
			status:       store.RunStatusCancelled,
			bodyMarkdown: formatCommandMarkdown(script, -1, output, "command cancelled"),
			summary:      truncateRunText("已手动中止\n"+output, 600),
			errText:      "command cancelled",
		}
	}

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		return execOutcome{
			status:       store.RunStatusFailed,
			exitCode:     &exitCode,
			bodyMarkdown: formatCommandMarkdown(script, exitCode, output, waitErr.Error()),
			summary:      truncateRunText(outputOrFallback(output, waitErr.Error()), 1200),
			errText:      fmt.Sprintf("exit code %d: %v", exitCode, waitErr),
		}
	}

	return execOutcome{
		status:   store.RunStatusSucceeded,
		exitCode: &exitCode,
		summary:  truncateRunText(outputOrFallback(output, "命令执行成功（退出码 0）"), 1200),
	}
}

func formatCommandMarkdown(script string, exitCode int, output, errMsg string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 命令执行结果（退出码 `%d`）\n\n", exitCode)
	if errMsg != "" {
		fmt.Fprintf(&b, "> **异常**：%s\n\n", errMsg)
	}
	b.WriteString("### 执行命令\n```sh\n")
	b.WriteString(truncateRunText(script, 1200))
	b.WriteString("\n```\n")
	if output != "" {
		b.WriteString("\n### 输出日志\n```\n")
		b.WriteString(truncateRunText(output, 16000))
		b.WriteString("\n```\n")
	}
	return b.String()
}

func outputOrFallback(out, fallback string) string {
	if strings.TrimSpace(out) != "" {
		return out
	}
	return fallback
}

func (s *Service) spawnFailureDiagnosis(
	tc *tenant.Context,
	job *store.ScheduledJobRecord,
	wsID string,
	payload store.CommandPayload,
	failedOutcome execOutcome,
	startedAt time.Time,
) string {
	agentID, model, effort, err := s.resolveAgentConfig(tc, payload.AgentID, "", "")
	if err != nil {
		return ""
	}
	if err := s.policy.AuthorizeTurn(tc, agentID, model); err != nil {
		return ""
	}

	loc, _, _ := LoadTimezone(job.Timezone)
	if loc == nil {
		loc = time.UTC
	}
	agentPayload := &store.AgentTurnPayload{
		AgentID:        agentID,
		Model:          model,
		ThinkingEffort: effort,
		AutoApprove:    false,
	}
	threadID, err := s.ensureScheduledThread(tc, job, agentPayload, wsID, agentID, model, effort, store.SessionModeNewThread, startedAt.In(loc))
	if err != nil {
		return ""
	}

	diagPrompt := fmt.Sprintf(
		"定时任务「%s」执行失败，请基于以下失败信息简要分析根因并给出修复建议（不要擅自执行破坏性操作）：\n\n- 错误：%s\n\n%s",
		job.Name,
		failedOutcome.errText,
		truncateRunText(failedOutcome.bodyMarkdown, 4000),
	)
	_, _ = s.actor.StartMessage(tc, threadID, diagPrompt, false)
	return threadID
}
