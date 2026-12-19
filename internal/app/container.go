package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/pricing"
	"im-xiaoming/internal/adapter/quota"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/privacyexec"
	"im-xiaoming/internal/kernel/privacyfs"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
	"im-xiaoming/internal/transport"
)

// Container is the single composition root for im 小明.
type Container struct {
	Config      config.Config
	Control     *store.ControlStore
	Journal     *journal.Engine
	Proj        *projection.Engine
	Sandbox     *sandbox.Engine
	Privacy     *privacy.Guard
	PrivacyExec *privacyexec.Broker
	Workspace   *workspace.Manager
	Policy      *policy.Gate
	ACP         *acp.Adapter
	Pricing     *pricing.Syncer
	Quota       *quota.Reader
	Actor       *actor.Runtime
	Workbench   *workbench.Service
	Scheduler   *scheduler.Service
	Auth        *transport.AuthService
	Server      *transport.Server

	reaperStop     chan struct{}
	stopIndexer    func()
	reaperDone     chan struct{}
	reaperStopOnce sync.Once
}

func Build(cfg config.Config) (*Container, error) {
	cfg.ResolveDerived()

	var cleanups []func()
	built := false
	addCleanup := func(fn func()) {
		cleanups = append(cleanups, fn)
	}
	defer func() {
		if built {
			return
		}
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	ctrl, err := store.NewControlStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	addCleanup(func() { _ = ctrl.Close() })

	privacyEnabled := cfg.PrivacyEnabled
	if cfg.StudioAgentBin != "" && os.Getenv("IM_XIAOMING_PRIVACY_ENABLED") == "" {
		privacyEnabled = false
	}

	// Hydrate persisted admin system settings (taking precedence over env defaults).
	if saved, err := ctrl.ListSystemSettings(); err == nil && len(saved) > 0 {
		if raw, ok := saved[store.SettingPrivacyEnabled]; ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
				privacyEnabled = b
			}
		}
		if raw, ok := saved[store.SettingPrivacyFailClosed]; ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
				cfg.PrivacyFailClosed = b
			}
		}
		if raw, ok := saved[store.SettingPrivacyFUSENER]; ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
				cfg.PrivacyFUSENER = b
			}
		}
		if raw, ok := saved[store.SettingACPIdleSec]; ok {
			if secs, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && secs >= 60 && secs <= 86400 {
				cfg.ACPIdleTTL = time.Duration(secs) * time.Second
			}
		}
		if raw, ok := saved[store.SettingThreadAutoArchiveDays]; ok {
			if days, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && days >= 0 && days <= 365 {
				cfg.ThreadAutoArchiveDays = days
			}
		}
		if raw, ok := saved[store.SettingNonAdminAuthPolicy]; ok {
			pol := strings.ToLower(strings.TrimSpace(raw))
			if pol == "isolated" || pol == "shared-ro" {
				cfg.NonAdminAuthPolicy = pol
			}
		}
	}
	cfg.PrivacyEnabled = privacyEnabled

	j := journal.NewEngine(cfg.DataDir)
	addCleanup(func() { _ = j.Close() })
	proj := projection.NewEngine(j)
	addCleanup(func() { proj.Close() })
	sb := sandbox.NewEngine(cfg.SandboxMode, cfg.AllowUnsandboxedNonAdmin)
	gate := policy.NewGate(proj)
	ws := workspace.NewManager(gate, sb)
	acpAdapter := acp.NewAdapter(gate, sb, cfg.ACPIdleTTL)
	acpAdapter.SetControlStore(ctrl)
	addCleanup(func() { acpAdapter.CloseAll() })
	acpAdapter.SetNonAdminAuthPolicy(cfg.NonAdminAuthPolicy)
	privacyMountRoot := filepath.Join(cfg.DataDir, "runtime", "privacyfs")
	privacyfs.CleanupStaleMounts(privacyMountRoot)
	privacyGuard := privacy.NewGuard(privacy.Config{
		Enabled:    privacyEnabled,
		Endpoint:   cfg.PrivacyEndpoint,
		VaultDir:   filepath.Join(cfg.DataDir, "privacy-vaults"),
		FailClosed: cfg.PrivacyFailClosed,
	})
	acpAdapter.SetPrivacyGuard(privacyGuard, privacyMountRoot)
	acpAdapter.SetPrivacyFUSENER(cfg.PrivacyFUSENER)
	// Native MCP also serves sessions without privacy masking.
	execBroker, brkErr := privacyexec.NewBroker(filepath.Join(cfg.DataDir, "runtime", "privacy-exec.sock"), privacyGuard, sb)
	if brkErr == nil {
		addCleanup(func() { execBroker.Close() })
		acpAdapter.SetPrivacyExecBroker(execBroker)
	} else {
		slog.Warn("failed to initialize privacy-exec broker", "err", brkErr, "failClosed", cfg.PrivacyFailClosed)
		if privacyEnabled && cfg.PrivacyFailClosed {
			return nil, fmt.Errorf("init privacy-exec broker (fail-closed): %w", brkErr)
		}
	}
	var containerCtrl *privacy.ContainerController
	if cfg.StudioAgentBin == "" && !strings.EqualFold(strings.TrimSpace(os.Getenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE")), "false") {
		containerName := strings.TrimSpace(os.Getenv("IM_XIAOMING_PRIVACY_CONTAINER"))
		runScript := filepath.Join(cfg.DataDir, "pasteguard", "run-container.sh")
		containerCtrl = privacy.NewContainerController(containerName, runScript)
	}
	pricingSync := pricing.NewSyncer(ctrl)
	addCleanup(func() { pricingSync.Close() })
	quotaReader := quota.NewReader()
	rt := actor.NewRuntime(j, proj, ws, gate, ctrl, acpAdapter)
	addCleanup(func() { rt.Close() })
	schedSvc := scheduler.NewService(cfg.DataDir, ctrl, j, proj, rt, ws, gate, sb)
	addCleanup(func() { schedSvc.Close() })
	wb := workbench.NewService(cfg, ctrl, j, proj, ws, gate, rt, pricingSync)
	addCleanup(func() { wb.CloseAutoArchive() })
	wb.SetPrivacyGuard(privacyGuard)
	wb.SetSystemController(acpAdapter, containerCtrl, sb)
	wb.SetScheduler(schedSvc)
	acpAdapter.SetNativeService(wb)
	auth := transport.NewAuthService(cfg, ctrl)

	adminUser, err := auth.EnsureBootstrapAdmin()
	if err != nil {
		return nil, fmt.Errorf("bootstrap admin: %w", err)
	}

	if containerCtrl != nil && !privacyEnabled {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := containerCtrl.StopAndDisable(ctx); err != nil {
				slog.Warn("reconcile stopped pasteguard container on boot failed", "err", err)
			}
		}()
	}

	// Hydrate persisted per-user privacy toggles into privacyGuard.
	users, err := ctrl.ListUsers()
	if err != nil {
		return nil, fmt.Errorf("load tenant settings: %w", err)
	}
	for _, user := range users {
		privacyGuard.SetUserEnabled(user.ID, user.PrivacyEnabled)
	}

	// Production seeds ONLY real verified host ACP agents; studio-agent is only seeded in tests.
	acp.SeedAgents(ctrl, cfg.StudioAgentBin, cfg.ManagedCodexAccountsDir)
	if err := acpAdapter.RegisterIsolated(filepath.Join(cfg.DataDir, "isolated-agents.json")); err != nil {
		slog.Error("isolated profiles unavailable", "err", err)
	}
	rt.SetPatchDir(filepath.Join(cfg.DataDir, "private-patches"))
	if err := rt.RecoverGuestWrites(); err != nil {
		rt.Close()
		return nil, fmt.Errorf("recover isolated writes: %w", err)
	}
	acp.SeedRelayProfilesFromAgents(ctrl)
	if cfg.StudioAgentBin == "" {
		acp.SeedDefaultMCPServers(ctrl)
	}

	// In production mode, seed built-in model pricing and auto-refresh from llmapiprices.xyz every 6h.
	if cfg.StudioAgentBin == "" {
		pricingSync.Start()
	}

	// Start periodic auto-archiving for inactive chat threads (default > 15 days).
	wb.StartAutoArchive(workbench.DefaultThreadAutoArchiveInterval)

	if seq, err := j.LatestSeq(adminUser.ID); err == nil && seq == 0 {
		firstWSID := "ws-default"

		_ = os.MkdirAll(adminUser.WorkspaceRoot, 0o755)
		_, _ = j.AppendForUser(adminUser.ID, journal.EventWorkspaceRegistered, firstWSID, "", "", "system", map[string]string{
			"id": firstWSID, "name": "个人工作区", "path": adminUser.WorkspaceRoot,
		})

		// Optionally auto-mount projects under AdminProjectsDir when explicitly configured.
		if cfg.StudioAgentBin == "" {
			if realProjectsDir := strings.TrimSpace(cfg.AdminProjectsDir); realProjectsDir != "" {
				if entries, err := os.ReadDir(realProjectsDir); err == nil {
					for _, e := range entries {
						if !e.IsDir() || e.Name() == "_archives" || strings.HasPrefix(e.Name(), ".") {
							continue
						}
						full := filepath.Join(realProjectsDir, e.Name())
						wsID := "ws-" + e.Name()
						_, _ = j.AppendForUser(adminUser.ID, journal.EventWorkspaceRegistered, wsID, "", "", "system", map[string]string{
							"id": wsID, "name": e.Name(), "path": full,
						})
						if firstWSID == "ws-default" {
							firstWSID = wsID
						}
					}
				}
			}
		}

		defaultAgent := ""
		if cfg.StudioAgentBin != "" {
			defaultAgent = "studio-pilot"
		} else if agents, err := ctrl.ListAgents(); err == nil && len(agents) > 0 {
			for _, pid := range []string{"antigravity", "codex", "kimi", "pi"} {
				for _, a := range agents {
					if a.ID == pid && a.Enabled {
						defaultAgent = a.ID
						break
					}
				}
				if defaultAgent != "" {
					break
				}
			}
			if defaultAgent == "" {
				defaultAgent = agents[0].ID
			}
		}

		_, _ = j.AppendForUser(adminUser.ID, journal.EventThreadCreated, firstWSID, "thread-welcome", "", "system", projection.ThreadView{
			ID:                "thread-welcome",
			PermissionProfile: sandbox.Automatic,
			WorkspaceID:       firstWSID,
			Title:             "新对话",
			Kind:              "direct",
			AgentID:           defaultAgent,
			ThinkingEffort:    "high",
			Queue:             []projection.QueueItem{},
		})
	}

	agentAuth := acp.NewAgentAuth(acpAdapter, cfg.ManagedCodexAccountsDir, cfg.DataDir, quotaReader.Invalidate)
	agentAuth.SetControlStore(ctrl)
	wb.SetAgentAuthInspector(agentAuth)
	wb.SetQuotaInvalidator(quotaReader.Invalidate)
	srv := transport.NewServer(cfg, auth, ctrl, j, proj, ws, gate, sb, privacyGuard, rt, wb, pricingSync, quotaReader)
	srv.SetAgentAuth(agentAuth)
	srv.SetScheduler(schedSvc)
	for _, user := range users {
		if user.Disabled {
			continue
		}
		if _, err := rt.ResumeQueuedThreads(auth.TenantContext(user)); err != nil {
			slog.Error("resume queued messages", "userID", user.ID, "err", err)
		}
	}
	schedSvc.Start(scheduler.DefaultTickInterval)
	reaperStop := make(chan struct{})
	reaperDone := make(chan struct{})
	startIdleReaper(reaperStop, reaperDone, ctrl, acpAdapter, j, cfg.ACPIdleTTL, cfg.JournalIdleTTL)

	built = true
	return &Container{
		Config:      cfg,
		Control:     ctrl,
		Journal:     j,
		Proj:        proj,
		Sandbox:     sb,
		Privacy:     privacyGuard,
		PrivacyExec: execBroker,
		Workspace:   ws,
		Policy:      gate,
		ACP:         acpAdapter,
		Pricing:     pricingSync,
		Quota:       quotaReader,
		Actor:       rt,
		Workbench:   wb,
		Scheduler:   schedSvc,
		Auth:        auth,
		Server:      srv,
		reaperStop:  reaperStop,
		stopIndexer: srv.StartSearchIndexer(),
		reaperDone:  reaperDone,
	}, nil
}

func startIdleReaper(stopCh <-chan struct{}, doneCh chan<- struct{}, ctrl *store.ControlStore, acpAdapter *acp.Adapter, j *journal.Engine, acpTTL, journalTTL time.Duration) {
	interval := 30 * time.Second
	for _, ttl := range []time.Duration{acpTTL, journalTTL} {
		if ttl > 0 && ttl/2 < interval {
			interval = ttl / 2
		}
	}
	if interval < 15*time.Second {
		interval = 15 * time.Second
	}
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if ctrl != nil {
					_ = ctrl.PurgeExpiredTokens()
				}
				if acpAdapter != nil {
					if curTTL := acpAdapter.IdleTTL(); curTTL > 0 {
						acpAdapter.EvictIdle(curTTL)
					}
				}
				if j != nil && journalTTL > 0 {
					j.EvictIdle(journalTTL)
				}
			}
		}
	}()
}

func (c *Container) Handler() http.Handler {
	return c.Server
}

func (c *Container) Close() {
	if c.stopIndexer != nil {
		c.stopIndexer()
	}
	if c.reaperStop != nil {
		c.reaperStopOnce.Do(func() {
			close(c.reaperStop)
			if c.reaperDone != nil {
				<-c.reaperDone
			}
		})
	}
	if c.Scheduler != nil {
		c.Scheduler.Close()
	}
	if c.Workbench != nil {
		c.Workbench.CloseAutoArchive()
	}
	if c.Pricing != nil {
		c.Pricing.Close()
	}
	if c.Actor != nil {
		actorDone := make(chan struct{})
		go func() {
			defer close(actorDone)
			c.Actor.Close()
		}()
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-actorDone:
			timer.Stop()
			if c.ACP != nil {
				c.ACP.CloseAll()
			}
		case <-timer.C:
			// Tear down pooled ACP subprocesses/pipes to unblock turns stuck in RPC or
			// permission callbacks that did not exit on context cancellation alone.
			if c.ACP != nil {
				c.ACP.CloseAll()
			}
			waitTimer := time.NewTimer(5 * time.Second)
			select {
			case <-actorDone:
				waitTimer.Stop()
			case <-waitTimer.C:
				slog.Warn("actor runtime did not finish draining before shutdown deadline")
			}
			if c.ACP != nil {
				c.ACP.CloseAll()
			}
		}
	} else if c.ACP != nil {
		c.ACP.CloseAll()
	}
	if c.PrivacyExec != nil {
		c.PrivacyExec.Close()
	}
	if c.Proj != nil {
		c.Proj.Close()
	}
	if c.Journal != nil {
		_ = c.Journal.Close()
	}
	if c.Control != nil {
		_ = c.Control.Close()
	}
}
