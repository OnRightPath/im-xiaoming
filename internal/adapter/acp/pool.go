package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
)

var errSessionOwner = errors.New("ACP session belongs to another thread")

const (
	maxProcessAge = time.Hour
	// Some agents keep every session (and its MCP children) until process exit.
	maxSessionsPerProcess = 32
	probePrefix           = "\x00probe/"
)

func isProbe(req actor.RunRequest) bool { return strings.HasPrefix(req.ThreadID, probePrefix) }
func (c *connClient) expired() bool     { return !c.born.IsZero() && time.Since(c.born) >= maxProcessAge }

// A launch is valid only for this tenant, environment, credential revision
// and agent configuration. A thread owns an exclusive lease, not a process.
type launch struct {
	key                                    poolKey
	dir, policy, config, binding, revision string
	authEpoch, agentEpoch                  uint64
}

func (a *Adapter) prepareLaunch(ctx context.Context, req actor.RunRequest) (launch, error) {
	tc, ag := req.Tenant, req.Agent
	effOwner := effectiveOwnerUserID(req)
	l := launch{
		key:    poolKey{userID: tc.UserID, ownerUserID: poolOwnerUserID(tc.UserID, effOwner), threadID: req.ThreadID, agentID: ag.ID},
		policy: a.NonAdminAuthPolicy(),
	}
	var err error
	l.dir, err = tc.ResolveWorkspacePath(req.CWD)
	if err != nil {
		return l, err
	}
	if a.agentAuth != nil {
		l.binding = a.agentAuth.binding(tc, ag)
	}
	a.mu.Lock()
	l.agentEpoch = a.agentEpoch[ag.ID]
	l.authEpoch = a.authEpoch[l.binding]
	err = a.validateLaunchLocked(l)
	a.mu.Unlock()
	if err != nil {
		return l, err
	}
	l.revision, err = a.syncSharedAuth(ctx, tc, ag, l.policy)
	if err != nil {
		return l, err
	}
	l.config = strings.Join([]string{
		a.computeConnConfigHash(ag), l.policy, l.revision, tc.Role, tc.Username,
		tc.RuntimeRoot, tc.WorkspaceRoot, tc.SkillsRoot,
		tc.ScopedWorkspaceRoot, strconv.FormatBool(tc.ScopedWorkspaceReadOnly), strconv.FormatInt(effOwner, 10),
	}, "\x00")
	return l, nil
}

func (a *Adapter) validateLaunchLocked(l launch) error {
	if a.closed {
		return context.Canceled
	}
	if a.authChanging[l.binding] || a.authEpoch[l.binding] != l.authEpoch {
		return ErrAuthBusy
	}
	if a.agentEpoch[l.key.agentID] != l.agentEpoch {
		return errors.New("ACP configuration changed")
	}
	return nil
}

func (a *Adapter) acquireConn(ctx context.Context, req actor.RunRequest) (*connClient, error) {
	l, err := a.prepareLaunch(ctx, req)
	if err != nil {
		return nil, err
	}
	return a.reserve(ctx, req, l, false)
}

func (c *connClient) matches(l launch, req actor.RunRequest, ttl time.Duration) bool {
	return !c.retired && !req.Agent.IsIsolated() && c.guest == nil && c.isAlive() && !c.expired() &&
		time.Since(time.Unix(0, c.lastUsed.Load())) < ttl &&
		c.profile == req.Profile && c.authBinding == l.binding && c.configHash == l.config
}

// transfer runs under Adapter.mu. A pending callback or an unreleased
// terminal makes the process ineligible for another conversation.
func (c *connClient) transfer(l launch, req actor.RunRequest) bool {
	if c.pinned || c.tc == nil || !c.tc.IsAdmin() || !req.Tenant.IsAdmin() || c.sandboxed || c.noHostTools || isNoHostToolsProfile(req.Profile) ||
		c.tc.ScopedWorkspaceRoot != "" || req.Tenant.ScopedWorkspaceRoot != "" || c.ownerUserID != effectiveOwnerUserID(req) ||
		len(c.owners) >= maxSessionsPerProcess || !c.callbackMu.TryLock() {
		return false
	}
	defer c.callbackMu.Unlock()
	c.termMu.Lock()
	clean := len(c.terminals) == 0 && !c.termClosed
	c.termMu.Unlock()
	if !clean {
		return false
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.turn != nil || len(c.sessionWork.active) > 0 {
		return false
	}
	c.revokeNative()
	c.previousSession, c.acpSessionID = c.acpSessionID, ""
	c.tc, c.agent = req.Tenant, req.Agent
	c.threadID, c.cwd = req.ThreadID, l.dir
	c.meta = &actor.AgentMeta{AgentID: l.key.agentID}
	c.commandsReady = nil
	c.sessionWork = sessionWork{}
	return true
}

func (a *Adapter) reserve(ctx context.Context, req actor.RunRequest, l launch, cold bool) (*connClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !req.Agent.IsIsolated() && !(req.Tenant.ScopedWorkspaceReadOnly && dirExists(l.dir)) {
		if err := os.MkdirAll(l.dir, 0755); err != nil {
			return nil, fmt.Errorf("prepare ACP workspace: %w", err)
		}
	}
	ttl := a.IdleTTL()
	a.mu.Lock()
	if err := a.validateLaunchLocked(l); err != nil {
		a.mu.Unlock()
		return nil, err
	}
	key := l.key
	old := a.conns[key]
	if old != nil && old.inFlight.Load() != 0 {
		a.mu.Unlock()
		return nil, errTurnBusy
	}
	if !cold && old != nil && old.cwd == l.dir && old.matches(l, req, ttl) {
		old.inFlight.Store(1)
		old.touch()
		a.mu.Unlock()
		return old, nil
	}
	if old != nil {
		delete(a.conns, key)
	}
	if !cold && old == nil && req.Tenant.IsAdmin() && !req.Agent.IsIsolated() && key.ownerUserID == 0 && req.Tenant.ScopedWorkspaceRoot == "" && !isNoHostToolsProfile(req.Profile) {
		for k, c := range a.conns {
			if k.userID != key.userID || k.ownerUserID != 0 || k.agentID != key.agentID || c.inFlight.Load() != 0 || !c.matches(l, req, ttl) || !c.transfer(l, req) {
				continue
			}
			delete(a.conns, k)
			a.conns[key] = c
			c.inFlight.Store(1)
			c.touch()
			a.mu.Unlock()
			return c, nil
		}
	}
	a.mu.Unlock()
	if old != nil {
		old.close()
	}
	born := time.Now()
	c, err := a.spawnPrepared(ctx, req, l.policy)
	if err != nil {
		a.recordAgentError(key.agentID, err)
		return nil, err
	}
	c.configHash, c.authBinding, c.profile, c.born = l.config, l.binding, req.Profile, born
	a.mu.Lock()
	if err = a.validateLaunchLocked(l); err == nil {
		err = ctx.Err()
		if err == nil && a.conns[key] != nil {
			err = errTurnBusy
		}
	}
	if err == nil {
		delete(a.lastErrors, key.agentID)
		c.inFlight.Store(1)
		c.touch()
		a.conns[key] = c
	}
	a.mu.Unlock()
	if err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

// release never takes a running process away from another thread. On
// concurrent completions keep at most one idle process per admin and agent.
func (a *Adapter) release(key poolKey, c *connClient, healthy bool) {
	a.mu.Lock()
	c.touch()
	c.inFlight.Store(0)
	if a.conns[key] != c {
		a.mu.Unlock()
		return
	}
	var retire []*connClient
	if !healthy || c.retired || c.guest != nil || !c.isAlive() || c.expired() || c.noHostTools || (strings.HasPrefix(key.threadID, probePrefix) && !c.tc.IsAdmin()) {
		delete(a.conns, key)
		retire = append(retire, c)
	} else if c.tc.IsAdmin() && !c.sandboxed && key.ownerUserID == 0 && c.tc.ScopedWorkspaceRoot == "" {
		for k, other := range a.conns {
			if k == key || k.userID != key.userID || k.ownerUserID != 0 || k.agentID != key.agentID || other.inFlight.Load() != 0 || other.sandboxed || other.tc.ScopedWorkspaceRoot != "" {
				continue
			}
			// Background work should not displace a ready chat session.
			if c.profile != actor.ProfileChat && other.profile == actor.ProfileChat {
				delete(a.conns, key)
				retire = append(retire, c)
				break
			}
			delete(a.conns, k)
			retire = append(retire, other)
		}
	}
	for _, r := range retire {
		if r.guest == nil {
			a.workers.Go(r.close)
		}
	}
	a.mu.Unlock()
	if c.guest != nil {
		c.close()
	}
}

// Start a new protocol session or explicitly load this thread's saved ID.
// No prompt has been submitted at this point, so a rejected handoff can be
// retried on a clean process without replaying any work.
func (a *Adapter) openSession(ctx context.Context, req actor.RunRequest, l launch, cold bool) (*connClient, string, bool, error) {
	for {
		c, err := a.reserve(ctx, req, l, cold)
		if err != nil {
			return nil, "", false, err
		}
		handoff := c.previousSession != ""
		stop := c.watchCancel(ctx, a.cancelGrace(), func() { a.evictIfSame(l.key, c); c.close() })
		sid, fresh, err := c.ensureSession(ctx, req)
		stop()
		if err == nil {
			return c, sid, fresh, nil
		}
		a.release(l.key, c, false)
		if !handoff || cold || ctx.Err() != nil || errors.Is(err, errSessionOwner) {
			return nil, "", false, err
		}
		cold = true
	}
}

func (c *connClient) ensureSession(ctx context.Context, req actor.RunRequest) (string, bool, error) {
	existing := c.sessionIDValue()
	if existing != "" && req.ACPSessionID == existing {
		return existing, false, nil
	}
	if existing == "" {
		existing = c.previousSession
	}
	c.previousSession = ""
	if c.owners == nil {
		c.owners = make(map[string]string)
	}
	if owner, seen := c.owners[req.ACPSessionID]; seen && owner != req.ThreadID {
		return "", false, errSessionOwner
	}
	c.stateMu.Lock()
	c.meta.Commands = nil
	c.acpSessionID = ""
	c.pendingCommands = make(map[sdk.SessionId][]actor.SlashCommand)
	if isProbe(req) {
		c.commandsReady = make(chan struct{})
	}
	c.stateMu.Unlock()
	c.bindNative(req)
	if existing != "" && c.supportsClose {
		closeCtx, cancel := context.WithTimeout(ctx, time.Second)
		_, err := c.rpc.CloseSession(closeCtx, sdk.CloseSessionRequest{SessionId: sdk.SessionId(existing)})
		cancel()
		if err != nil {
			return "", false, err
		}
	}
	mcps := []sdk.McpServer{}
	if !isProbe(req) {
		mcps = c.sessionMCPServers()
	}
	if req.ACPSessionID != "" && c.supportsResume {
		resp, err := c.rpc.ResumeSession(ctx, sdk.ResumeSessionRequest{SessionId: sdk.SessionId(req.ACPSessionID), Cwd: c.cwd, McpServers: mcps})
		if err == nil {
			c.installSession(req.ACPSessionID, resp.Modes, resp.ConfigOptions, true)
			c.owners[req.ACPSessionID] = req.ThreadID
			return req.ACPSessionID, false, nil
		}
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if !c.isAlive() {
			return "", false, err
		}
		c.bindNative(req)
		mcps = c.sessionMCPServers()
	}
	if req.ACPSessionID != "" && c.supportsLoad {
		resp, err := c.rpc.LoadSession(ctx, sdk.LoadSessionRequest{SessionId: sdk.SessionId(req.ACPSessionID), Cwd: c.cwd, McpServers: mcps})
		if err == nil {
			c.installSession(req.ACPSessionID, resp.Modes, resp.ConfigOptions, true)
			c.owners[req.ACPSessionID] = req.ThreadID
			return req.ACPSessionID, false, nil
		}
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if !c.isAlive() {
			return "", false, err
		}
		c.bindNative(req)
		mcps = c.sessionMCPServers()
	}
	resp, err := c.rpc.NewSession(ctx, sdk.NewSessionRequest{Cwd: c.cwd, McpServers: mcps})
	if err != nil {
		return "", false, err
	}
	sid := string(resp.SessionId)
	if _, seen := c.owners[sid]; sid == "" || seen {
		return "", false, errors.New("ACP returned an empty or recycled session ID")
	}
	c.installSession(sid, resp.Modes, resp.ConfigOptions, false)
	c.owners[sid] = req.ThreadID
	return sid, true, nil
}
