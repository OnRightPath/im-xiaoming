package acp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type turnTrack struct {
	done             chan struct{}
	lifecycle        turnLifecycle
	mu               sync.Mutex
	req              actor.RunRequest
	agyHasText       bool
	agyDenied        bool
	agyExpired       bool
	planToolCalls    map[string]string
	lastPlan         []sdk.PlanEntry
	codexPlan        *codexPlanStream
	contextUsed      int64
	contextSize      int64
	costUSD          float64
	costBaseUSD      float64
	costBaseMissing  bool
	costReported     bool
	tokenBaseInput   int64
	tokenBaseOutput  int64
	tokenBaseCached  int64
	tokenBaseMissing bool
}

func (t *turnTrack) snapshot() *actor.RunResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	return &actor.RunResult{
		CostUSD: t.costUSD, CostReported: t.costReported,
		ContextUsed: t.contextUsed, ContextSize: t.contextSize,
	}
}

type connClient struct {
	// callbackMu pins the owner of host requests and stream events while an
	// idle process changes threads. Never wait for callbacks under Adapter.mu.
	callbackMu      sync.RWMutex
	nativeMu        sync.Mutex
	born            time.Time
	pinned          bool // configuration rejected before prompt, keep only for same thread
	retired         bool // protected by Adapter.mu
	profile         actor.Profile
	supportsClose   bool
	previousSession string
	owners          map[string]string // ACP session ID -> local thread, exclusive lease only
	pendingCommands map[sdk.SessionId][]actor.SlashCommand

	guest                 *isolated.Session
	releaseGuest          func()
	closeOnce             sync.Once
	authBinding           string
	configHash            string
	adapter               *Adapter
	tc                    *tenant.Context
	ownerUserID           int64
	agent                 *store.AgentRecord
	threadID              string
	noHostTools           bool
	cwd                   string
	cmd                   *exec.Cmd
	stdin                 io.WriteCloser
	stdout                io.Closer
	stderrBuf             *tailBuffer
	pipeCloseOnce         sync.Once
	rpc                   *sdk.ClientSideConnection
	nativeToken           string
	sandboxed             bool
	supportsResume        bool
	supportsLoad          bool
	mcpCapHTTP            bool
	mcpCapSSE             bool
	protocolVersion       int
	agentInfoName         string
	agentInfoVersion      string
	advertisedAuthMethods []sdk.AuthMethod
	alive                 atomic.Bool
	lastUsed              atomic.Int64
	inFlight              atomic.Int32

	procMu    sync.Mutex
	reaped    bool
	waitErr   error
	killTimer *time.Timer
	waitDone  chan struct{}

	stateMu              sync.RWMutex
	acpSessionID         string
	appliedMode          string
	appliedModel         string
	appliedEffort        string
	sessionCostUSD       float64
	sessionCostMissing   bool
	sessionInputTokens   int64
	sessionOutputTokens  int64
	sessionCachedTokens  int64
	sessionTokensMissing bool
	turn                 *turnTrack
	sessionWork          sessionWork
	meta                 *actor.AgentMeta
	commandsReady        chan struct{}

	termMu                   sync.Mutex
	termClosed               bool
	terminals                map[string]*acpTerm
	onBeforeRegisterTerminal func()
}

func (c *connClient) touch() {
	c.lastUsed.Store(time.Now().UnixNano())
}

func (c *connClient) appliedConfig() (mode, model, effort string) {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.appliedMode, c.appliedModel, c.appliedEffort
}

func (c *connClient) setAppliedMode(v string) {
	c.stateMu.Lock()
	c.appliedMode = v
	if c.meta != nil {
		c.meta.CurrentMode = v
	}
	c.stateMu.Unlock()
}

func (c *connClient) setAppliedModel(v string) {
	c.stateMu.Lock()
	c.appliedModel = v
	c.stateMu.Unlock()
}

func (c *connClient) setAppliedEffort(v string) {
	c.stateMu.Lock()
	c.appliedEffort = v
	c.stateMu.Unlock()
}

func (c *connClient) updateConfigOptionCurrentValue(id, value string) {
	if id == "" {
		return
	}
	c.stateMu.Lock()
	if c.meta != nil && len(c.meta.ConfigOptions) > 0 {
		updated := make([]actor.ConfigOption, len(c.meta.ConfigOptions))
		copy(updated, c.meta.ConfigOptions)
		changed := false
		for i := range updated {
			if updated[i].ID == id {
				updated[i].CurrentValue = value
				changed = true
				break
			}
		}
		if changed {
			c.meta.ConfigOptions = updated
		}
	}
	c.stateMu.Unlock()
}

func (c *connClient) isAlive() bool {
	if !c.alive.Load() || c.rpc == nil {
		return false
	}
	select {
	case <-c.rpc.Done():
		c.alive.Store(false)
		return false
	default:
		return true
	}
}

func (c *connClient) sessionIDValue() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.acpSessionID
}

func (c *connClient) snapshotMeta() *actor.AgentMeta {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.meta == nil {
		agentID := ""
		if c.agent != nil {
			agentID = c.agent.ID
		}
		return &actor.AgentMeta{AgentID: agentID}
	}
	cp := *c.meta
	cp.Modes = append([]actor.OptionChoice(nil), c.meta.Modes...)
	cp.ConfigOptions = append([]actor.ConfigOption(nil), c.meta.ConfigOptions...)
	cp.Commands = slices.Clone(c.meta.Commands)
	return &cp
}

func (c *connClient) beginTurn(req actor.RunRequest) *turnTrack {
	t := &turnTrack{req: req, done: make(chan struct{})}
	if useCodexPlan(req) {
		t.codexPlan = &codexPlanStream{}
	}
	c.stateMu.Lock()
	t.costBaseUSD = c.sessionCostUSD
	t.costBaseMissing = c.sessionCostMissing
	t.tokenBaseInput = c.sessionInputTokens
	t.tokenBaseOutput = c.sessionOutputTokens
	t.tokenBaseCached = c.sessionCachedTokens
	t.tokenBaseMissing = c.sessionTokensMissing
	c.sessionCostMissing = true
	c.sessionTokensMissing = true
	t.lifecycle.work = c.sessionWork.goalSnapshot()
	c.turn = t
	c.stateMu.Unlock()
	return t
}

func (c *connClient) flushStream() {
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if t == nil {
		return
	}
	if t.codexPlan != nil {
		c.emitMessageText(t, t.codexPlan.flush())
	}
}

func (c *connClient) endTurn() {
	c.stateMu.Lock()
	if c.turn != nil && c.turn.done != nil {
		close(c.turn.done)
	}
	c.turn = nil
	c.stateMu.Unlock()
}

// Both load and new return session-specific defaults. Never carry settings
// from a previous session on the same subprocess into the new one.
func (c *connClient) installSession(sid string, modeState *sdk.SessionModeState, options []sdk.SessionConfigOption, resumed bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.meta.Commands = c.pendingCommands[sdk.SessionId(sid)]
	c.pendingCommands = nil
	if c.meta.Commands != nil && c.commandsReady != nil {
		close(c.commandsReady)
		c.commandsReady = nil
	}
	c.meta.Modes = nil
	c.meta.CurrentMode = ""
	c.meta.ConfigOptions = nil
	c.acpSessionID = sid
	c.sessionWork = sessionWork{}
	c.appliedMode = ""
	c.appliedModel = ""
	c.appliedEffort = ""
	c.sessionCostUSD = 0
	c.sessionCostMissing = resumed
	c.sessionInputTokens = 0
	c.sessionOutputTokens = 0
	c.sessionCachedTokens = 0
	c.sessionTokensMissing = resumed
	if modeState != nil {
		c.meta.CurrentMode = string(modeState.CurrentModeId)
		c.appliedMode = c.meta.CurrentMode
		modes := make([]actor.OptionChoice, 0, len(modeState.AvailableModes))
		for _, m := range modeState.AvailableModes {
			desc := ""
			if m.Description != nil {
				desc = *m.Description
			}
			modes = append(modes, actor.OptionChoice{Value: string(m.Id), Name: m.Name, Description: desc})
		}
		c.meta.Modes = modes
	}
	if len(options) > 0 {
		c.applyConfigOptionsLocked(extractConfigOptions(options))
	}
}

func (c *connClient) applyConfigOptionsLocked(options []actor.ConfigOption) {
	if c.meta == nil {
		return
	}
	c.meta.ConfigOptions = options
	if modelID := findModelConfigOptionID(c.meta); modelID != "" {
		if liveModel := findConfigOptionCurrentValue(c.meta, modelID); liveModel != "" {
			c.appliedModel = liveModel
		}
	}
	if effortID := findEffortConfigOptionID(c.meta); effortID != "" {
		if liveEffort := findConfigOptionCurrentValue(c.meta, effortID); liveEffort != "" {
			c.appliedEffort = liveEffort
		}
	}
}

func extractConfigOptions(opts []sdk.SessionConfigOption) []actor.ConfigOption {
	var out []actor.ConfigOption
	for _, o := range opts {
		if o.Select == nil {
			continue
		}
		s := o.Select
		co := actor.ConfigOption{
			ID:           string(s.Id),
			Name:         s.Name,
			CurrentValue: string(s.CurrentValue),
		}
		if s.Category != nil {
			co.Category = string(*s.Category)
		}
		if s.Options.Ungrouped != nil {
			for _, item := range *s.Options.Ungrouped {
				desc := ""
				if item.Description != nil {
					desc = *item.Description
				}
				co.Options = append(co.Options, actor.OptionChoice{
					Value:       string(item.Value),
					Name:        item.Name,
					Description: desc,
				})
			}
		} else if s.Options.Grouped != nil {
			for _, grp := range *s.Options.Grouped {
				for _, item := range grp.Options {
					desc := ""
					if item.Description != nil {
						desc = *item.Description
					}
					co.Options = append(co.Options, actor.OptionChoice{
						Value:       string(item.Value),
						Name:        item.Name,
						Description: desc,
					})
				}
			}
		}
		out = append(out, co)
	}
	return out
}

func (c *connClient) policyUserID() int64 {
	if c == nil {
		return 0
	}
	if c.ownerUserID > 0 {
		return c.ownerUserID
	}
	if c.tc != nil {
		return c.tc.UserID
	}
	return 0
}

func (c *connClient) hostToolsEnabled() bool {
	return c != nil && !c.noHostTools && !c.agent.IsIsolated()
}

func (c *connClient) sessionMCPServers() []sdk.McpServer {
	c.nativeMu.Lock()
	defer c.nativeMu.Unlock()
	if !c.hostToolsEnabled() {
		return []sdk.McpServer{}
	}
	var servers []sdk.McpServer
	if c != nil && c.adapter != nil && c.adapter.controlStore() != nil {
		agentID := ""
		if c.agent != nil {
			agentID = c.agent.ID
		}
		if list, err := c.adapter.controlStore().ListMCPServersForAgent(agentID); err == nil {
			servers = make([]sdk.McpServer, 0, len(list)+1)
			for _, m := range list {
				if m == nil || !m.Enabled || (c.nativeToken != "" && m.ID == "im-xiaoming") {
					continue
				}
				switch strings.ToLower(strings.TrimSpace(m.Transport)) {
				case "http":
					if !c.mcpCapHTTP || strings.TrimSpace(m.URL) == "" {
						continue
					}
					servers = append(servers, sdk.McpServer{
						Http: &sdk.McpServerHttpInline{
							Type:    "http",
							Name:    m.ID,
							Url:     m.URL,
							Headers: mapToACPHeaders(m.Headers),
						},
					})
				case "sse":
					if !c.mcpCapSSE || strings.TrimSpace(m.URL) == "" {
						continue
					}
					servers = append(servers, sdk.McpServer{
						Sse: &sdk.McpServerSseInline{
							Type:    "sse",
							Name:    m.ID,
							Url:     m.URL,
							Headers: mapToACPHeaders(m.Headers),
						},
					})
				default:
					if strings.TrimSpace(m.Command) == "" {
						continue
					}
					args := m.Args
					if args == nil {
						args = []string{}
					}
					servers = append(servers, sdk.McpServer{
						Stdio: &sdk.McpServerStdio{
							Name:    m.ID,
							Command: m.Command,
							Args:    args,
							Env:     mapToACPEnv(m.Env),
						},
					})
				}
			}
		}
	} else {
		servers = defaultMCPServers()
	}
	if servers == nil {
		servers = []sdk.McpServer{}
	}
	if c.nativeToken != "" && c.adapter != nil && c.adapter.nativeBroker != nil {
		sock := c.adapter.nativeBroker.SocketPath()
		if self, err := os.Executable(); err == nil && sock != "" {
			servers = append(servers, sdk.McpServer{Stdio: &sdk.McpServerStdio{
				Name: "im-xiaoming", Command: self, Args: []string{"native-mcp"},
				Env: []sdk.EnvVariable{{Name: "IM_XIAOMING_NATIVE_SOCK", Value: sock}, {Name: "IM_XIAOMING_NATIVE_TOKEN", Value: c.nativeToken}},
			}})
		}
	}
	return servers
}

func mapToACPEnv(m map[string]string) []sdk.EnvVariable {
	if len(m) == 0 {
		return []sdk.EnvVariable{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]sdk.EnvVariable, 0, len(keys))
	for _, k := range keys {
		out = append(out, sdk.EnvVariable{Name: k, Value: m[k]})
	}
	return out
}

func mapToACPHeaders(m map[string]string) []sdk.HttpHeader {
	if len(m) == 0 {
		return []sdk.HttpHeader{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]sdk.HttpHeader, 0, len(keys))
	for _, k := range keys {
		out = append(out, sdk.HttpHeader{Name: k, Value: m[k]})
	}
	return out
}

func defaultMCPServers() []sdk.McpServer {
	home, _ := os.UserHomeDir()
	sePath := filepath.Join(home, ".dsh", "plugins", "self-evolve", "dist", "adapters", "mcp-server.js")
	if _, err := os.Stat(sePath); err == nil {
		return []sdk.McpServer{
			{
				Stdio: &sdk.McpServerStdio{
					Name:    "self-evolve",
					Command: "node",
					Args:    []string{sePath},
					Env: []sdk.EnvVariable{
						{Name: "SELF_EVOLVE_HOME", Value: filepath.Join(home, ".dsh", "self-evolve")},
					},
				},
			},
		}
	}
	return []sdk.McpServer{}
}

func (c *connClient) closePipes() {
	c.pipeCloseOnce.Do(func() {
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
	})
}

func (c *connClient) watchCancel(ctx context.Context, grace time.Duration, onTimeout func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		if grace > 0 {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
			}
		}
		if onTimeout != nil {
			onTimeout()
		} else {
			c.close()
		}
	}()
	return func() { close(done) }
}

func (c *connClient) close() { c.closeOnce.Do(c.shutdown) }

func (c *connClient) shutdown() {
	c.alive.Store(false)
	c.closePipes()
	if c.releaseGuest != nil {
		c.releaseGuest()
	}

	c.termMu.Lock()
	c.termClosed = true
	terms := make([]*acpTerm, 0, len(c.terminals))
	for id, t := range c.terminals {
		terms = append(terms, t)
		delete(c.terminals, id)
	}
	c.termMu.Unlock()
	for _, t := range terms {
		t.kill()
	}

	c.procMu.Lock()
	var pid int
	if !c.reaped && c.cmd != nil && c.cmd.Process != nil {
		pid = c.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		c.killTimer = time.AfterFunc(800*time.Millisecond, func() {
			c.procMu.Lock()
			defer c.procMu.Unlock()
			if !c.reaped {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		})
	}
	c.procMu.Unlock()

	if c.waitDone != nil {
		select {
		case <-c.waitDone:
		case <-time.After(3 * time.Second):
			c.procMu.Lock()
			if !c.reaped && pid > 0 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
			c.procMu.Unlock()
			select {
			case <-c.waitDone:
			case <-time.After(1 * time.Second):
			}
		}
	}
	for _, t := range terms {
		select {
		case <-t.done:
		case <-time.After(2 * time.Second):
		}
	}

	c.revokeNative()
}
