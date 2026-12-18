package acp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

type isolatedLaunch struct {
	profile  isolated.Profile
	secret   string
	revision string
}

// Register before reading the configuration. A rotation must also cancel
// launches still resolving the image or handshaking, before they reach conns.
type guestRun struct {
	agentID, binding string
	cancel           context.CancelFunc
}

func (a *Adapter) beginGuest(ctx context.Context, req actor.RunRequest) (context.Context, func(), error) {
	select {
	case a.guestSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	run := &guestRun{agentID: req.Agent.ID, cancel: cancel}
	if a.agentAuth != nil {
		run.binding = a.agentAuth.binding(req.Tenant, req.Agent)
	}
	a.mu.Lock()
	a.guestRuns[run] = struct{}{}
	a.mu.Unlock()
	return ctx, sync.OnceFunc(func() {
		cancel()
		a.mu.Lock()
		delete(a.guestRuns, run)
		a.mu.Unlock()
		<-a.guestSlots
	}), nil
}

// Revision and spawn use the same snapshot function. The credential digest is
// process-local and never included in an approval, journal or runner frame.
func (a *Adapter) IsolationTarget(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (actor.IsolationTarget, error) {
	plan, err := a.prepareIsolation(ctx, tc, ag)
	if err != nil {
		return actor.IsolationTarget{}, err
	}
	if plan.profile.Credential != "" && plan.secret == "" {
		return actor.IsolationTarget{}, errors.New("请先在设置的 ACP 代理中配置独立凭据")
	}
	hosts, err := plan.profile.EffectiveHosts()
	if err != nil {
		return actor.IsolationTarget{}, err
	}
	return actor.IsolationTarget{Revision: plan.revision, Remote: plan.profile.SSH, Image: plan.profile.Image, Hosts: hosts}, nil
}

func (a *Adapter) prepareIsolation(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (isolatedLaunch, error) {
	var plan isolatedLaunch
	if tc == nil || !tc.IsAdmin() || ag == nil || !ag.Enabled || !ag.AdminOnly || ag.Backend != "isolated" || ag.Command != "isolated:"+ag.ID || !tc.AllowsAgent(ag.ID) {
		return plan, tenant.ErrForbidden
	}
	if ctrl := a.controlStore(); ctrl != nil {
		current, err := ctrl.GetAgent(ag.ID)
		if err != nil || !current.Enabled || !current.AdminOnly || current.Backend != ag.Backend || current.Command != ag.Command || current.SystemPrompt != ag.SystemPrompt {
			return plan, tenant.ErrForbidden
		}
	}
	a.cfgMu.RLock()
	p, ok := a.profiles[ag.ID]
	generation := a.profileEpoch[ag.ID]
	a.cfgMu.RUnlock()
	if !ok {
		return plan, errors.New("隔离运行环境未配置")
	}
	p = p.Clone()
	p.Paused = isolated.PausedOptions{}
	imageID, err := p.ResolveImage(ctx)
	if err != nil {
		return plan, err
	}

	binding := ""
	if a.agentAuth != nil {
		binding = a.agentAuth.binding(tc, ag)
	}
	a.mu.Lock()
	epoch, changing := a.authEpoch[binding], a.authChanging[binding]
	a.mu.Unlock()
	if changing {
		return plan, ErrAuthBusy
	}
	if p.Credential != "" {
		plan.secret = a.agentAuth.extraSecrets(tc, ag)[p.Credential]
	}
	// A change during image or credential lookup invalidates the whole snapshot.
	a.mu.Lock()
	stale := a.authChanging[binding] || epoch != a.authEpoch[binding]
	a.mu.Unlock()
	a.cfgMu.RLock()
	stale = stale || generation != a.profileEpoch[ag.ID]
	a.cfgMu.RUnlock()
	if stale {
		return isolatedLaunch{}, errors.New("隔离配置已变化，请重新授权")
	}
	b, err := json.Marshal(struct {
		User                  int64
		Profile               isolated.Profile
		ImageID, SystemPrompt string
		Generation, Epoch     uint64
		Key                   [32]byte
	}{tc.UserID, p, imageID, ag.SystemPrompt, generation, epoch, sha256.Sum256([]byte(plan.secret))})
	if err != nil {
		return isolatedLaunch{}, err
	}
	p.Image = imageID
	plan.profile = p
	plan.revision = fmt.Sprintf("%x", sha256.Sum256(b))
	return plan, nil
}

// Register only operator-provisioned profiles. The sentinel command cannot
// accidentally launch a native agent on an older installation.
func (a *Adapter) RegisterIsolated(file string) error {
	profiles, err := isolated.Load(file)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		ag, err := a.controlStore().GetAgent(p.ID)
		if err == nil {
			if ag.Backend != "isolated" || !ag.AdminOnly {
				return fmt.Errorf("isolated ID already in use: %s", p.ID)
			}
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err = a.controlStore().UpsertAgent(&store.AgentRecord{
			ID: p.ID, Name: p.Name, Command: "isolated:" + p.ID, Backend: "isolated", Icon: "shield",
			Specialty: "仅在获准副本中工作，改动需在画布确认", AdminOnly: true, Enabled: true, Builtin: true, SortOrder: 100,
		}); err != nil {
			return err
		}
	}
	a.cfgMu.Lock()
	a.profilesFile = file
	a.profiles = cloneIsolatedProfiles(profiles)
	a.cfgMu.Unlock()
	return nil
}

func cloneIsolatedProfiles(src map[string]isolated.Profile) map[string]isolated.Profile {
	out := make(map[string]isolated.Profile, len(src))
	for id, profile := range src {
		out[id] = profile.Clone()
	}
	return out
}

func (a *Adapter) isolatedProfile(id string) (isolated.Profile, bool) {
	a.cfgMu.RLock()
	profile, ok := a.profiles[id]
	a.cfgMu.RUnlock()
	profile.Paused = isolated.PausedOptions{}
	return profile.Clone(), ok
}

func (a *Adapter) IsolatedProfiles() []isolated.Profile {
	a.cfgMu.RLock()
	profiles := make([]isolated.Profile, 0, len(a.profiles))
	for _, profile := range a.profiles {
		profiles = append(profiles, profile.Clone())
	}
	a.cfgMu.RUnlock()
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })
	return profiles
}

func (a *Adapter) UpdateIsolatedProfile(profile isolated.Profile) (int, error) {
	if err := profile.Validate(); err != nil {
		return 0, err
	}

	a.cfgMu.Lock()
	current, ok := a.profiles[profile.ID]
	if !ok {
		a.cfgMu.Unlock()
		return 0, fmt.Errorf("isolated agent profile not found: %s", profile.ID)
	}
	profile.Name = current.Name
	profiles := cloneIsolatedProfiles(a.profiles)
	profiles[profile.ID] = profile.Clone()
	list := make([]isolated.Profile, 0, len(profiles))
	for _, item := range profiles {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	if a.profilesFile == "" {
		a.cfgMu.Unlock()
		return 0, errors.New("isolated profile storage is unavailable")
	}
	if err := writeIsolatedProfiles(a.profilesFile, list); err != nil {
		a.cfgMu.Unlock()
		return 0, err
	}
	a.profiles = profiles
	if a.profileEpoch == nil {
		a.profileEpoch = make(map[string]uint64)
	}
	a.profileEpoch[profile.ID]++
	a.cfgMu.Unlock()

	return a.EvictAgent(profile.ID, true), nil
}

func writeIsolatedProfiles(file string, profiles []isolated.Profile) error {
	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".isolated-agents-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, file); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (a *Adapter) spawnIsolated(ctx context.Context, req actor.RunRequest, wantPrivacy bool) (_ *connClient, err error) {
	ctx, release, err := a.beginGuest(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	plan, err := a.prepareIsolation(ctx, req.Tenant, req.Agent)
	if err != nil {
		return nil, err
	}
	if req.Profile != "" {
		if req.IsolationRevision != plan.revision {
			return nil, errors.New("隔离配置已变化，请重新授权")
		}
		if plan.profile.Credential != "" && plan.secret == "" {
			return nil, errors.New("请先在设置的 ACP 代理中配置独立凭据")
		}
	} else if req.Files != nil || req.Prompt != "" || req.FreshSessionPrompt != "" {
		return nil, tenant.ErrForbidden
	} else {
		// A capability probe cannot spend the user's key or open a tunnel.
		plan.secret, plan.profile.SOCKS, plan.profile.Hosts = "", "", nil
	}
	stderr := newTailBuffer(maxACPStderrBytes)
	session, err := isolated.Open(ctx, plan.profile, req.Files, plan.secret, stderr)
	if err != nil {
		return nil, fmt.Errorf("启动隔离代理失败: %w (%.512s)", err, stderr.String())
	}
	c := &connClient{adapter: a, tc: req.Tenant, agent: req.Agent, threadID: req.ThreadID, cwd: runner.Workdir,
		guest: session, releaseGuest: release, stdin: session, stdout: session, stderrBuf: stderr, privacyActive: wantPrivacy, meta: &actor.AgentMeta{AgentID: req.Agent.ID}}
	c.alive.Store(true)
	c.touch()
	c.rpc = sdk.NewClientSideConnection(c, session, session)
	return c.initialize(ctx, req, sdk.ClientCapabilities{Plan: &sdk.PlanCapabilities{}})
}

func (s *AgentAuth) isolatedState(tc *tenant.Context, ag *store.AgentRecord) (string, string, bool) {
	p, ok := s.adapter.isolatedProfile(ag.ID)
	if !ok || !tc.IsAdmin() {
		return "unknown", "隔离运行环境未配置", false
	}
	if p.Credential == "" {
		return "noAuthRequired", "隔离运行", false
	}
	if s.extraSecrets(tc, ag)[p.Credential] == "" {
		return "signedOut", "隔离代理需要独立凭据", true
	}
	return "configured", "已保存独立凭据", true
}

func (s *AgentAuth) isolatedAuth(tc *tenant.Context, ag *store.AgentRecord, logout bool) (AuthFlowState, error) {
	p, ok := s.adapter.isolatedProfile(ag.ID)
	if !ok || !tc.IsAdmin() || p.Credential == "" || !s.writable(tc) {
		return AuthFlowState{}, ErrAuthUnsupported
	}
	return s.run(tc, ag, func(ctx context.Context, f *authFlow) error {
		if logout {
			err := os.Remove(s.credentialsPath(tc, ag))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		f.waitFor(AuthInteraction{Type: "credentials", Fields: []AuthField{{Name: p.Credential, Label: p.Credential}}})
		input, err := f.input(ctx)
		if err != nil {
			return err
		}
		defer clear(input.Values)
		value := strings.TrimSpace(input.Values[p.Credential])
		if value == "" || len(value) > 16384 || strings.ContainsAny(value, "\r\n\x00") {
			return ErrAuthInput
		}
		return s.saveSecrets(tc, ag, map[string]string{p.Credential: value})
	})
}
