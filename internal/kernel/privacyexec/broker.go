package privacyexec

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

const (
	defaultExecTimeout = 120 * time.Second
	maxExecTimeout     = 600 * time.Second
	maxOutputBytes     = 256 << 10 // 256 KiB per stream
)

// ExecRequest is sent from the stdio MCP bridge to the host-side Broker.
type ExecRequest struct {
	Command        string            `json:"command"`
	Stdin          string            `json:"stdin,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Cwd            string            `json:"cwd,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
}

// ExecResponse is returned to the MCP bridge with stdout/stderr already masked.
type ExecResponse struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Error    string `json:"error,omitempty"`
}

type sessionBinding struct {
	approve  func(context.Context, ExecRequest) error
	native   native.Handler
	tc       *tenant.Context
	threadID string
	cwd      string
}

// Broker runs inside the host im-xiaoming process (outside the Agent's FUSE mount)
// over a 0600 Unix domain socket. It unmasks placeholders into commands/stdin/env,
// executes against the real workspace directory, and re-masks stdout/stderr before
// anything returns to the Agent or cloud LLM.
type Broker struct {
	sockPath string
	guard    *privacy.Guard
	sandbox  *sandbox.Engine

	ln     net.Listener
	srv    *http.Server
	mu     sync.RWMutex
	tokens map[string]sessionBinding
}

func NewBroker(sockPath string, guard *privacy.Guard, sb *sandbox.Engine) (*Broker, error) {
	if strings.TrimSpace(sockPath) == "" {
		return nil, errors.New("privacyexec socket path required")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create privacyexec socket dir: %w", err)
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("listen privacyexec unix socket: %w", err)
	}
	_ = os.Chmod(sockPath, 0o600)

	b := &Broker{
		sockPath: sockPath,
		guard:    guard,
		sandbox:  sb,
		ln:       ln,
		tokens:   make(map[string]sessionBinding),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/exec", b.handleExec)
	mux.HandleFunc("/native", b.handleNative)
	b.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = b.srv.Serve(ln)
	}()
	return b, nil
}

func (b *Broker) SocketPath() string {
	if b == nil {
		return ""
	}
	return b.sockPath
}

func (b *Broker) Close() {
	if b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if b.srv != nil {
		_ = b.srv.Shutdown(ctx)
	}
	if b.ln != nil {
		_ = b.ln.Close()
	}
	if b.sockPath != "" {
		_ = os.Remove(b.sockPath)
	}
}

// RegisterSession mints a random per-connection bearer token strictly scoped to (tc, threadID, cwd).
func (b *Broker) RegisterSession(tc *tenant.Context, threadID, cwd string) string {
	return b.RegisterGuardedSession(tc, threadID, cwd, nil)
}

func (b *Broker) RegisterGuardedSession(tc *tenant.Context, threadID, cwd string, approve func(context.Context, ExecRequest) error) string {
	if b == nil || tc == nil || threadID == "" {
		return ""
	}
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	tok := hex.EncodeToString(raw[:])
	b.mu.Lock()
	b.tokens[tok] = sessionBinding{approve: approve, tc: tc, threadID: threadID, cwd: cwd}
	b.mu.Unlock()
	return tok
}

func (b *Broker) RevokeSession(tok string) {
	if b == nil || tok == "" {
		return
	}
	b.mu.Lock()
	delete(b.tokens, tok)
	b.mu.Unlock()
}

func (b *Broker) lookupToken(got string) (sessionBinding, bool) {
	if got == "" {
		return sessionBinding{}, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for tok, bind := range b.tokens {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(got)) == 1 {
			return bind, true
		}
	}
	return sessionBinding{}, false
}

func (b *Broker) handleExec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeExecJSON(w, http.StatusMethodNotAllowed, ExecResponse{ExitCode: -1, Error: "method not allowed"})
		return
	}
	auth := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	bind, ok := b.lookupToken(auth)
	if !ok || bind.native != nil {
		writeExecJSON(w, http.StatusUnauthorized, ExecResponse{ExitCode: -1, Error: "invalid privacy-exec session token"})
		return
	}
	var req ExecRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		writeExecJSON(w, http.StatusBadRequest, ExecResponse{ExitCode: -1, Error: "invalid json: " + err.Error()})
		return
	}
	if bind.approve != nil {
		if err := bind.approve(r.Context(), req); err != nil {
			writeExecJSON(w, 403, ExecResponse{ExitCode: -1, Error: err.Error()})
			return
		}
	}
	res := b.Execute(r.Context(), bind.tc, bind.threadID, bind.cwd, req)
	writeExecJSON(w, http.StatusOK, res)
}

func (b *Broker) Execute(ctx context.Context, tc *tenant.Context, threadID, defaultCWD string, req ExecRequest) ExecResponse {
	if strings.TrimSpace(req.Command) == "" {
		return ExecResponse{ExitCode: -1, Error: "command is required"}
	}

	unmask := func(s string) string {
		if b.guard == nil || !b.guard.Enabled() || s == "" {
			return s
		}
		return b.guard.UnmaskText(tc.UserID, threadID, s)
	}

	cmdText := unmask(req.Command)
	stdinText := unmask(req.Stdin)

	dir := defaultCWD
	if strings.TrimSpace(req.Cwd) != "" {
		cand := unmask(strings.TrimSpace(req.Cwd))
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(defaultCWD, cand)
		}
		safeDir, err := tc.ResolveWorkspacePath(cand)
		if err != nil {
			return ExecResponse{ExitCode: -1, Error: "invalid cwd: " + err.Error()}
		}
		dir = safeDir
	}
	if dir == "" {
		dir = tc.WorkspaceRoot
	}

	extraEnv := make(map[string]string, len(req.Env))
	for k, v := range req.Env {
		if strings.TrimSpace(k) == "" {
			continue
		}
		extraEnv[k] = unmask(v)
	}

	timeout := defaultExecTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
		if timeout > maxExecTimeout {
			timeout = maxExecTimeout
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shellBin := "/bin/bash"
	if _, err := os.Stat(shellBin); err != nil {
		shellBin = "/bin/sh"
	}
	shellArgs := []string{"-lc", cmdText}

	cmdBin := shellBin
	cmdArgs := shellArgs
	cmdDir := dir
	cmdEnv := tc.SubprocessEnv(extraEnv)

	// Non-admin tenants still run inside their OS bubblewrap sandbox (over their REAL
	// workspace dir, without FUSE overlay, preserving full tenant isolation).
	if b.sandbox != nil && !tc.IsAdmin() {
		spec, err := b.sandbox.WrapCommand(tc, dir, cmdBin, cmdArgs, extraEnv)
		if err != nil {
			return ExecResponse{ExitCode: -1, Error: "sandbox wrap failed: " + err.Error()}
		}
		cmdBin, cmdArgs, cmdDir, cmdEnv = spec.Binary, spec.Args, spec.Dir, spec.Env
	}

	cmd := exec.CommandContext(runCtx, cmdBin, cmdArgs...)
	cmd.Dir = cmdDir
	cmd.Env = cmdEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}

	stdoutBuf := &cappedBuffer{limit: maxOutputBytes}
	stderrBuf := &cappedBuffer{limit: maxOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return ExecResponse{ExitCode: -1, Error: "start command: " + err.Error()}
	}

	// Kill entire process group if context expires.
	done := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-done:
		}
	}()

	waitErr := cmd.Wait()
	close(done)

	exitCode := 0
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	rawOut := stdoutBuf.String()
	rawErr := stderrBuf.String()

	// Mask BOTH stdout and stderr before returning anything to the Agent / cloud LLM.
	maskedOut := rawOut
	maskedErr := rawErr
	if b.guard != nil && b.guard.Enabled() {
		maskCtx, maskCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer maskCancel()
		if strings.TrimSpace(rawOut) != "" {
			if m, _, err := b.guard.MaskText(maskCtx, tc.UserID, threadID, rawOut); err == nil {
				maskedOut = m
			} else {
				maskedOut = "[privacy-exec: output suppressed because masking failed]"
			}
		}
		if strings.TrimSpace(rawErr) != "" {
			if m, _, err := b.guard.MaskText(maskCtx, tc.UserID, threadID, rawErr); err == nil {
				maskedErr = m
			} else {
				maskedErr = "[privacy-exec: stderr suppressed because masking failed]"
			}
		}
	}

	return ExecResponse{
		ExitCode: exitCode,
		Stdout:   maskedOut,
		Stderr:   maskedErr,
		TimedOut: timedOut,
	}
}

type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.limit - c.buf.Len()
	if rem <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = c.buf.Write(p[:rem])
		c.truncated = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return c.buf.String() + "\n...[output truncated]"
	}
	return c.buf.String()
}

func writeExecJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
