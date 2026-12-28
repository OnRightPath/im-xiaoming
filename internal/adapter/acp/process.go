package acp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func (a *Adapter) spawnConn(ctx context.Context, req actor.RunRequest) (*connClient, error) {
	if _, err := req.Tenant.ResolveWorkspacePath(req.CWD); err != nil {
		return nil, err
	}
	policy := a.NonAdminAuthPolicy()
	if _, err := a.syncSharedAuth(ctx, req.Tenant, req.Agent, policy); err != nil {
		return nil, err
	}
	return a.spawnPrepared(ctx, req, policy)
}

func isNoHostToolsProfile(p actor.Profile) bool {
	return p == actor.ProfileTitle || p == actor.ProfileBtw || p == actor.ProfileSummary
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func effectiveOwnerUserID(req actor.RunRequest) int64 {
	if req.OwnerUserID > 0 {
		return req.OwnerUserID
	}
	if req.Tenant != nil {
		return req.Tenant.UserID
	}
	return 0
}

func poolOwnerUserID(actorID, ownerID int64) int64 {
	if ownerID > 0 && ownerID != actorID {
		return ownerID
	}
	return 0
}

func (a *Adapter) spawnPrepared(ctx context.Context, req actor.RunRequest, authPolicy string) (*connClient, error) {
	// Validate the working directory before directory creation and credential preparation.
	cwd, err := req.Tenant.ResolveWorkspacePath(req.CWD)
	if err != nil {
		return nil, err
	}
	if req.Agent.IsIsolated() {
		return a.spawnIsolated(ctx, req)
	}
	if !(req.Tenant.ScopedWorkspaceReadOnly && dirExists(cwd)) {
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			return nil, fmt.Errorf("prepare ACP workspace: %w", err)
		}
	}

	extraEnv := map[string]string{}
	for k, v := range req.Agent.Env {
		extraEnv[k] = v
	}
	if req.Agent.RelayID != "" {
		if err := a.injectClaudeRelay(req, extraEnv); err != nil {
			return nil, err
		}
	} else {
		for k, v := range a.agentAuth.extraSecrets(req.Tenant, req.Agent) {
			extraEnv[k] = v
		}
	}

	// Inject Codex environment cleanly while preserving strict non-admin isolation.
	if isCodexAgent(req.Agent) {
		injectCodexEnv(req.Tenant, extraEnv, authPolicy)
	}

	sharedEnv(req.Tenant, req.Agent, authPolicy, extraEnv)
	cmdBin := req.Agent.Command
	cmdArgs := req.Agent.Args
	cmdDir := cwd
	cmdEnv := req.Tenant.SubprocessEnv(extraEnv)

	nativeEnabled := req.Profile == actor.ProfileChat && a.NativeAvailable() && !isProbe(req)
	sandboxed := false
	if a.sandbox != nil {
		mounts := buildAgentSandboxMounts(req.Tenant, req.Agent, authPolicy)
		if nativeEnabled && !req.Tenant.IsAdmin() {
			if sock := a.nativeBroker.SocketPath(); sock != "" {
				mounts = append(mounts, sandbox.MountSpec{Src: sock, Dst: sock, ReadOnly: false})
			}
			if selfBin, err := os.Executable(); err == nil && selfBin != "" {
				if realSelf, err := filepath.EvalSymlinks(selfBin); err == nil && realSelf != "" {
					mounts = append(mounts, sandbox.MountSpec{Src: realSelf, Dst: realSelf, ReadOnly: true})
				}
				mounts = append(mounts, sandbox.MountSpec{Src: selfBin, Dst: selfBin, ReadOnly: true})
			}
		}
		spec, err := a.sandbox.WrapCommandWithMounts(req.Tenant, cwd, cmdBin, cmdArgs, extraEnv, mounts)
		if err != nil {
			return nil, err
		}
		sandboxed = spec.Sandboxed
		cmdBin = spec.Binary
		cmdArgs = spec.Args
		cmdDir = spec.Dir
		cmdEnv = spec.Env
	}
	cmd := exec.Command(cmdBin, cmdArgs...)
	cmd.Dir = cmdDir
	cmd.Env = cmdEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}
	stderrBuf := newTailBuffer(maxACPStderrBytes)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	// A local relay client receives a long-lived key. Its raw diagnostic
	// output is not suitable for the admin API or the event journal.
	if req.Agent.RelayID == "" {
		cmd.Stderr = stderrBuf
	}

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start acp %s: %w", req.Agent.ID, err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	c := &connClient{
		adapter:     a,
		tc:          req.Tenant,
		ownerUserID: effectiveOwnerUserID(req),
		agent:       req.Agent,
		threadID:    req.ThreadID,
		noHostTools: isNoHostToolsProfile(req.Profile),
		cwd:         cwd,
		cmd:       cmd,
		stdin:     stdinW,
		stdout:    stdoutR,
		stderrBuf: stderrBuf,
		waitDone:  make(chan struct{}),

		terminals: make(map[string]*acpTerm),
		meta:      &actor.AgentMeta{AgentID: req.Agent.ID},
	}
	c.sandboxed = sandboxed
	c.alive.Store(true)
	c.touch()
	c.rpc = sdk.NewClientSideConnection(sessionCallbacks{c}, stdinW, stdoutR)

	// Single wait owner for the ACP subprocess: reaps process, cancels any pending
	// SIGKILL escalation timer, and closes pipe ends once the SDK reader finishes.
	go func() {
		waitErr := cmd.Wait()
		c.procMu.Lock()
		c.reaped = true
		c.waitErr = waitErr
		if c.killTimer != nil {
			c.killTimer.Stop()
			c.killTimer = nil
		}
		c.procMu.Unlock()
		c.alive.Store(false)
		close(c.waitDone)
		if c.rpc != nil {
			<-c.rpc.Done()
		}
		c.closePipes()
	}()

	if !c.hostToolsEnabled() {
		return c.initialize(ctx, req, sdk.ClientCapabilities{})
	}
	return c.initialize(ctx, req, sdk.ClientCapabilities{Fs: sdk.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true}, Plan: &sdk.PlanCapabilities{}, Terminal: true})
}
func (c *connClient) initialize(ctx context.Context, req actor.RunRequest, caps sdk.ClientCapabilities) (*connClient, error) {
	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stopInitWatch := c.watchCancel(initCtx, c.adapter.cancelGrace(), func() { c.close() })
	var clientInfo *sdk.Implementation
	if c.guest == nil {
		clientInfo = &sdk.Implementation{Name: "im-xiaoming", Version: config.Version}
	}
	initResp, err := c.rpc.Initialize(initCtx, sdk.InitializeRequest{
		ProtocolVersion:    sdk.ProtocolVersionNumber,
		ClientCapabilities: caps,
		ClientInfo:         clientInfo,
	})
	stopInitWatch()
	if err != nil {
		c.close()
		return nil, fmt.Errorf("acp init %s: %w (%s)", req.Agent.ID, err, strings.TrimSpace(c.stderrBuf.String()))
	}
	c.supportsClose = initResp.AgentCapabilities.SessionCapabilities.Close != nil
	c.supportsLoad = c.guest == nil && initResp.AgentCapabilities.LoadSession
	c.mcpCapHTTP = initResp.AgentCapabilities.McpCapabilities.Http
	c.mcpCapSSE = initResp.AgentCapabilities.McpCapabilities.Sse
	c.protocolVersion = int(initResp.ProtocolVersion)
	if initResp.AgentInfo != nil {
		c.agentInfoName = initResp.AgentInfo.Name
		c.agentInfoVersion = initResp.AgentInfo.Version
	}
	c.advertisedAuthMethods = initResp.AuthMethods

	// Antigravity needs its selected account source before session/new. Only
	// apply an agent method for the configured or existing personal login.
	if req.Agent.Backend == "antigravity" {
		method := req.Agent.Env["IM_XIAOMING_ACP_AUTH_METHOD"]
		if method == "" {
			method = "oauth-personal"
		}
		for _, candidate := range initResp.AuthMethods {
			if candidate.Agent != nil && candidate.Agent.Id == method {
				_, authErr := c.rpc.Authenticate(initCtx, sdk.AuthenticateRequest{MethodId: method})
				if authErr != nil && sharedProvider(req.Tenant, req.Agent, c.adapter.NonAdminAuthPolicy()) != nil {
					c.close()
					return nil, errSharedLogin
				}
				break
			}
		}
	}
	return c, nil
}

func (a *Adapter) injectClaudeRelay(req actor.RunRequest, env map[string]string) error {
	ag := req.Agent
	if !req.Tenant.IsAdmin() || !ag.AdminOnly || ag.Backend != "claude" || a.agentAuth == nil || a.agentAuth.agentHomesDir == "" || filepath.Base(ag.ID) != ag.ID || ag.ID == "." || ag.ID == ".." || ag.ID == "" {
		return tenant.ErrForbidden
	}
	relay, err := SavedRelay(a.controlStore(), "claude", ag.RelayID)
	if err != nil {
		return err
	}
	// Keep the local subscription and relay credentials in separate Claude configurations.
	dir := filepath.Join(a.agentAuth.agentHomesDir, ag.ID, "claude-relay")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	delete(env, "ANTHROPIC_AUTH_TOKEN")
	delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	env["CLAUDE_CONFIG_DIR"] = dir
	env["ANTHROPIC_BASE_URL"] = relay.BaseURL
	env["ANTHROPIC_API_KEY"] = relay.APIKey
	return nil
}

func injectCodexEnv(tc *tenant.Context, env map[string]string, authPolicy string) {
	home, _ := os.UserHomeDir()
	isAdmin := tc != nil && tc.IsAdmin()
	policy := normalizeAuthPolicy(authPolicy)

	if _, ok := env["CODEX_PATH"]; !ok {
		if cp := os.Getenv("CODEX_PATH"); cp != "" {
			env["CODEX_PATH"] = cp
		} else {
			env["CODEX_PATH"] = filepath.Join(home, ".local", "bin", "codex")
		}
	}

	var authDir string
	readIsolatedTenantAuth := false
	if isAdmin {
		codexHome := env["CODEX_HOME"]
		if codexHome == "" {
			codexHome = filepath.Join(home, ".codex")
			env["CODEX_HOME"] = codexHome
		}
		authDir = codexHome
	} else {
		hostCodex := env["CODEX_HOME"]
		delete(env, "CODEX_SQLITE_HOME")
		tenantCodex := nonAdminCodexHome(tc)
		safeTenantCodex := ""
		if tenantCodex != "" && tc != nil && tc.RuntimeRoot != "" {
			if resolved, err := tenant.ResolveInside(tc.RuntimeRoot, tenantCodex); err == nil {
				safeTenantCodex = resolved
				_ = os.MkdirAll(safeTenantCodex, 0o700)
				env["CODEX_HOME"] = safeTenantCodex
			} else {
				delete(env, "CODEX_HOME")
			}
		} else {
			delete(env, "CODEX_HOME")
		}
		if policy == AuthPolicySharedRO {
			if hostCodex == "" {
				hostCodex = filepath.Join(home, ".codex")
			}
			if !isManagedAccountPath(hostCodex) {
				authDir = hostCodex
			}
		} else {
			// Isolated mode: read ONLY the tenant's own CODEX_HOME/auth.json inside RuntimeRoot, never host secrets.
			authDir = safeTenantCodex
			readIsolatedTenantAuth = true
		}
	}

	if key := readCodexAuthKey(authDir, readIsolatedTenantAuth); key != "" {
		env["OPENAI_API_KEY"] = key
		env["CODEX_API_KEY"] = key
	}
}
