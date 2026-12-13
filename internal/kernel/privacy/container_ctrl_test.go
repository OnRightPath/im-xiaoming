package privacy

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestContainerController_StopAndEnableLifecycle(t *testing.T) {
	running := true
	restart := "unless-stopped"
	var cmds []string

	ctrl := NewContainerController("im-xiaoming-pasteguard", "")
	ctrl.runCmd = func(_ context.Context, name string, args ...string) (string, error) {
		full := name + " " + strings.Join(args, " ")
		cmds = append(cmds, full)
		if len(args) >= 1 && args[0] == "inspect" {
			state := "exited"
			if running {
				state = "running"
			}
			return state + "|" + restart, nil
		}
		if len(args) >= 1 && args[0] == "stats" {
			return "1.54GiB / 2.73GiB", nil
		}
		if len(args) >= 2 && args[0] == "update" {
			if strings.HasPrefix(args[1], "--restart=") {
				restart = strings.TrimPrefix(args[1], "--restart=")
			}
			return "im-xiaoming-pasteguard", nil
		}
		if len(args) >= 1 && args[0] == "stop" {
			running = false
			return "im-xiaoming-pasteguard", nil
		}
		if len(args) >= 1 && args[0] == "start" {
			running = true
			return "im-xiaoming-pasteguard", nil
		}
		return "", errors.New("unexpected command: " + full)
	}

	st := ctrl.Status(context.Background())
	if !st.Managed || !st.Exists || !st.Running || st.RestartPolicy != "unless-stopped" || st.MemoryUsage != "1.54GiB" {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	stopped, err := ctrl.StopAndDisable(context.Background())
	if err != nil {
		t.Fatalf("StopAndDisable failed: %v", err)
	}
	if stopped.Running || stopped.RestartPolicy != "no" || stopped.State != "exited" {
		t.Fatalf("expected stopped container with restart=no, got %+v", stopped)
	}

	started, err := ctrl.EnableAndStart(context.Background())
	if err != nil {
		t.Fatalf("EnableAndStart failed: %v", err)
	}
	if !started.Running || started.RestartPolicy != "unless-stopped" || started.State != "running" {
		t.Fatalf("expected running container with restart=unless-stopped, got %+v", started)
	}

	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"docker update --restart=no im-xiaoming-pasteguard",
		"docker stop -t 5 im-xiaoming-pasteguard",
		"docker update --restart=unless-stopped im-xiaoming-pasteguard",
		"docker start im-xiaoming-pasteguard",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in history:\n%s", want, joined)
		}
	}
}

func TestContainerController_MissingContainerStopIsNoop(t *testing.T) {
	ctrl := NewContainerController("im-xiaoming-pasteguard", "")
	ctrl.runCmd = func(_ context.Context, _ string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "inspect" {
			return "Error: No such object: im-xiaoming-pasteguard", errors.New("exit status 1")
		}
		return "", errors.New("should not run other commands")
	}

	st, err := ctrl.StopAndDisable(context.Background())
	if err != nil {
		t.Fatalf("expected nil error for missing container stop, got %v", err)
	}
	if st.Exists || st.State != "missing" {
		t.Fatalf("unexpected status: %+v", st)
	}
}
