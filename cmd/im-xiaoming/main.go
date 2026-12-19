package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/privacyexec"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "native-mcp":
			if err := privacyexec.RunNativeStdio(os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "privacy-mcp":
			runPrivacyMCP(os.Args[2:])
			return
		}
	}
	runServe(os.Args[1:])
}

func runPrivacyMCP(args []string) {
	fs := flag.NewFlagSet("privacy-mcp", flag.ExitOnError)
	sock := fs.String("socket", "", "Path to im-xiaoming privacy-exec Unix socket")
	token := fs.String("token", "", "Session bearer token (or IM_XIAOMING_PRIVACY_EXEC_TOKEN)")
	_ = fs.Parse(args)
	if err := privacyexec.RunMCPStdio(os.Stdin, os.Stdout, *sock, *token); err != nil {
		fmt.Fprintf(os.Stderr, "privacy-mcp error: %v\n", err)
		os.Exit(1)
	}
}

func parseServeConfig(args []string) (config.Config, error) {
	cfg := config.Default()
	fs := flag.NewFlagSet("im-xiaoming", flag.ContinueOnError)
	fs.StringVar(&cfg.Host, "host", cfg.Host, "Bind host")
	fs.IntVar(&cfg.Port, "port", cfg.Port, "Listen port")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Data directory")
	fs.StringVar(&cfg.WebDistDir, "web-dist", cfg.WebDistDir, "Optional external frontend dist directory")
	fs.StringVar(&cfg.StudioAgentBin, "studio-agent", cfg.StudioAgentBin, "Path to acp-studio-agent binary")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	cfg.ResolveDerived()
	return cfg, nil
}

func serveWithGracefulShutdown(
	serve func() error,
	httpSrv *http.Server,
	stop <-chan os.Signal,
	shutdownTimeout time.Duration,
	closeContainer func(),
) error {
	defer func() {
		if closeContainer != nil {
			closeContainer()
		}
	}()

	serveDone := make(chan struct{})
	shutdownDone := make(chan error, 1)
	shutdownStarted := make(chan struct{})

	go func() {
		select {
		case <-stop:
			close(shutdownStarted)
			slog.Info("shutting down im-xiaoming")
			ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()
			err := httpSrv.Shutdown(ctx)
			if err != nil {
				slog.Warn("http server shutdown did not complete cleanly; forcing close", "err", err)
				_ = httpSrv.Close()
			}
			shutdownDone <- err
		case <-serveDone:
			shutdownDone <- nil
		}
	}()

	serveErr := serve()
	close(serveDone)

	// Wait for httpSrv.Shutdown to drain active HTTP handlers BEFORE closing the container.
	shutdownErr := <-shutdownDone

	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	select {
	case <-shutdownStarted:
		return shutdownErr
	default:
		return nil
	}
}

func runServe(args []string) {
	cfg, err := parseServeConfig(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	c, err := app.Build(cfg)
	if err != nil {
		slog.Error("failed to initialize im-xiaoming", "err", err)
		os.Exit(1)
	}

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           c.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)

	slog.Info("im-xiaoming listening", "url", fmt.Sprintf("http://localhost:%d", cfg.Port), "dataDir", cfg.DataDir)
	if err := serveWithGracefulShutdown(httpSrv.ListenAndServe, httpSrv, stop, 5*time.Second, c.Close); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}
}
