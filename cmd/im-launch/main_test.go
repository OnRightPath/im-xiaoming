package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/pkg/runner"
)

func TestGuestStopRequiresReleasedLease(test *testing.T) {
	dir := test.TempDir()
	id := strings.Repeat("a", 32)
	lease, err := lockTask(dir, id, true)
	require.NoError(test, err)
	defer lease.Close()
	attempts := 0
	remove := func(task string) error {
		require.Equal(test, id, task)
		attempts++
		return nil
	}
	require.ErrorIs(test, stop(dir, id, remove), syscall.EWOULDBLOCK)
	require.Equal(test, 1, attempts)
	require.NoError(test, lease.Close())
	require.NoError(test, stop(dir, id, remove))
	require.NoError(test, stop(dir, id, remove))
	_, err = lockTask(dir, id, true)
	require.ErrorContains(test, err, "already closed")
}

func TestGuestStopBeforeLaunch(test *testing.T) {
	dir := test.TempDir()
	id := strings.Repeat("a", 32)
	require.NoError(test, stop(dir, id, func(string) error { return nil }))
	_, err := lockTask(dir, id, true)
	require.ErrorContains(test, err, "already closed")
}

func TestGuestDockerV3(test *testing.T) {
	image := os.Getenv("IM_TEST_GUEST_IMAGE")
	if image == "" {
		test.Skip("requires a local v3 runner image")
	}
	for _, access := range []runner.Access{runner.Empty, runner.Copy} {
		test.Run(string(access), func(test *testing.T) {
			launch := runner.Launch{ID: strings.Repeat("d", 32), MemoryMiB: 512, Resource: runner.Resource{Access: access}}
			flags, err := mounts(launch)
			require.NoError(test, err)
			flags = append(flags, "--env=IM_GUEST_MODE="+string(access), "--env=IM_GUEST_ID="+launch.ID, "--env=IM_GUEST_MIB="+strconv.Itoa(launch.MemoryMiB))
			args := runner.DockerArgs(image, []string{"node", "-e", "process.stdout.write(JSON.stringify(require('fs').readdirSync('/workspace'))+'\\n'); process.stdin.resume()"}, launch.MemoryMiB, flags)
			ctx, cancel := context.WithTimeout(test.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "docker", args...)
			var log bytes.Buffer
			cmd.Stderr = &log
			stdin, err := cmd.StdinPipe()
			require.NoError(test, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(test, err)
			require.NoError(test, cmd.Start())
			defer func() { stdin.Close(); err := cmd.Wait(); require.NoError(test, err, log.String()) }()
			pipes := runner.Pipes{ReadCloser: stdout, WriteCloser: stdin}
			var ready string
			require.NoError(test, runner.Receive(pipes, &ready, 128))
			require.Equal(test, launch.ID, ready)
			session, err := yamux.Client(pipes, runner.Config())
			require.NoError(test, err)
			defer session.Close()
			control, err := session.Open()
			require.NoError(test, err)
			start := runner.Start{Version: runner.GuestVersion, Access: access}
			want := "[]\n"
			if access == runner.Copy {
				start.Files = map[string]runner.File{"main": {Text: "demo"}}
				want = "[\"main\"]\n"
			}
			require.NoError(test, runner.Send(control, start))
			acp, err := session.Open()
			require.NoError(test, err)
			got := make([]byte, len(want))
			_, err = io.ReadFull(acp, got)
			require.NoError(test, err)
			require.Equal(test, want, string(got))
		})
	}
}
