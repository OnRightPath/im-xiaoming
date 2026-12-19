package acp

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/privacyexec"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type poolKey struct {
	userID   int64
	threadID string
	agentID  string
}

// Adapter implements actor.Transport using pure ACP 1.0 JSON-RPC over stdio,
// honoring PolicyGate and OS-level bubblewrap sandboxing for non-admin tenants.
type Adapter struct {
	native             NativeService
	profiles           map[string]isolated.Profile
	profilesFile       string
	profileEpoch       map[string]uint64
	policy             *policy.Gate
	sandbox            *sandbox.Engine
	privacy            *privacy.Guard
	privacyExec        *privacyexec.Broker
	privacyFSMountRoot string

	cfgMu              sync.RWMutex
	control            *store.ControlStore
	privacyFUSENER     bool
	nonAdminAuthPolicy string
	idleTTL            time.Duration
	cancelTimeout      time.Duration

	mu           sync.Mutex
	conns        map[poolKey]*connClient
	guestSlots   guestPool
	guestRuns    map[*guestRun]struct{}
	agentAuth    *AgentAuth
	refreshHost  func(context.Context, string, *store.AgentRecord)
	renewRetry   sync.Map // host source -> earliest retry after an unchanged credential
	authChanging map[string]bool
	authEpoch    map[string]uint64
	lastErrors   map[string]string

	// Keep only the latest workspace per tenant/agent. Protected by mu so
	// auth invalidation and publishing fresh metadata are serialized.
	metaCache map[string]cachedAgentMeta
}

type cachedAgentMeta struct {
	cwd     string
	binding string
	meta    *actor.AgentMeta
}

func (a *Adapter) SetPrivacyGuard(g *privacy.Guard, mountRoot ...string) {
	a.privacy = g
	if len(mountRoot) > 0 {
		a.privacyFSMountRoot = mountRoot[0]
	}
}

func (a *Adapter) SetPrivacyFUSENER(enabled bool) {
	a.cfgMu.Lock()
	a.privacyFUSENER = enabled
	a.cfgMu.Unlock()
}

func (a *Adapter) PrivacyFUSENER() bool {
	if a == nil {
		return false
	}
	a.cfgMu.RLock()
	v := a.privacyFUSENER
	a.cfgMu.RUnlock()
	return v
}

func (a *Adapter) SetPrivacyExecBroker(b *privacyexec.Broker) {
	a.privacyExec = b
}

func (a *Adapter) SetNonAdminAuthPolicy(policy string) {
	a.cfgMu.Lock()
	a.nonAdminAuthPolicy = normalizeAuthPolicy(policy)
	a.cfgMu.Unlock()
}

func (a *Adapter) NonAdminAuthPolicy() string {
	if a == nil {
		return AuthPolicyIsolated
	}
	a.cfgMu.RLock()
	v := a.nonAdminAuthPolicy
	a.cfgMu.RUnlock()
	return v
}

func (a *Adapter) SetIdleTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	a.cfgMu.Lock()
	a.idleTTL = ttl
	a.cfgMu.Unlock()
}

func (a *Adapter) IdleTTL() time.Duration {
	if a == nil {
		return 10 * time.Minute
	}
	a.cfgMu.RLock()
	v := a.idleTTL
	a.cfgMu.RUnlock()
	return v
}

// PoolStats returns the current count of pooled ACP connections and active in-flight turns.
func (a *Adapter) PoolStats() (total, inFlight int) {
	if a == nil {
		return 0, 0
	}
	a.mu.Lock()
	for _, c := range a.conns {
		if c == nil {
			continue
		}
		total++
		if c.inFlight.Load() > 0 {
			inFlight++
		}
	}
	a.mu.Unlock()
	return total, inFlight
}

func (a *Adapter) privacyEnabledFor(tc *tenant.Context) bool {
	if a == nil || a.privacy == nil || tc == nil {
		return false
	}
	return a.privacy.EnabledForUser(tc.UserID)
}

// EvictUserPrivacyMismatch closes and removes idle pooled connections for userID
// whose FUSE/MCP privacy state no longer matches the user's current privacy toggle.
// In-flight connections continue uninterrupted and are evicted as soon as their turn finishes.
func (a *Adapter) EvictUserPrivacyMismatch(userID int64) int {
	want := a.privacy != nil && a.privacy.EnabledForUser(userID)
	a.mu.Lock()
	var evicted []*connClient
	for k, c := range a.conns {
		if k.userID != userID {
			continue
		}
		if c == nil {
			delete(a.conns, k)
			continue
		}
		if c.privacyActive == want || c.inFlight.Load() > 0 {
			continue
		}
		evicted = append(evicted, c)
		delete(a.conns, k)
	}
	a.mu.Unlock()
	for _, c := range evicted {
		c.close()
	}
	return len(evicted)
}

func NewAdapter(gate *policy.Gate, sb *sandbox.Engine, idleTTL ...time.Duration) *Adapter {
	ttl := 10 * time.Minute
	if len(idleTTL) > 0 && idleTTL[0] > 0 {
		ttl = idleTTL[0]
	}
	return &Adapter{
		policy:             gate,
		sandbox:            sb,
		nonAdminAuthPolicy: AuthPolicyIsolated,
		idleTTL:            ttl,
		conns:              make(map[poolKey]*connClient),
		guestRuns:          make(map[*guestRun]struct{}),
		metaCache:          make(map[string]cachedAgentMeta),
		authChanging:       make(map[string]bool),
		authEpoch:          make(map[string]uint64),
		lastErrors:         make(map[string]string),
	}
}

const defaultCancelGrace = 1500 * time.Millisecond

func (a *Adapter) cancelGrace() time.Duration {
	if a == nil {
		return defaultCancelGrace
	}
	a.cfgMu.RLock()
	d := a.cancelTimeout
	a.cfgMu.RUnlock()
	if d <= 0 {
		return defaultCancelGrace
	}
	return d
}

func (a *Adapter) CancelThread(userID int64, threadID, agentID string) {
	if a.policy != nil {
		a.policy.CancelThreadApprovals(userID, threadID)
	}
	key := poolKey{userID: userID, threadID: threadID, agentID: agentID}
	a.mu.Lock()
	c := a.conns[key]
	a.mu.Unlock()
	if c == nil {
		return
	}
	sid := c.sessionIDValue()
	if sid == "" || c.rpc == nil {
		a.evictIfSame(key, c)
		c.close()
		return
	}

	done := make(chan error, 1)
	go func() {
		done <- c.rpc.Cancel(context.Background(), sdk.CancelNotification{SessionId: sdk.SessionId(sid)})
	}()

	timer := time.NewTimer(a.cancelGrace())
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			a.evictIfSame(key, c)
			c.close()
		}
	case <-c.rpc.Done():
		a.evictIfSame(key, c)
		c.close()
	case <-timer.C:
		// Unresponsive stdin pipe or blocked SDK writer; evict and close to unblock.
		a.evictIfSame(key, c)
		c.close()
	}
}

func (a *Adapter) ResetThread(userID int64, threadID string) {
	if a.policy != nil {
		a.policy.CancelThreadApprovals(userID, threadID)
	}
	if a.privacy != nil {
		a.privacy.ResetThread(userID, threadID)
	}
	a.mu.Lock()
	var evicted []*connClient
	for k, c := range a.conns {
		if k.userID == userID && k.threadID == threadID {
			evicted = append(evicted, c)
			delete(a.conns, k)
		}
	}
	a.mu.Unlock()
	for _, c := range evicted {
		c.close()
	}
}

// EvictAllPrivacyMismatch closes idle pooled connections across all users whose
// mounted privacy state no longer matches the effective privacy policy.
func (a *Adapter) EvictAllPrivacyMismatch() int {
	a.mu.Lock()
	var evicted []*connClient
	for k, c := range a.conns {
		if c == nil {
			delete(a.conns, k)
			continue
		}
		want := a.privacy != nil && a.privacy.EnabledForUser(k.userID)
		if c.privacyActive == want || c.inFlight.Load() > 0 {
			continue
		}
		evicted = append(evicted, c)
		delete(a.conns, k)
	}
	a.mu.Unlock()
	for _, c := range evicted {
		c.close()
	}
	return len(evicted)
}

// EvictIdleNow immediately closes all pooled ACP connections with zero in-flight turns.
func (a *Adapter) EvictIdleNow() int {
	a.mu.Lock()
	var evicted []*connClient
	for k, c := range a.conns {
		if c == nil {
			delete(a.conns, k)
			continue
		}
		if c.inFlight.Load() > 0 {
			continue
		}
		evicted = append(evicted, c)
		delete(a.conns, k)
	}
	a.mu.Unlock()
	for _, c := range evicted {
		c.close()
	}
	return len(evicted)
}

// EvictIdle closes and removes idle or dead ACP subprocesses (together with their FUSE mounts
// and privacy-exec sessions) that have no in-flight turns and have exceeded maxIdle.
func (a *Adapter) EvictIdle(maxIdle time.Duration) int {
	if maxIdle <= 0 {
		maxIdle = a.IdleTTL()
	}
	if maxIdle <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxIdle).UnixNano()
	a.mu.Lock()
	var evicted []*connClient
	for k, c := range a.conns {
		if c == nil {
			delete(a.conns, k)
			continue
		}
		if c.inFlight.Load() > 0 {
			continue
		}
		if !c.isAlive() || c.lastUsed.Load() < cutoff {
			evicted = append(evicted, c)
			delete(a.conns, k)
		}
	}
	a.mu.Unlock()
	for _, c := range evicted {
		c.close()
	}
	return len(evicted)
}

func (a *Adapter) CloseAll() {
	if a.agentAuth != nil {
		a.agentAuth.Close()
	}
	if a.privacy != nil {
		a.privacy.Close()
	}
	a.mu.Lock()
	for run := range a.guestRuns {
		run.cancel()
	}
	all := make([]*connClient, 0, len(a.conns))
	for k, c := range a.conns {
		all = append(all, c)
		delete(a.conns, k)
	}
	a.mu.Unlock()
	for _, c := range all {
		c.close()
	}
}

var errTurnBusy = errors.New("ACP session already has an active turn")

func sessionCWD(tc *tenant.Context, cwd string) string {
	if cwd == "" {
		cwd = tc.WorkspaceRoot
	}
	return filepath.Clean(cwd)
}

func (a *Adapter) acquireConn(ctx context.Context, req actor.RunRequest) (*connClient, error) {
	key := poolKey{userID: req.Tenant.UserID, threadID: req.ThreadID, agentID: req.Agent.ID}
	wantPrivacy := a.privacyEnabledFor(req.Tenant)
	cleanWantCWD := sessionCWD(req.Tenant, req.CWD)
	if _, err := req.Tenant.ResolveWorkspacePath(req.CWD); err != nil {
		return nil, err
	}
	policy := a.NonAdminAuthPolicy()
	revision, err := a.syncSharedAuth(ctx, req.Tenant, req.Agent, policy)
	if err != nil {
		return nil, err
	}
	wantCfgHash := a.computeConnConfigHash(req.Agent) + policy + revision + string(req.Profile)
	binding := ""
	if a.agentAuth != nil {
		binding = a.agentAuth.binding(req.Tenant, req.Agent)
	}
	a.mu.Lock()
	if a.authChanging[binding] {
		a.mu.Unlock()
		return nil, ErrAuthBusy
	}
	epoch := a.authEpoch[binding]
	existing := a.conns[key]
	if existing != nil && existing.inFlight.Load() > 0 {
		a.mu.Unlock()
		return nil, errTurnBusy
	}
	if !req.Agent.IsIsolated() && existing != nil && existing.isAlive() && existing.privacyActive == wantPrivacy &&
		existing.titleOnly == (req.Profile == actor.ProfileTitle) &&
		filepath.Clean(existing.cwd) == cleanWantCWD && (existing.configHash == "" || existing.configHash == wantCfgHash) {
		existing.inFlight.Add(1)
		existing.touch()
		a.mu.Unlock()
		return existing, nil
	}
	if existing != nil {
		delete(a.conns, key)
	}
	a.mu.Unlock()
	if existing != nil {
		existing.close()
	}
	c, err := a.spawnPrepared(ctx, req, wantPrivacy, policy)
	if err != nil {
		a.recordAgentError(req.Agent.ID, err)
		return nil, err
	}
	c.configHash = wantCfgHash
	a.clearAgentError(req.Agent.ID)
	a.mu.Lock()
	if a.authChanging[binding] || a.authEpoch[binding] != epoch {
		a.mu.Unlock()
		c.close()
		return nil, ErrAuthBusy
	}
	// Another cold start may have installed a connection while we spawned.
	// A connClient has exactly one turn slot and cannot multiplex prompts.
	if a.conns[key] != nil || ctx.Err() != nil {
		a.mu.Unlock()
		c.close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errTurnBusy
	}
	c.authBinding = binding
	c.inFlight.Add(1)
	c.touch()
	a.conns[key] = c
	a.mu.Unlock()
	return c, nil
}

func (a *Adapter) evictIfSame(key poolKey, target *connClient) {
	a.mu.Lock()
	if a.conns[key] == target {
		delete(a.conns, key)
	}
	a.mu.Unlock()
}

// HasLiveMeta reports whether this adapter already has a cached live ACP probe
// result for the tenant and agent, confirming the agent can start sessions.
func (a *Adapter) HasLiveMeta(tc *tenant.Context, agentID string) bool {
	if a == nil || agentID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.metaCache[agentMetaKey(tc, agentID)]
	return ok && !a.authChanging[entry.binding]
}
