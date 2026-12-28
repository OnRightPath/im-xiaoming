// Package account coordinates operations that can rotate a host CLI login.
package account

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	HostCodexHomeEnv  = "IM_XIAOMING_HOST_CODEX_HOME"
	CodexProjectedEnv = "IM_XIAOMING_CODEX_PROJECTED"
)

// IsProjectedCodex reports whether env targets an already-projected,
// refresh-token-free Codex home that cannot rotate the host credential.
func IsProjectedCodex(env map[string]string) bool {
	return env[CodexProjectedEnv] == "1"
}

// IsInternalEnv reports whether key is an im-xiaoming coordination variable
// that must be stripped before spawning external CLI subprocesses.
func IsInternalEnv(key string) bool {
	return key == HostCodexHomeEnv || key == CodexProjectedEnv
}

// Lock serializes by credential source across processes, even for different
// agent aliases and service instances. Only configured host accounts are keys.
func Lock(ctx context.Context, provider string, env map[string]string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	provider = strings.TrimSpace(provider)
	if provider == "" || provider == "." || provider == ".." || strings.ContainsAny(provider, "/\\") {
		return nil, errors.New("invalid account lock provider")
	}
	home, _ := os.UserHomeDir()
	if provider == "codex" {
		if p := strings.TrimSpace(env[HostCodexHomeEnv]); p != "" {
			home = p
		} else if p := strings.TrimSpace(env["CODEX_HOME"]); p != "" {
			home = p
		} else if home != "" {
			home = filepath.Join(home, ".codex")
		}
	}
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("invalid account lock directory")
	}
	home = filepath.Clean(home)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	if p, err := filepath.EvalSymlinks(home); err == nil {
		home = p
	}
	name := ".im-xiaoming-" + provider + ".lock"
	if provider == "codex" {
		name = ".im-xiaoming-account.lock"
	}
	file, err := os.OpenFile(filepath.Join(home, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = file.Close()
			return nil, err
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
