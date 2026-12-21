package pty

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	ptyx "github.com/creack/pty"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

type Session struct {
	cmd       *exec.Cmd
	ptmx      *os.File
	closeOnce sync.Once
	waitDone  chan struct{}
}

// Start launches an interactive shell authorized by policy.Gate and isolated by sandbox.Engine.
func Start(gate *policy.Gate, sb *sandbox.Engine, tc *tenant.Context, cwd string, rows, cols uint16) (*Session, error) {
	safeDir, err := gate.AuthorizePTY(tc, cwd)
	if err != nil {
		return nil, err
	}
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	spec, err := sb.WrapInteractivePTY(tc, safeDir, shell, nil, map[string]string{"TERM": "xterm-256color"})
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 96
	}
	ptmx, err := ptyx.StartWithSize(cmd, &ptyx.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}
	sess := &Session{
		cmd:      cmd,
		ptmx:     ptmx,
		waitDone: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(sess.waitDone)
	}()
	return sess, nil
}

func (s *Session) Read(p []byte) (int, error)  { return s.ptmx.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.ptmx.Write(p) }

func (s *Session) Resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return nil
	}
	return ptyx.Setsize(s.ptmx, &ptyx.Winsize{Rows: rows, Cols: cols})
}

func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.ptmx != nil {
			err = s.ptmx.Close()
		}
		if s.cmd != nil && s.cmd.Process != nil {
			select {
			case <-s.waitDone:
			default:
				pid := s.cmd.Process.Pid
				_ = syscall.Kill(-pid, syscall.SIGTERM)
				select {
				case <-s.waitDone:
				case <-time.After(300 * time.Millisecond):
					select {
					case <-s.waitDone:
					default:
						_ = syscall.Kill(-pid, syscall.SIGKILL)
						_ = s.cmd.Process.Kill()
					}
					<-s.waitDone
				}
			}
		} else if s.waitDone != nil {
			<-s.waitDone
		}
	})
	return err
}

var _ io.ReadWriteCloser = (*Session)(nil)
