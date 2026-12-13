package privacy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	DefaultPasteGuardContainer = "im-xiaoming-pasteguard"
	containerStatusCacheTTL    = 3 * time.Second
)

// ContainerStatus describes the live Docker lifecycle state of the PasteGuard sidecar container.
type ContainerStatus struct {
	Managed       bool   `json:"managed"`
	ContainerName string `json:"containerName"`
	Exists        bool   `json:"exists"`
	Running       bool   `json:"running"`
	State         string `json:"state"`
	RestartPolicy string `json:"restartPolicy,omitempty"`
	MemoryUsage   string `json:"memoryUsage,omitempty"`
	Error         string `json:"error,omitempty"`
}

type cmdRunnerFunc func(ctx context.Context, name string, args ...string) (string, error)

// ContainerController manages starting, stopping, and disabling auto-restart for the
// local PasteGuard Docker container when admins toggle the global privacy engine.
type ContainerController struct {
	name      string
	runScript string
	runCmd    cmdRunnerFunc

	mu         sync.Mutex
	cachedAt   time.Time
	cachedStat ContainerStatus
}

func NewContainerController(containerName, runScript string) *ContainerController {
	name := strings.TrimSpace(containerName)
	if name == "" {
		name = DefaultPasteGuardContainer
	}
	return &ContainerController{
		name:      name,
		runScript: strings.TrimSpace(runScript),
		runCmd:    defaultRunCmd,
	}
}

func defaultRunCmd(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (c *ContainerController) invalidateCache() {
	c.mu.Lock()
	c.cachedAt = time.Time{}
	c.mu.Unlock()
}

// Status returns the live Docker state of the managed container (briefly cached).
func (c *ContainerController) Status(ctx context.Context) ContainerStatus {
	if c == nil {
		return ContainerStatus{
			Managed:       false,
			ContainerName: DefaultPasteGuardContainer,
			State:         "unmanaged",
		}
	}

	c.mu.Lock()
	if !c.cachedAt.IsZero() && time.Since(c.cachedAt) < containerStatusCacheTTL {
		st := c.cachedStat
		c.mu.Unlock()
		return st
	}
	c.mu.Unlock()

	st := c.probe(ctx)
	c.mu.Lock()
	c.cachedAt = time.Now()
	c.cachedStat = st
	c.mu.Unlock()
	return st
}

func (c *ContainerController) probe(ctx context.Context) ContainerStatus {
	st := ContainerStatus{
		Managed:       true,
		ContainerName: c.name,
		State:         "unknown",
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	out, err := c.runCmd(pCtx, "docker", "inspect", "--format", "{{.State.Status}}|{{.HostConfig.RestartPolicy.Name}}", c.name)
	if err != nil {
		low := strings.ToLower(out + " " + err.Error())
		if strings.Contains(low, "no such object") || strings.Contains(low, "no such container") {
			st.Exists = false
			st.State = "missing"
			return st
		}
		st.State = "unavailable"
		st.Error = compactErr(out, err)
		return st
	}

	st.Exists = true
	parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
	if len(parts) > 0 && parts[0] != "" {
		st.State = strings.TrimSpace(parts[0])
	}
	if len(parts) > 1 {
		st.RestartPolicy = strings.TrimSpace(parts[1])
	}
	st.Running = st.State == "running"

	if st.Running {
		statCtx, statCancel := context.WithTimeout(ctx, 3*time.Second)
		defer statCancel()
		if memOut, statErr := c.runCmd(statCtx, "docker", "stats", "--no-stream", "--format", "{{.MemUsage}}", c.name); statErr == nil && memOut != "" {
			// Format is typically "1.541GiB / 2.734GiB"; take current usage before "/".
			if idx := strings.Index(memOut, "/"); idx > 0 {
				st.MemoryUsage = strings.TrimSpace(memOut[:idx])
			} else {
				st.MemoryUsage = strings.TrimSpace(memOut)
			}
		}
	}
	return st
}

// StopAndDisable stops the PasteGuard container and clears its Docker restart policy
// so host reboots or daemon restarts will not silently bring it back.
func (c *ContainerController) StopAndDisable(ctx context.Context) (ContainerStatus, error) {
	if c == nil {
		return ContainerStatus{Managed: false, ContainerName: DefaultPasteGuardContainer, State: "unmanaged"}, nil
	}
	c.invalidateCache()
	cur := c.probe(ctx)
	if !cur.Exists {
		if cur.State == "unavailable" {
			return cur, fmt.Errorf("docker unavailable: %s", cur.Error)
		}
		return cur, nil
	}

	opCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var firstErr error
	if cur.RestartPolicy != "no" && cur.RestartPolicy != "" {
		if out, err := c.runCmd(opCtx, "docker", "update", "--restart=no", c.name); err != nil {
			firstErr = fmt.Errorf("docker update --restart=no: %s", compactErr(out, err))
		}
	}
	if cur.Running {
		if out, err := c.runCmd(opCtx, "docker", "stop", "-t", "5", c.name); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("docker stop: %s", compactErr(out, err))
		}
	}

	c.invalidateCache()
	return c.Status(ctx), firstErr
}

// EnableAndStart restores the container's restart policy and starts it so PasteGuard
// becomes ready again when an admin re-enables the global privacy engine.
func (c *ContainerController) EnableAndStart(ctx context.Context) (ContainerStatus, error) {
	if c == nil {
		return ContainerStatus{Managed: false, ContainerName: DefaultPasteGuardContainer, State: "unmanaged"}, nil
	}
	c.invalidateCache()
	cur := c.probe(ctx)
	if cur.State == "unavailable" {
		return cur, fmt.Errorf("docker unavailable: %s", cur.Error)
	}

	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if !cur.Exists {
		if c.runScript != "" {
			if st, err := os.Stat(c.runScript); err == nil && !st.IsDir() {
				if out, err := c.runCmd(opCtx, "bash", c.runScript); err != nil {
					c.invalidateCache()
					return c.Status(ctx), fmt.Errorf("run-container.sh: %s", compactErr(out, err))
				}
				c.invalidateCache()
				return c.Status(ctx), nil
			}
		}
		return cur, fmt.Errorf("container %s not found", c.name)
	}

	var firstErr error
	if cur.RestartPolicy != "unless-stopped" {
		if out, err := c.runCmd(opCtx, "docker", "update", "--restart=unless-stopped", c.name); err != nil {
			firstErr = fmt.Errorf("docker update --restart=unless-stopped: %s", compactErr(out, err))
		}
	}
	if !cur.Running {
		if out, err := c.runCmd(opCtx, "docker", "start", c.name); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("docker start: %s", compactErr(out, err))
		}
	}

	c.invalidateCache()
	return c.Status(ctx), firstErr
}

func compactErr(out string, err error) string {
	s := strings.TrimSpace(out)
	if s == "" && err != nil {
		s = err.Error()
	}
	if idx := strings.IndexByte(s, '\n'); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if len(s) > 180 {
		s = s[:180]
	}
	return s
}
