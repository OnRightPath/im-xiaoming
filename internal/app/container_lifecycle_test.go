package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/tenant"
)

func TestBuild_FailureCleansUpProjectionAndPrivacyBrokerWithoutLeaking(t *testing.T) {
	t.Setenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE", "false")
	t.Setenv("IM_XIAOMING_PRIVACY_ENABLED", "true")

	// Let baseline goroutines settle.
	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	baselineGoroutines := runtime.NumGoroutine()

	t.Run("bootstrap admin failure closes privacy broker socket and projection worker", func(t *testing.T) {
		for i := 0; i < 4; i++ {
			dir := t.TempDir()
			cfg := config.Default()
			cfg.DataDir = dir
			cfg.StudioAgentBin = "/bin/true"
			cfg.PrivacyEnabled = true
			cfg.PrivacyFailClosed = false
			// Exceeds bcrypt's 72-byte limit -> EnsureBootstrapAdmin fails AFTER broker & projection start.
			cfg.BootstrapPass = strings.Repeat("a", 80)

			c, err := app.Build(cfg)
			require.Error(t, err)
			require.Nil(t, c)

			sockPath := filepath.Join(dir, "runtime", "privacy-exec.sock")
			_, statErr := os.Stat(sockPath)
			require.True(t, os.IsNotExist(statErr), "privacy-exec socket must be cleaned up on Build failure")
		}
	})

	t.Run("fail-closed privacy broker failure closes projection worker", func(t *testing.T) {
		for i := 0; i < 4; i++ {
			dir := t.TempDir()
			// Create a regular file at <dataDir>/runtime so privacyexec.NewBroker fails to create runtime/privacy-exec.sock.
			require.NoError(t, os.WriteFile(filepath.Join(dir, "runtime"), []byte("blocker"), 0o644))

			cfg := config.Default()
			cfg.DataDir = dir
			cfg.StudioAgentBin = "/bin/true"
			cfg.PrivacyEnabled = true
			cfg.PrivacyFailClosed = true
			cfg.BootstrapPass = "valid-pass-123"

			c, err := app.Build(cfg)
			require.Error(t, err)
			require.ErrorContains(t, err, "privacy-exec broker")
			require.Nil(t, c)
		}
	})

	// Allow any transient runtime goroutines to exit and verify no steady leak from 8 failed builds.
	require.Eventually(t, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baselineGoroutines+3
	}, 2*time.Second, 30*time.Millisecond, "failed Build calls must not leak projection or broker goroutines")
}

func approvalFixture(t *testing.T) (*app.Container, *tenant.Context) {
	t.Helper()
	t.Setenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE", "false")

	studioBin := buildStudioAgent(t)
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.BootstrapPass = "secret123"
	cfg.StudioAgentBin = studioBin
	cfg.PrivacyEnabled = false

	c, err := app.Build(cfg)
	require.NoError(t, err)

	adminRec, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	tc := &tenant.Context{
		UserID:        adminRec.ID,
		Username:      adminRec.Username,
		DisplayName:   adminRec.DisplayName,
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: adminRec.WorkspaceRoot,
		SkillsRoot:    adminRec.SkillsRoot,
		AllowedAgents: []string{"*"},
		AllowedModels: []string{"*"},
	}

	st, err := c.Proj.StateFor(tc.UserID)
	require.NoError(t, err)
	welcome, ok := st.GetThread("thread-welcome")
	require.True(t, ok)
	require.Equal(t, "auto", welcome.PermissionProfile)
	return c, tc
}

func TestAgentSwitchPreservesApproval(t *testing.T) {
	c, tc := approvalFixture(t)
	defer c.Close()
	update := func(body string) {
		t.Helper()
		_, err := c.Workbench.Dispatch(t.Context(), tc, "thread.update", json.RawMessage(body))
		require.NoError(t, err)
	}
	state, err := c.Proj.StateFor(tc.UserID)
	require.NoError(t, err)
	update(`{"threadId":"thread-welcome","agentId":"second"}`)
	th, _ := state.GetThread("thread-welcome")
	require.Equal(t, "second", th.AgentID)
	require.Equal(t, "auto", th.PermissionProfile)
	update(`{"threadId":"thread-welcome","autoApprove":true}`)
	update(`{"threadId":"thread-welcome","agentId":"third"}`)
	th, _ = state.GetThread("thread-welcome")
	require.True(t, th.AutoApprove)
	update(`{"threadId":"thread-welcome","permissionProfile":"daily"}`)
	update(`{"threadId":"thread-welcome","agentId":"second"}`)
	th, _ = state.GetThread("thread-welcome")
	require.Equal(t, "daily", th.PermissionProfile)
}

func pendingTool(t *testing.T) (*app.Container, *tenant.Context) {
	t.Helper()
	c, tc := approvalFixture(t)
	var err error
	_, err = c.Workbench.Dispatch(t.Context(), tc, "thread.update", json.RawMessage(`{"threadId":"thread-welcome","permissionProfile":"strict"}`))
	require.NoError(t, err)

	// Send `/perm` so acp-studio-agent enters RequestPermission and blocks waiting for approval.
	_, err = c.Workbench.Dispatch(context.Background(), tc, "thread.send", json.RawMessage(`{
		"threadId": "thread-welcome",
		"content": "/perm shutdown test"
	}`))
	require.NoError(t, err)

	// Wait until the permission card is pending in projection.
	require.Eventually(t, func() bool {
		st, stErr := c.Proj.StateFor(tc.UserID)
		if stErr != nil {
			return false
		}
		turns, _ := st.ThreadTimeline("thread-welcome")
		for _, turn := range turns {
			for _, perm := range turn.Permissions {
				if perm.Status == "pending" {
					return true
				}
			}
		}
		return false
	}, 8*time.Second, 50*time.Millisecond, "expected active turn to reach pending permission state")

	return c, tc
}

func TestAutomaticApprovalResumesPendingTool(t *testing.T) {
	c, tc := pendingTool(t)
	defer c.Close()
	_, err := c.Workbench.Dispatch(t.Context(), tc, "thread.update", json.RawMessage(`{"threadId":"thread-welcome","permissionProfile":"auto"}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		st, err := c.Proj.StateFor(tc.UserID)
		if err != nil {
			return false
		}
		turns, _ := st.ThreadTimeline("thread-welcome")
		for _, turn := range turns {
			for _, perm := range turn.Permissions {
				if perm.Status == "approved" && perm.Decision == "allow_once" {
					return true
				}
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond)
}

func TestContainerClose_UnblocksActiveTurnWaitingOnPermission(t *testing.T) {
	c, _ := pendingTool(t)
	// Closing the container while the ACP turn is blocked on permission must NOT deadlock.
	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		c.Close()
	}()

	select {
	case <-closeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Container.Close() deadlocked while waiting for an active ACP turn")
	}
}
