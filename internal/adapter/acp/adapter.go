package acp

import (
	"context"
	"errors"
	"sync"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/store"
)

type poolKey struct {
	userID      int64 // actor user ID
	ownerUserID int64 // storage owner user ID (0 when same as userID)
	threadID    string
	agentID     string
}

// Adapter implements actor.Transport using pure ACP 1.0 JSON-RPC over stdio,
// honoring PolicyGate and OS-level bubblewrap sandboxing for non-admin tenants.
type Adapter struct {
	native       NativeService
	profiles     map[string]isolated.Profile
	profilesFile string
	profileEpoch map[string]uint64
	policy       *policy.Gate
	sandbox      *sandbox.Engine
	nativeBroker *native.Broker

	cfgMu              sync.RWMutex
	profilesWriteMu    sync.Mutex
	control            *store.ControlStore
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

	// Process reservations and catalogue updates share one invalidation boundary.
	metaCache        map[catalogueKey]cachedAgentMeta
	probes           map[catalogueKey]*metaProbe
	agentEpoch       map[string]uint64
	closed           bool
	background       context.Context
	cancelBackground context.CancelFunc
	workers          sync.WaitGroup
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

func (a *Adapter) detachConnsLocked(pred func(poolKey, *connClient) bool) []*connClient {
	var evicted []*connClient
	for k, c := range a.conns {
		if c == nil {
			delete(a.conns, k)
			continue
		}
		if pred(k, c) {
			evicted = append(evicted, c)
			delete(a.conns, k)
		}
	}
	return evicted
}

func (a *Adapter) evictConns(pred func(poolKey, *connClient) bool) int {
	a.mu.Lock()
	evicted := a.detachConnsLocked(pred)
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
	bg, cancel := context.WithCancel(context.Background())
	return &Adapter{
		background:         bg,
		cancelBackground:   cancel,
		probes:             make(map[catalogueKey]*metaProbe),
		agentEpoch:         make(map[string]uint64),
		policy:             gate,
		sandbox:            sb,
		nonAdminAuthPolicy: AuthPolicyIsolated,
		idleTTL:            ttl,
		conns:              make(map[poolKey]*connClient),
		guestRuns:          make(map[*guestRun]struct{}),
		metaCache:          make(map[catalogueKey]cachedAgentMeta),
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

func (a *Adapter) cancelConn(key poolKey, c *connClient) {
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

func (a *Adapter) CancelThread(userID int64, threadID, agentID string) {
	if a.policy != nil {
		a.policy.CancelThreadApprovals(userID, threadID)
	}
	type target struct {
		key poolKey
		c   *connClient
	}
	var targets []target
	a.mu.Lock()
	for k, c := range a.conns {
		if c == nil || k.threadID != threadID {
			continue
		}
		if agentID != "" && k.agentID != agentID {
			continue
		}
		effOwner := k.ownerUserID
		if effOwner == 0 {
			effOwner = k.userID
		}
		if k.userID == userID || effOwner == userID {
			c.retired = true
			targets = append(targets, target{key: k, c: c})
		}
	}
	a.mu.Unlock()
	for _, t := range targets {
		a.cancelConn(t.key, t.c)
	}
}

// CancelSharedThread cancels active turns and evicts idle pooled ACP connections
// triggered by actorUserID (or any actor when actorUserID==0) on threadID belonging
// to ownerUserID (or all threads for ownerUserID when threadID=="").
// When actorUserID > 0 and only idle connections are evicted, thread approvals are NOT
// cancelled so an active owner turn's approval is never disrupted.
func (a *Adapter) CancelSharedThread(ownerUserID, actorUserID int64, threadID, agentID string) {
	type target struct {
		key poolKey
		c   *connClient
	}
	var inFlight []target
	var idle []*connClient
	a.mu.Lock()
	for k, c := range a.conns {
		if c == nil {
			continue
		}
		if threadID != "" && k.threadID != threadID {
			continue
		}
		if agentID != "" && k.agentID != agentID {
			continue
		}
		effOwner := k.ownerUserID
		if effOwner == 0 {
			effOwner = k.userID
		}
		if effOwner != ownerUserID {
			continue
		}
		if actorUserID > 0 && k.userID != actorUserID {
			continue
		}
		c.retired = true
		if c.inFlight.Load() == 0 {
			delete(a.conns, k)
			idle = append(idle, c)
		} else {
			inFlight = append(inFlight, target{key: k, c: c})
		}
	}
	a.mu.Unlock()

	if a.policy != nil && threadID != "" && (actorUserID == 0 || len(inFlight) > 0) {
		a.policy.CancelThreadApprovals(ownerUserID, threadID)
	}
	for _, c := range idle {
		c.close()
	}
	for _, t := range inFlight {
		a.cancelConn(t.key, t.c)
	}
}

// CancelUserConnections cancels and evicts all pooled ACP connections where userID is actor or owner.
func (a *Adapter) CancelUserConnections(userID int64) {
	evicted := a.evictConns(func(k poolKey, c *connClient) bool {
		effOwner := k.ownerUserID
		if effOwner == 0 {
			effOwner = k.userID
		}
		return k.userID == userID || effOwner == userID
	})
	_ = evicted
}

func (a *Adapter) ResetThread(userID int64, threadID string) {
	if a.policy != nil {
		a.policy.CancelThreadApprovals(userID, threadID)
	}
	a.evictConns(func(k poolKey, _ *connClient) bool {
		effOwner := k.ownerUserID
		if effOwner == 0 {
			effOwner = k.userID
		}
		return (k.userID == userID || effOwner == userID) && k.threadID == threadID
	})
}

// EvictIdleNow immediately closes all pooled ACP connections with zero in-flight turns.
func (a *Adapter) EvictIdleNow() int {
	return a.evictConns(func(_ poolKey, c *connClient) bool {
		return c.inFlight.Load() == 0
	})
}

// EvictIdle retires dead or expired processes between turns.
func (a *Adapter) EvictIdle(maxIdle time.Duration) int {
	if maxIdle <= 0 {
		maxIdle = a.IdleTTL()
	}
	if maxIdle <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxIdle).UnixNano()
	return a.evictConns(func(_ poolKey, c *connClient) bool {
		return c.inFlight.Load() == 0 && (c.retired || !c.isAlive() || c.lastUsed.Load() < cutoff || c.expired())
	})
}

func (a *Adapter) CloseAll() {
	if a.agentAuth != nil {
		a.agentAuth.Close()
	}
	a.mu.Lock()
	a.closed = true
	if a.cancelBackground != nil {
		a.cancelBackground()
	}
	clear(a.metaCache)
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
	a.workers.Wait()
}

var errTurnBusy = errors.New("ACP session already has an active turn")

func (a *Adapter) evictIfSame(key poolKey, target *connClient) {
	a.mu.Lock()
	if a.conns[key] == target {
		delete(a.conns, key)
	}
	a.mu.Unlock()
}
