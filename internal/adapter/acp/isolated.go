package acp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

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
	memory := 0
	if profile, ok := a.isolatedProfile(req.Agent.SandboxID()); ok && profile.KVM != nil {
		memory = runner.LightMiB
		if req.Profile == actor.ProfileChat {
			if req.Guest == nil || !runner.ValidMemory(req.Guest.Launch.MemoryMiB) || req.Guest.Launch.MemoryMiB > profile.KVM.MemoryMiB {
				return nil, nil, tenant.ErrForbidden
			}
			memory = req.Guest.Launch.MemoryMiB
		}
	}
	progress := func(string) {}
	if req.Guest != nil && req.Guest.Progress != nil {
		progress = req.Guest.Progress
	}
	var free func()
	for {
		var err error
		free, err = a.guestSlots.reserve(ctx, memory, req.Profile != actor.ProfileChat, progress)
		if err != nil {
			return nil, nil, err
		}
		if req.Guest == nil || req.Guest.Reserve == nil {
			break
		}
		progress("检查共享目录")
		wait, err := req.Guest.Reserve(ctx)
		if err == nil && wait == nil {
			break
		}
		free()
		if err != nil {
			return nil, nil, err
		}
		progress("等待目录释放")
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-wait:
		}
	}
	if req.Guest != nil && req.Guest.RetainBudget != nil {
		req.Guest.RetainBudget(free)
		free = nil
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
		if free != nil {
			free()
		}
	}), nil
}

// Revision and spawn use the same snapshot function. The credential digest is
// process-local and never included in an approval, journal or runner frame.
func (a *Adapter) IsolationTarget(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (actor.IsolationTarget, error) {
	plan, err := a.prepareIsolation(ctx, tc, ag, false)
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
	target := actor.IsolationTarget{Revision: plan.revision, Remote: plan.profile.SSH, Image: plan.profile.Image, Hosts: hosts}
	if machine := plan.profile.KVM; machine != nil {
		config, err := json.Marshal(plan.profile)
		if err != nil {
			return actor.IsolationTarget{}, err
		}
		target.ProfileKey = fmt.Sprintf("%x", sha256.Sum256(config))
		target.MemoryMiB = machine.MemoryMiB
		for _, project := range machine.Projects {
			target.Projects = append(target.Projects, actor.IsolationProject{ID: project.ID, Root: project.Root, Trees: project.Trees})
		}
	}
	return target, nil
}

func (a *Adapter) prepareIsolation(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, probe bool) (isolatedLaunch, error) {
	var plan isolatedLaunch
	if tc == nil || !tc.IsAdmin() || ag == nil || !ag.Enabled || !ag.AdminOnly || ag.Backend != "isolated" || ag.SandboxID() == "" || !strings.HasPrefix(ag.ID, "isolated-") || len(ag.Env) > 0 || len(ag.Args) > 0 || !tc.AllowsAgent(ag.ID) {
		return plan, tenant.ErrForbidden
	}
	if ctrl := a.controlStore(); ctrl != nil {
		current, err := ctrl.GetAgent(ag.ID)
		if err != nil || !current.Enabled || !current.AdminOnly || current.Backend != ag.Backend || current.Command != ag.Command || current.SystemPrompt != ag.SystemPrompt || current.RelayID != ag.RelayID {
			return plan, tenant.ErrForbidden
		}
	}
	a.cfgMu.RLock()
	p, ok := a.profiles[ag.SandboxID()]
	generation := a.profileEpoch[ag.SandboxID()]
	a.cfgMu.RUnlock()
	if !ok {
		return plan, errors.New("隔离运行环境未配置")
	}
	p = p.Clone()
	p.Paused = isolated.PausedOptions{}
	if probe {
		p.Credential, p.SOCKS, p.Hosts = "", "", nil
	}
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
	if !probe && ag.RelayID != "" {
		if SandboxProvider(p) != "claude" {
			return plan, ErrRelayInvalid
		}
		relay, err := SavedRelay(a.controlStore(), "claude", ag.RelayID)
		if err != nil {
			return plan, err
		}
		if err = p.SelectClaudeHost(strings.TrimPrefix(relay.BaseURL, "https://")); err != nil {
			return plan, err
		}
		plan.secret = relay.APIKey
	} else if p.Credential != "" {
		if a.agentAuth == nil {
			return isolatedLaunch{}, errors.New("隔离凭据服务不可用")
		}
		plan.secret = a.agentAuth.extraSecrets(tc, ag)[p.Credential]
	}
	// A change during image or credential lookup invalidates the whole snapshot.
	a.mu.Lock()
	stale := a.authChanging[binding] || epoch != a.authEpoch[binding]
	a.mu.Unlock()
	a.cfgMu.RLock()
	stale = stale || generation != a.profileEpoch[ag.SandboxID()]
	a.cfgMu.RUnlock()
	if stale {
		return isolatedLaunch{}, errors.New("隔离配置已变化，请重新授权")
	}
	b, err := json.Marshal(struct {
		User                                    int64
		Profile                                 isolated.Profile
		ImageID, SystemPrompt, AgentID, RelayID string
		Generation, Epoch                       uint64
		Key                                     [32]byte
	}{tc.UserID, p, imageID, ag.SystemPrompt, ag.ID, ag.RelayID, generation, epoch, sha256.Sum256([]byte(plan.secret))})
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
	for _, profile := range profiles {
		if profile.KVM == nil {
			continue
		}
		data, err := filepath.Abs(filepath.Dir(file))
		if err != nil {
			return err
		}
		if actual, err := filepath.EvalSymlinks(data); err == nil {
			data = actual
		}
		for _, project := range profile.KVM.Projects {
			for _, root := range []string{project.Root, project.Trees} {
				if root != "" && (strings.HasPrefix(data+"/", root+"/") || strings.HasPrefix(root+"/", data+"/")) {
					return errors.New("KVM 共享目录不能与小明数据目录重叠")
				}
			}
		}
	}
	for _, p := range profiles {
		ag, err := a.controlStore().GetAgent(p.ID)
		if err == nil {
			if ag.Backend != "isolated" || !ag.AdminOnly || ag.SandboxID() != p.ID {
				return fmt.Errorf("isolated ID already in use: %s", p.ID)
			}
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		specialty := "仅在获准副本中工作，改动需在画布确认"
		if p.KVM != nil {
			specialty = "KVM 隔离运行，按授权使用项目副本、直写或独立工作树"
		}
		if err = a.controlStore().UpsertAgent(&store.AgentRecord{
			ID: p.ID, Name: p.Name, Command: "isolated:" + p.ID, Backend: "isolated", Icon: "shield",
			Specialty: specialty, AdminOnly: true, Enabled: true, Builtin: true, SortOrder: 100,
		}); err != nil {
			return err
		}
	}
	a.profilesWriteMu.Lock()
	a.cfgMu.Lock()
	a.profilesFile = file
	a.profiles = cloneIsolatedProfiles(profiles)
	a.cfgMu.Unlock()
	a.profilesWriteMu.Unlock()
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

func (a *Adapter) OverlapsShare(dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	for _, profile := range a.profiles {
		if profile.KVM == nil {
			continue
		}
		for _, project := range profile.KVM.Projects {
			for _, root := range []string{project.Root, project.Trees} {
				if root != "" && (strings.HasPrefix(dir+"/", root+"/") || strings.HasPrefix(root+"/", dir+"/")) {
					return true
				}
			}
		}
	}
	return false
}

func (a *Adapter) RecoverGuestBudget(memory int) func() {
	return a.guestSlots.recoverSlot(memory)
}

func (a *Adapter) ConfirmGuestStopped(ctx context.Context, agentID, remote, id string) error {
	profileID := agentID
	if ctrl := a.controlStore(); ctrl != nil {
		ag, err := ctrl.GetAgent(agentID)
		if err != nil {
			return err
		}
		profileID = ag.SandboxID()
	}
	profile, ok := a.isolatedProfile(profileID)
	if !ok || profile.KVM == nil || profile.SSH != remote {
		return tenant.ErrForbidden
	}
	return profile.ConfirmStopped(ctx, id)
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

	a.profilesWriteMu.Lock()
	a.cfgMu.RLock()
	current, ok := a.profiles[profile.ID]
	profilesFile := a.profilesFile
	profiles := cloneIsolatedProfiles(a.profiles)
	a.cfgMu.RUnlock()
	if !ok {
		a.profilesWriteMu.Unlock()
		return 0, fmt.Errorf("isolated agent profile not found: %s", profile.ID)
	}
	profile.Name = current.Name
	if current.KVM != nil || profile.KVM != nil {
		if current.KVM == nil || profile.SSH != current.SSH || profile.Image != current.Image || !slices.Equal(profile.Command, current.Command) {
			a.profilesWriteMu.Unlock()
			return 0, errors.New("KVM 运行位置、镜像和命令由部署清单管理")
		}
		profile.KVM = current.Clone().KVM
		if err := profile.Validate(); err != nil {
			a.profilesWriteMu.Unlock()
			return 0, err
		}
	}
	profiles[profile.ID] = profile.Clone()
	list := make([]isolated.Profile, 0, len(profiles))
	for _, item := range profiles {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	if profilesFile == "" {
		a.profilesWriteMu.Unlock()
		return 0, errors.New("isolated profile storage is unavailable")
	}
	if err := writeIsolatedProfiles(profilesFile, list); err != nil {
		a.profilesWriteMu.Unlock()
		return 0, err
	}
	a.cfgMu.Lock()
	a.profiles = profiles
	if a.profileEpoch == nil {
		a.profileEpoch = make(map[string]uint64)
	}
	a.profileEpoch[profile.ID]++
	a.cfgMu.Unlock()
	a.profilesWriteMu.Unlock()

	evicted := a.EvictAgent(profile.ID, true)
	if ctrl := a.controlStore(); ctrl != nil {
		agents, err := ctrl.ListAgents()
		if err != nil {
			return evicted, err
		}
		for _, ag := range agents {
			if ag.ID != profile.ID && ag.SandboxID() == profile.ID {
				evicted += a.EvictAgent(ag.ID, true)
			}
		}
	}
	return evicted, nil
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

func (a *Adapter) awaitGuestStop(profile isolated.Profile, id string, release func()) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &guestRun{cancel: cancel}
	a.mu.Lock()
	a.guestRuns[run] = struct{}{}
	a.mu.Unlock()
	go func() {
		defer cancel()
		defer func() {
			a.mu.Lock()
			delete(a.guestRuns, run)
			a.mu.Unlock()
		}()
		for delay := time.Second; ctx.Err() == nil; delay = min(time.Minute, delay*2) {
			attempt, stop := context.WithTimeout(ctx, 75*time.Second)
			err := profile.ConfirmStopped(attempt, id)
			stop()
			if err == nil {
				release()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}()
}

func (a *Adapter) spawnIsolated(ctx context.Context, req actor.RunRequest) (_ *connClient, err error) {
	ctx, release, err := a.beginGuest(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	plan, err := a.prepareIsolation(ctx, req.Tenant, req.Agent, req.Profile == "")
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
	} else if req.Files != nil || req.Guest != nil || req.Prompt != "" || req.FreshSessionPrompt != "" {
		return nil, tenant.ErrForbidden
	}
	stderr := newTailBuffer(maxACPStderrBytes)
	var session *isolated.Session
	if plan.profile.KVM != nil {
		launch := isolated.Invocation{Launch: runner.Launch{Resource: runner.Resource{Access: runner.Empty}, MemoryMiB: runner.LightMiB}}
		if req.Profile == actor.ProfileChat {
			if req.Guest == nil || req.Files != nil {
				return nil, tenant.ErrForbidden
			}
			launch.Launch = req.Guest.Launch
			launch.ReadFiles = req.Guest.ReadFiles
		}
		if launch.Access != runner.Shared {
			profile := plan.profile
			var launched string
			launch.OnLaunch = func(id string) { launched = id }
			free := release
			release = sync.OnceFunc(func() {
				if launched != "" && (session == nil || session.Close() != nil) {
					a.awaitGuestStop(profile, launched, free)
					return
				}
				free()
			})
		}
		launch.Check = func(current context.Context) error {
			if err := current.Err(); err != nil {
				return err
			}
			if req.Guest != nil && req.Guest.Check != nil {
				return req.Guest.Check(current)
			}
			return nil
		}
		if req.Guest != nil && req.Guest.Progress != nil {
			req.Guest.Progress("等待客机内存、启动及挂载确认")
		}
		session, err = plan.profile.OpenGuest(ctx, launch, plan.secret, stderr)
		if req.Guest != nil && req.Guest.Progress != nil {
			req.Guest.Progress("")
		}
	} else {
		if req.Guest != nil {
			return nil, tenant.ErrForbidden
		}
		session, err = isolated.Open(ctx, plan.profile, req.Files, plan.secret, stderr)
	}
	if err != nil {
		return nil, fmt.Errorf("启动隔离代理失败: %w (%s)", err, truncateUTF8Tail(strings.TrimSpace(stderr.String()), 512))
	}
	c := &connClient{adapter: a, tc: req.Tenant, agent: req.Agent, threadID: req.ThreadID, cwd: runner.Workdir,
		guest: session, releaseGuest: release, stdin: session, stdout: session, stderrBuf: stderr, meta: &actor.AgentMeta{AgentID: req.Agent.ID}}
	c.alive.Store(true)
	if req.Guest != nil && req.Guest.Stopped != nil {
		c.releaseGuest = func() {
			if session.Close() == nil {
				req.Guest.Stopped()
			}
			release()
		}
	}
	c.touch()
	c.rpc = sdk.NewClientSideConnection(sessionCallbacks{c}, session, session)
	return c.initialize(ctx, req, sdk.ClientCapabilities{Plan: &sdk.PlanCapabilities{}})
}

func (s *AgentAuth) isolatedState(tc *tenant.Context, ag *store.AgentRecord) (string, string, bool) {
	p, ok := s.adapter.isolatedProfile(ag.SandboxID())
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
	p, ok := s.adapter.isolatedProfile(ag.SandboxID())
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
