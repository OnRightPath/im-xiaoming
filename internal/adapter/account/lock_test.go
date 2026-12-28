package account

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLockSerializesProcesses(t *testing.T) {
	if os.Getenv("IM_XIAOMING_LOCK_HELPER") == "1" {
		unlock, err := Lock(context.Background(), "codex", map[string]string{"CODEX_HOME": os.Getenv("CODEX_HOME")})
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Println("locked")
		_, _ = os.Stdin.Read(make([]byte, 1))
		unlock()
		return
	}

	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockSerializesProcesses$")
	cmd.Env = append(os.Environ(), "IM_XIAOMING_LOCK_HELPER=1")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	ready := make(chan bool, 1)
	go func() {
		ready <- bufio.NewScanner(stdout).Scan()
	}()
	select {
	case ok := <-ready:
		require.True(t, ok)
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("lock helper did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err = Lock(ctx, "codex", map[string]string{HostCodexHomeEnv: home})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait())

	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := Lock(ctx, "codex", map[string]string{"CODEX_HOME": home})
	require.NoError(t, err)
	unlock()
	require.FileExists(t, filepath.Join(home, ".im-xiaoming-account.lock"))
}

func TestProjectedCodexHelpers(t *testing.T) {
	require.False(t, IsProjectedCodex(nil))
	require.False(t, IsProjectedCodex(map[string]string{}))
	require.False(t, IsProjectedCodex(map[string]string{CodexProjectedEnv: "0"}))
	require.True(t, IsProjectedCodex(map[string]string{CodexProjectedEnv: "1"}))

	require.True(t, IsInternalEnv(HostCodexHomeEnv))
	require.True(t, IsInternalEnv(CodexProjectedEnv))
	require.False(t, IsInternalEnv("CODEX_HOME"))
}

func TestLockRejectsRelativePathAndBadProvider(t *testing.T) {
	cwd := t.TempDir()
	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(cwd))
	t.Cleanup(func() { _ = os.Chdir(orig) })

	_, err = Lock(context.Background(), "codex", map[string]string{"CODEX_HOME": "relative-bogus"})
	require.Error(t, err)
	require.NoDirExists(t, filepath.Join(cwd, "relative-bogus"))

	_, err = Lock(context.Background(), "../escape", nil)
	require.Error(t, err)

	// Symlinked lock file must not be followed.
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, ".im-xiaoming-account.lock")))
	_, err = Lock(context.Background(), "codex", map[string]string{"CODEX_HOME": dir})
	require.Error(t, err)
}
