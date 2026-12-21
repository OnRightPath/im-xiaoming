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
	userID   int64
	threadID string
	agentID  string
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

func (a *Adapter) CancelThread(userID int64, threadID, agentID string) {
	if a.policy != nil {
		a.policy.CancelThreadApprovals(userID, threadID)
	}
	key := poolKey{userID: userID, threadID: threadID, agentID: agentID}
	a.mu.Lock()
	c := a.conns[key]
	if c != nil {
		c.retired = true
	}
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
	a.evictConns(func(k poolKey, _ *connClient) bool {
		return k.userID == userID && k.threadID == threadID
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
