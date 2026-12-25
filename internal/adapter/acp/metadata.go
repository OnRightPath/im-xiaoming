package acp

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	metaSoftTTL       = 10 * time.Minute
	metaHardTTL       = time.Hour
	maxCatalogues     = 128
	maxPrefetchModels = 16
	prefetchBudget    = 250 * time.Millisecond
)

// A catalogue is scoped to a launch environment and workspace. Only
// disposable discovery sessions can contribute shared slash commands.
type cachedAgentMeta struct {
	binding, config string
	observed        time.Time
	meta            *actor.AgentMeta
	models          map[string]*actor.AgentMeta
}

type catalogueKey struct {
	userID       int64
	agentID, cwd string
}

func (l launch) metaKey() catalogueKey {
	return catalogueKey{l.key.userID, l.key.agentID, l.dir}
}

func (e *cachedAgentMeta) add(meta *actor.AgentMeta) {
	if e.models == nil {
		e.models = make(map[string]*actor.AgentMeta)
	}
	if opt := modelConfigOption(meta); opt != nil && opt.CurrentValue != "" {
		e.models[opt.CurrentValue] = meta
	}
}

func (e cachedAgentMeta) find(model string) *actor.AgentMeta {
	if m := e.models[model]; m != nil {
		return m
	}
	opt := modelConfigOption(e.meta)
	if model == "" || opt == nil || !slices.ContainsFunc(opt.Options, func(o actor.OptionChoice) bool { return o.Value == model }) {
		return e.meta
	}
	return nil
}

func (a *Adapter) putMetaLocked(key catalogueKey, e cachedAgentMeta) {
	if _, ok := a.metaCache[key]; !ok && len(a.metaCache) >= maxCatalogues {
		var oldest catalogueKey
		for k, v := range a.metaCache {
			if oldest == (catalogueKey{}) || v.observed.Before(a.metaCache[oldest].observed) {
				oldest = k
			}
		}
		delete(a.metaCache, oldest)
	}
	a.metaCache[key] = e
}

func (a *Adapter) HasLiveMeta(tc *tenant.Context, agentID string) bool {
	if a == nil || tc == nil || agentID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, e := range a.metaCache {
		if k.userID == tc.UserID && k.agentID == agentID && !a.authChanging[e.binding] && time.Since(e.observed) < metaHardTTL {
			return true
		}
	}
	return false
}

func (a *Adapter) publishLive(l launch, c *connClient, snap *actor.AgentMeta) {
	if c.guest != nil || c.noHostTools {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conns[l.key] != c || c.retired || a.validateLaunchLocked(l) != nil {
		return
	}
	key := l.metaKey()
	old := a.metaCache[key]
	if old.binding != l.binding || old.config != l.config {
		old = cachedAgentMeta{binding: l.binding, config: l.config}
	}
	shared := *snap
	shared.Commands = nil
	if old.meta != nil {
		shared.Commands = old.meta.Commands
		// A live update can add or withdraw models before the next refresh.
		prev, next := modelConfigOption(old.meta), modelConfigOption(snap)
		if prev != nil && (next == nil || !slices.Equal(prev.Options, next.Options)) {
			old.models = nil
		}
	}
	// A long-running process must never extend the catalogue lifetime.
	if old.observed.IsZero() {
		old.observed = c.born
	}
	old.meta = &shared
	old.add(&shared)
	a.putMetaLocked(key, old)
}

func (p *metaProbe) matches(l launch) bool {
	return l.authEpoch == p.launch.authEpoch && l.agentEpoch == p.launch.agentEpoch &&
		l.config == p.launch.config && l.binding == p.launch.binding
}

type metaProbe struct {
	launch launch
	done   chan struct{}
	cold   bool
	err    error
	model  string
	result *actor.AgentMeta
}

func (a *Adapter) waitForWarmup(ctx context.Context, l launch) {
	a.mu.Lock()
	p := a.probes[l.metaKey()]
	live := a.conns[l.key]
	a.mu.Unlock()
	if p != nil && p.matches(l) && live == nil {
		select {
		case <-ctx.Done():
		case <-p.done:
		}
	}
}

func (a *Adapter) ProbeAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd, model, threadID string, mode actor.ProbeMode) (*actor.AgentMeta, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	if ag == nil {
		return nil, errors.New("agent required")
	}
	if profile, ok := a.isolatedProfile(ag.SandboxID()); ok && profile.KVM != nil {
		return &actor.AgentMeta{AgentID: ag.ID}, nil
	}
	req := actor.RunRequest{Tenant: tc, Agent: ag, CWD: cwd, ThreadID: probePrefix + uuid.NewString()}
	if !ag.IsIsolated() {
		req.Profile = actor.ProfileChat
	}
	l, err := a.prepareLaunch(ctx, req)
	if err != nil {
		return nil, err
	}
	key := l.metaKey()
	for {
		a.mu.Lock()
		if err := a.validateLaunchLocked(l); err != nil {
			a.mu.Unlock()
			return nil, err
		}
		e := a.metaCache[key]
		if e.binding != l.binding || e.config != l.config {
			e = cachedAgentMeta{}
		}
		age := time.Since(e.observed)
		current := e.find(model)
		if threadID != "" {
			live := a.conns[poolKey{userID: tc.UserID, threadID: threadID, agentID: ag.ID}]
			if live != nil && !live.retired && live.configHash == l.config && live.authBinding == l.binding && live.cwd == l.dir && live.isAlive() {
				snap := live.snapshotMeta()
				if op := modelConfigOption(snap); op == nil || model == "" || op.CurrentValue == model {
					if snap.Commands == nil && current != nil {
						snap.Commands = current.Commands
					}
					current = snap
				}
			}
		}
		if mode != actor.ProbeForce && current != nil && age < metaSoftTTL {
			a.mu.Unlock()
			return current, nil
		}
		stale := mode == actor.ProbeCached && current != nil && age < metaHardTTL
		cold := mode == actor.ProbeForce || e.meta != nil && age >= metaSoftTTL
		p := a.probes[key]
		if p != nil && !p.matches(l) {
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.done:
				continue
			}
		}
		if p == nil {
			p = &metaProbe{launch: l, done: make(chan struct{}), cold: cold, model: model}
			a.probes[key] = p
			a.workers.Go(func() { a.runProbe(req, l, p) })
		}
		a.mu.Unlock()
		if stale {
			copy := *current
			copy.Refreshing = true
			return &copy, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.done:
			if cold && !p.cold {
				continue
			}
			if p.err != nil {
				return nil, p.err
			}
			if p.model == model {
				return p.result, nil
			}
			mode = actor.ProbeWait
		}
	}
}

func (a *Adapter) runProbe(req actor.RunRequest, l launch, p *metaProbe) {
	ctx, cancel := context.WithTimeout(a.background, 20*time.Second)
	defer cancel()
	c, sid, _, err := a.openSession(ctx, req, l, p.cold)
	if err == nil {
		var e cachedAgentMeta
		e, err = c.discover(ctx, sid, p.model)
		if err == nil {
			err = a.publishProbe(l, c, e, p)
		}
		a.release(l.key, c, err == nil && !c.pinned)
	}
	a.mu.Lock()
	p.err = err
	delete(a.probes, l.metaKey())
	close(p.done)
	a.mu.Unlock()
}

func (a *Adapter) publishProbe(l launch, c *connClient, e cachedAgentMeta, p *metaProbe) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateLaunchLocked(l); err != nil {
		return err
	}
	if a.conns[l.key] != c || c.retired {
		return errors.New("ACP probe superseded")
	}
	if p.cold {
		// Active prompts may finish, but their process-local catalogue must
		// never overwrite the new one, even in a different workspace.
		for k := range a.metaCache {
			if k.userID == l.key.userID && k.agentID == l.key.agentID {
				delete(a.metaCache, k)
			}
		}
		for k, other := range a.conns {
			if k.userID != l.key.userID || k.agentID != l.key.agentID || other == c || !other.born.Before(c.born) {
				continue
			}
			other.retired = true
			if other.inFlight.Load() == 0 {
				delete(a.conns, k)
				a.workers.Go(other.close)
			}
		}
	} else if old := a.metaCache[l.metaKey()]; old.config == e.config && old.binding == e.binding {
		// Large catalogues are probed on demand beyond the prefetch budget.
		for id, m := range old.models {
			if e.models[id] == nil && e.find(id) == nil {
				e.models[id] = m
			}
		}
	}
	e.observed = c.born
	a.putMetaLocked(l.metaKey(), e)
	p.result = e.find(p.model)
	if p.result == nil {
		p.result = e.meta
	}
	return nil
}

func (c *connClient) discover(ctx context.Context, sid, model string) (cachedAgentMeta, error) {
	e := cachedAgentMeta{binding: c.authBinding, config: c.configHash, meta: c.snapshotMeta()}
	e.add(e.meta)
	// Never change the selected model of a real conversation. Probe the
	// requested model first, then a bounded batch on the same blank session.
	if opt := modelConfigOption(e.meta); opt != nil {
		choices := slices.Clone(opt.Options)
		if i := slices.IndexFunc(choices, func(o actor.OptionChoice) bool { return o.Value == model }); i > 0 {
			choices[0], choices[i] = choices[i], choices[0]
		}
		started := time.Now()
		changed := false
		for _, choice := range choices[:min(len(choices), maxPrefetchModels)] {
			if choice.Value != model && (time.Since(started) >= prefetchBudget || opt.CurrentValue == "") {
				break
			}
			if choice.Value == "" || e.models[choice.Value] != nil || !c.tc.AllowsModel(choice.Value) {
				continue
			}
			options, err := c.setConfigOption(ctx, sid, opt.ID, choice.Value)
			if ctx.Err() != nil {
				return e, ctx.Err()
			}
			if err != nil {
				if isMethodNotFoundErr(err) {
					break
				}
				continue
			}
			changed = true
			variant := *e.meta
			variant.ConfigOptions = options
			if got := modelConfigOption(&variant); got != nil && got.CurrentValue == choice.Value {
				// Some agents return a shorter list when switching a model.
				// Retain the authoritative list from session/new.
				got.Options = opt.Options
				e.add(&variant)
			}
		}
		// A few implementations also remember the last selected model outside
		// the discovery session. Restore its original selection before handoff.
		if changed && opt.CurrentValue != "" && c.tc.AllowsModel(opt.CurrentValue) {
			if _, err := c.setConfigOption(ctx, sid, opt.ID, opt.CurrentValue); err != nil {
				c.pinned = true
			}
		}
	}
	c.stateMu.RLock()
	ready := c.commandsReady
	c.stateMu.RUnlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return e, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	commands := c.snapshotMeta().Commands
	e.meta.Commands = commands
	for _, m := range e.models {
		m.Commands = commands
	}
	return e, nil
}
