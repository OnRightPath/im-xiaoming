package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
)

func TestParseServeConfig_DataDirDerivesSeparateWorkspacesUnlessEnvExplicit(t *testing.T) {
	t.Setenv("IM_XIAOMING_DATA_DIR", "")
	t.Setenv("IM_XIAOMING_WORKSPACES", "")
	t.Setenv("IM_XIAOMING_PRIVACY_ENABLED", "false")
	t.Setenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE", "false")

	base := t.TempDir()
	dirA := filepath.Join(base, "install-a")
	dirB := filepath.Join(base, "install-b")

	cfgA, err := parseServeConfig([]string{"--data-dir", dirA, "--studio-agent", "/bin/true"})
	require.NoError(t, err)
	cfgB, err := parseServeConfig([]string{"--data-dir", dirB, "--studio-agent", "/bin/true"})
	require.NoError(t, err)

	require.Equal(t, filepath.Join(dirA, "workspaces"), cfgA.WorkspaceBaseDir)
	require.Equal(t, filepath.Join(dirB, "workspaces"), cfgB.WorkspaceBaseDir)

	cfgA.BootstrapPass = "secret123"
	cfgB.BootstrapPass = "secret123"

	cA, err := app.Build(cfgA)
	require.NoError(t, err)
	defer cA.Close()

	cB, err := app.Build(cfgB)
	require.NoError(t, err)
	defer cB.Close()

	adminA, err := cA.Control.GetUserByUsername(cfgA.BootstrapAdmin)
	require.NoError(t, err)
	adminB, err := cB.Control.GetUserByUsername(cfgB.BootstrapAdmin)
	require.NoError(t, err)

	require.NotEqual(t, adminA.WorkspaceRoot, adminB.WorkspaceRoot)
	require.Equal(t, filepath.Join(dirA, "workspaces", cfgA.BootstrapAdmin), adminA.WorkspaceRoot)
	require.Equal(t, filepath.Join(dirB, "workspaces", cfgB.BootstrapAdmin), adminB.WorkspaceRoot)

	// Explicitly configured IM_XIAOMING_WORKSPACES must be preserved even when --data-dir is set.
	explicitWS := filepath.Join(base, "explicit-shared-ws")
	t.Setenv("IM_XIAOMING_WORKSPACES", explicitWS)
	cfgExplicit, err := parseServeConfig([]string{"--data-dir", filepath.Join(base, "install-c")})
	require.NoError(t, err)
	require.Equal(t, explicitWS, cfgExplicit.WorkspaceBaseDir)
}

func TestServeWithGracefulShutdown_WaitsForInFlightHandlerBeforeClosingContainer(t *testing.T) {
	t.Setenv("IM_XIAOMING_PRIVACY_ENABLED", "false")
	t.Setenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE", "false")

	dir := t.TempDir()
	cfg, err := parseServeConfig([]string{"--data-dir", dir, "--studio-agent", "/bin/true"})
	require.NoError(t, err)
	cfg.BootstrapPass = "secret123"

	c, err := app.Build(cfg)
	require.NoError(t, err)

	handlerEntered := make(chan struct{})
	releaseHandler := make(chan struct{})
	var containerClosed atomic.Bool
	var handlerSawClosed atomic.Bool
	var handlerQueryErr atomic.Value

	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		close(handlerEntered)
		<-releaseHandler
		if containerClosed.Load() {
			handlerSawClosed.Store(true)
		}
		// Control store and journal must remain usable until the handler finishes.
		if _, err := c.Control.CountUsers(); err != nil {
			handlerQueryErr.Store(err.Error())
		}
		if _, err := c.Journal.LatestSeq(1); err != nil {
			handlerQueryErr.Store(err.Error())
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	httpSrv := &http.Server{Handler: mux}

	stop := make(chan os.Signal, 1)
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- serveWithGracefulShutdown(
			func() error { return httpSrv.Serve(ln) },
			httpSrv,
			stop,
			3*time.Second,
			func() {
				containerClosed.Store(true)
				c.Close()
			},
		)
	}()

	reqDone := make(chan *http.Response, 1)
	reqErr := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			reqErr <- err
			return
		}
		reqDone <- resp
	}()

	<-handlerEntered

	// Trigger shutdown while handler is still in flight.
	stop <- syscall.SIGTERM

	// Give httpSrv.Shutdown time to stop accepting and return ErrServerClosed from Serve().
	time.Sleep(100 * time.Millisecond)
	require.False(t, containerClosed.Load(), "container must NOT close while HTTP handler is still executing")

	close(releaseHandler)

	select {
	case err := <-reqErr:
		t.Fatalf("http request failed during graceful shutdown: %v", err)
	case resp := <-reqDone:
		require.Equal(t, http.StatusOK, resp.StatusCode)
		_ = resp.Body.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTP request")
	}

	select {
	case err := <-serveErrCh:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for serveWithGracefulShutdown to finish")
	}

	require.True(t, containerClosed.Load(), "container must be closed after Shutdown completes")
	require.False(t, handlerSawClosed.Load(), "handler must not observe closed container")
	require.Nil(t, handlerQueryErr.Load(), "control store and journal must stay open during handler drain")
}
