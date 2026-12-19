package acp

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/sandbox"
)

const (
	maxACPStderrBytes      = 64 * 1024       // 64 KiB cap for main ACP subprocess stderr diagnostics
	maxTerminalOutputBytes = 2 * 1024 * 1024 // 2 MiB server cap for ACP terminal output
)

// tailBuffer is a synchronized bounded tail buffer that retains at most limit
// trailing bytes, truncating from the beginning on UTF-8 character boundaries.
type tailBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       []byte
	truncated bool
}

func newTailBuffer(limit int) *tailBuffer {
	if limit < 0 {
		limit = 0
	}
	return &tailBuffer{limit: limit}
}

func trimUTF8Start(b []byte) []byte {
	for i := 0; i < 3 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	return b
}

func trimUTF8End(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	// Strip at most 3 trailing bytes if the cut split a multi-byte UTF-8 rune.
	start := len(b) - 1
	for i := 0; i < 3 && start > 0 && !utf8.RuneStart(b[start]); i++ {
		start--
	}
	if start >= 0 && start < len(b) {
		r, size := utf8.DecodeRune(b[start:])
		if r == utf8.RuneError && size == 1 && !utf8.FullRune(b[start:]) {
			return b[:start]
		}
	}
	return b
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.limit <= 0 {
		b.truncated = true
		return len(p), nil
	}

	if len(p) >= b.limit {
		if len(b.buf) > 0 || len(p) > b.limit {
			b.truncated = true
		}
		tail := p[len(p)-b.limit:]
		if b.truncated {
			tail = trimUTF8Start(tail)
		}
		if cap(b.buf) < len(tail) || cap(b.buf) > b.limit {
			b.buf = make([]byte, len(tail), b.limit)
		} else {
			b.buf = b.buf[:len(tail)]
		}
		copy(b.buf, tail)
		return len(p), nil
	}

	total := len(b.buf) + len(p)
	if total <= b.limit {
		if cap(b.buf) < total {
			newCap := cap(b.buf) * 2
			if newCap < 1024 {
				newCap = 1024
			}
			if newCap < total {
				newCap = total
			}
			if newCap > b.limit {
				newCap = b.limit
			}
			nb := make([]byte, len(b.buf), newCap)
			copy(nb, b.buf)
			b.buf = nb
		}
		b.buf = append(b.buf, p...)
		return len(p), nil
	}

	b.truncated = true
	drop := total - b.limit
	keep := len(b.buf) - drop
	if cap(b.buf) < b.limit {
		nb := make([]byte, b.limit)
		copy(nb, b.buf[drop:])
		copy(nb[keep:], p)
		b.buf = nb
	} else {
		copy(b.buf[:keep], b.buf[drop:])
		b.buf = append(b.buf[:keep], p...)
	}
	trimmed := trimUTF8Start(b.buf)
	if len(trimmed) != len(b.buf) {
		copy(b.buf, trimmed)
		b.buf = b.buf[:len(trimmed)]
	}
	return len(p), nil
}

func (b *tailBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf), b.truncated
}

func (b *tailBuffer) String() string {
	s, _ := b.Snapshot()
	return s
}

type acpTerm struct {
	cmd    *exec.Cmd
	buf    *tailBuffer
	done   chan struct{}
	mu     sync.Mutex
	reaped bool
	exitCd int
}

func (t *acpTerm) Write(p []byte) (int, error) {
	return t.buf.Write(p)
}

func (t *acpTerm) kill() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.reaped && t.cmd != nil && t.cmd.Process != nil {
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (c *connClient) CreateTerminal(_ context.Context, req sdk.CreateTerminalRequest) (sdk.CreateTerminalResponse, error) {
	if !c.hostToolsEnabled() {
		return sdk.CreateTerminalResponse{}, errors.New("host terminal disabled")
	}
	c.termMu.Lock()
	if c.termClosed {
		c.termMu.Unlock()
		return sdk.CreateTerminalResponse{}, errors.New("connection closed")
	}
	c.termMu.Unlock()

	dir := c.cwd
	if req.Cwd != nil && strings.TrimSpace(*req.Cwd) != "" {
		rawDir := strings.TrimSpace(*req.Cwd)
		if !filepath.IsAbs(rawDir) && c.cwd != "" {
			rawDir = filepath.Join(c.cwd, rawDir)
		}
		safeDir, err := c.tc.ResolveWorkspacePath(rawDir)
		if err != nil {
			return sdk.CreateTerminalResponse{}, err
		}
		dir = safeDir
	}
	cmdBin := req.Command
	cmdArgs := req.Args
	cmdDir := dir
	cmdEnv := c.tc.SubprocessEnv(nil)
	if c.adapter != nil && c.adapter.sandbox != nil {
		if !c.tc.IsAdmin() {
			var mounts []sandbox.MountSpec
			if c.privacyMount != nil {
				srcDir := c.privacyMount.SourceDir()
				mounts = append(mounts, sandbox.MountSpec{
					Src:      c.privacyMount.MountPoint(),
					Dst:      srcDir,
					ReadOnly: false,
					Override: true,
				})
				if realSrc, err := filepath.EvalSymlinks(srcDir); err == nil && realSrc != "" && realSrc != srcDir {
					mounts = append(mounts, sandbox.MountSpec{
						Src:      c.privacyMount.MountPoint(),
						Dst:      realSrc,
						ReadOnly: false,
						Override: true,
					})
				}
			}
			spec, err := c.adapter.sandbox.WrapCommandWithMounts(c.tc, dir, cmdBin, cmdArgs, nil, mounts)
			if err != nil {
				return sdk.CreateTerminalResponse{}, err
			}
			cmdBin, cmdArgs, cmdDir, cmdEnv = spec.Binary, spec.Args, spec.Dir, spec.Env
		}
		if c.privacyMount != nil && (c.tc.IsAdmin() || !c.adapter.sandbox.CanIsolate()) {
			if overlaySpec, ok := c.adapter.sandbox.WrapOverlay(dir, c.privacyMount.MountPoint(), c.privacyMount.SourceDir(), cmdBin, cmdArgs, cmdEnv); ok {
				cmdBin, cmdArgs, cmdDir, cmdEnv = overlaySpec.Binary, overlaySpec.Args, overlaySpec.Dir, overlaySpec.Env
			} else {
				return sdk.CreateTerminalResponse{}, errors.New("terminal PrivacyFS overlay unavailable")
			}
		}
	}

	limit := maxTerminalOutputBytes
	if req.OutputByteLimit != nil {
		if *req.OutputByteLimit <= 0 {
			limit = 0
		} else if *req.OutputByteLimit < limit {
			limit = *req.OutputByteLimit
		}
	}

	cmd := exec.Command(cmdBin, cmdArgs...)
	cmd.Dir = cmdDir
	cmd.Env = cmdEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	mt := &acpTerm{cmd: cmd, buf: newTailBuffer(limit), done: make(chan struct{})}
	cmd.Stdout = mt
	cmd.Stderr = mt
	if err := cmd.Start(); err != nil {
		return sdk.CreateTerminalResponse{}, err
	}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		mt.mu.Lock()
		mt.reaped = true
		mt.exitCd = code
		mt.mu.Unlock()
		close(mt.done)
	}()

	if c.onBeforeRegisterTerminal != nil {
		c.onBeforeRegisterTerminal()
	}

	id := uuid.NewString()
	c.termMu.Lock()
	if c.termClosed {
		c.termMu.Unlock()
		mt.kill()
		<-mt.done
		return sdk.CreateTerminalResponse{}, errors.New("connection closed")
	}
	if c.terminals == nil {
		c.terminals = make(map[string]*acpTerm)
	}
	c.terminals[id] = mt
	c.termMu.Unlock()
	return sdk.CreateTerminalResponse{TerminalId: id}, nil
}

func (c *connClient) TerminalOutput(_ context.Context, req sdk.TerminalOutputRequest) (sdk.TerminalOutputResponse, error) {
	c.termMu.Lock()
	mt := c.terminals[req.TerminalId]
	c.termMu.Unlock()
	if mt == nil {
		return sdk.TerminalOutputResponse{}, errors.New("terminal not found")
	}
	out, truncated := mt.buf.Snapshot()
	resp := sdk.TerminalOutputResponse{Output: out, Truncated: truncated}
	select {
	case <-mt.done:
		cd := mt.exitCd
		resp.ExitStatus = &sdk.TerminalExitStatus{ExitCode: &cd}
	default:
	}
	return resp, nil
}

func (c *connClient) WaitForTerminalExit(ctx context.Context, req sdk.WaitForTerminalExitRequest) (sdk.WaitForTerminalExitResponse, error) {
	c.termMu.Lock()
	mt := c.terminals[req.TerminalId]
	c.termMu.Unlock()
	if mt == nil {
		return sdk.WaitForTerminalExitResponse{}, errors.New("terminal not found")
	}
	select {
	case <-mt.done:
		cd := mt.exitCd
		return sdk.WaitForTerminalExitResponse{ExitCode: &cd}, nil
	case <-ctx.Done():
		return sdk.WaitForTerminalExitResponse{}, ctx.Err()
	}
}

func (c *connClient) KillTerminal(_ context.Context, req sdk.KillTerminalRequest) (sdk.KillTerminalResponse, error) {
	c.termMu.Lock()
	mt := c.terminals[req.TerminalId]
	c.termMu.Unlock()
	if mt != nil {
		mt.kill()
	}
	return sdk.KillTerminalResponse{}, nil
}

func (c *connClient) ReleaseTerminal(_ context.Context, req sdk.ReleaseTerminalRequest) (sdk.ReleaseTerminalResponse, error) {
	c.termMu.Lock()
	mt := c.terminals[req.TerminalId]
	delete(c.terminals, req.TerminalId)
	c.termMu.Unlock()
	if mt != nil {
		mt.kill()
	}
	return sdk.ReleaseTerminalResponse{}, nil
}
