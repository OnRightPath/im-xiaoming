// Package account coordinates operations that can rotate a host CLI login.
package account

import (
	"context"
	"os"
	"path/filepath"
	"sync"
)

var gates sync.Map

// Lock serializes by credential source, even for different agent aliases.
// Only configured host accounts are keys. No tenant path or token is used.
func Lock(ctx context.Context, provider string, env map[string]string) (func(), error) {
	home, _ := os.UserHomeDir()
	if provider == "codex" {
		if p := env["CODEX_HOME"]; p != "" {
			home = p
		} else {
			home = filepath.Join(home, ".codex")
		}
	}
	if p, err := filepath.EvalSymlinks(home); err == nil {
		home = p
	}
	v, _ := gates.LoadOrStore(provider+"\x00"+filepath.Clean(home), make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	}
}
