package acp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

// AgentRuntimeStats summarizes live connection pool usage and last error for one agent.
type AgentRuntimeStats struct {
	ActiveConns   int    `json:"activeConns"`
	InFlightConns int    `json:"inFlightConns"`
	LastError     string `json:"lastError,omitempty"`
}

// AgentTestResult reports a live non-persistent connectivity and capability probe of an ACP agent.
type AgentTestResult struct {
	OK                  bool                 `json:"ok"`
	CommandFound        bool                 `json:"commandFound"`
	ResolvedCommand     string               `json:"resolvedCommand,omitempty"`
	Reachable           bool                 `json:"reachable"`
	AuthRequired        bool                 `json:"authRequired,omitempty"`
	LatencyMs           int64                `json:"latencyMs"`
	ProtocolVersion     int                  `json:"protocolVersion,omitempty"`
	AgentName           string               `json:"agentName,omitempty"`
	AgentVersion        string               `json:"agentVersion,omitempty"`
	SupportsLoadSession bool                 `json:"supportsLoadSession,omitempty"`
	SupportsMCPHttp     bool                 `json:"supportsMcpHttp,omitempty"`
	SupportsMCPSse      bool                 `json:"supportsMcpSse,omitempty"`
	AuthMethods         []AuthMethod         `json:"authMethods,omitempty"`
	Modes               []actor.OptionChoice `json:"modes,omitempty"`
	Models              []actor.OptionChoice `json:"models,omitempty"`
	Efforts             []actor.OptionChoice `json:"efforts,omitempty"`
	Commands            []actor.SlashCommand `json:"commands,omitempty"`
	Stderr              string               `json:"stderr,omitempty"`
	Error               string               `json:"error,omitempty"`
}

func (a *Adapter) SetControlStore(ctrl *store.ControlStore) {
	if a == nil {
		return
	}
	a.cfgMu.Lock()
	a.control = ctrl
	a.cfgMu.Unlock()
}

func (a *Adapter) controlStore() *store.ControlStore {
	if a == nil {
		return nil
	}
	a.cfgMu.RLock()
	ctrl := a.control
	a.cfgMu.RUnlock()
	return ctrl
}

func (a *Adapter) recordAgentError(agentID string, err error) {
	if a == nil || agentID == "" || err == nil {
		return
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	a.mu.Lock()
	if a.lastErrors == nil {
		a.lastErrors = make(map[string]string)
	}
	a.lastErrors[agentID] = msg
	a.mu.Unlock()
}

func (a *Adapter) clearAgentError(agentID string) {
	if a == nil || agentID == "" {
		return
	}
	a.mu.Lock()
	delete(a.lastErrors, agentID)
	a.mu.Unlock()
}

// AgentPoolStats returns per-agent live connection counts and the most recent launch/probe error.
func (a *Adapter) AgentPoolStats() map[string]AgentRuntimeStats {
	out := make(map[string]AgentRuntimeStats)
	if a == nil {
		return out
	}
	a.mu.Lock()
	for k, c := range a.conns {
		if c == nil {
			continue
		}
		st := out[k.agentID]
		st.ActiveConns++
		if c.inFlight.Load() > 0 {
			st.InFlightConns++
		}
		out[k.agentID] = st
	}
	for id, errMsg := range a.lastErrors {
		st := out[id]
		st.LastError = errMsg
		out[id] = st
	}
	a.mu.Unlock()
	return out
}

// EvictAgent clears cached metadata for agentID and closes its pooled connections.
// When includeInFlight is false, active turns finish gracefully and only idle connections are closed;
// config-hash matching ensures in-flight connections are still replaced on the next turn.
// When includeInFlight is true (e.g., agent deleted or admin force-restart), all connections are terminated immediately.
func (a *Adapter) EvictAgent(agentID string, includeInFlight bool) int {
	if a == nil || strings.TrimSpace(agentID) == "" {
		return 0
	}
	target := strings.TrimSpace(agentID)
	a.mu.Lock()
	if includeInFlight {
		for run := range a.guestRuns {
			if run.agentID == target {
				run.cancel()
			}
		}
	}
	var evicted []*connClient
	for k, c := range a.conns {
		if k.agentID != target {
			continue
		}
		if c == nil {
			delete(a.conns, k)
			continue
		}
		if !includeInFlight && c.inFlight.Load() > 0 {
			continue
		}
		evicted = append(evicted, c)
		delete(a.conns, k)
	}
	for mk := range a.metaCache {
		id, _, _ := strings.Cut(mk, "\x00")
		if id == target {
			delete(a.metaCache, mk)
		}
	}
	delete(a.lastErrors, target)
	a.mu.Unlock()

	for _, c := range evicted {
		if includeInFlight && a.policy != nil && c.tc != nil {
			a.policy.CancelThreadApprovals(c.tc.UserID, c.threadID)
		}
		c.close()
	}
	return len(evicted)
}

// computeConnConfigHash computes a stable fingerprint of an agent's runtime launch configuration
// and active MCP server bindings so any config edit automatically invalidates stale pooled processes.
func (a *Adapter) computeConnConfigHash(ag *store.AgentRecord) string {
	if ag == nil {
		return ""
	}
	h := sha256.New()
	writeKV := func(label, val string) {
		_, _ = h.Write([]byte(label))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(val))
		_, _ = h.Write([]byte{0})
	}
	writeKV("cmd", ag.Command)
	writeKV("backend", ag.Backend)
	if ag.RelayID != "" {
		writeKV("relay", ag.RelayID)
		if relay, err := SavedRelay(a.controlStore(), "claude", ag.RelayID); err == nil {
			writeKV("url", relay.BaseURL)
			writeKV("key", relay.APIKey)
		}
	}
	for _, arg := range ag.Args {
		writeKV("arg", arg)
	}
	if len(ag.Env) > 0 {
		keys := make([]string, 0, len(ag.Env))
		for k := range ag.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			writeKV("env:"+k, ag.Env[k])
		}
	}
	if ctrl := a.controlStore(); ctrl != nil {
		if mcps, err := ctrl.ListMCPServersForAgent(ag.ID); err == nil {
			for _, m := range mcps {
				raw, _ := json.Marshal(struct {
					ID        string
					Name      string
					Transport string
					Command   string
					Args      []string
					URL       string
					Headers   map[string]string
					Env       map[string]string
				}{
					ID: m.ID, Name: m.Name, Transport: m.Transport,
					Command: m.Command, Args: m.Args, URL: m.URL,
					Headers: m.Headers, Env: m.Env,
				})
				_, _ = h.Write([]byte("mcp:"))
				_, _ = h.Write(raw)
				_, _ = h.Write([]byte{0})
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestAgent runs a bounded, non-pooled connectivity and capability test against ag (which may be
// an unsaved draft or a disabled agent) and returns structured diagnostics including stderr tail.
func (a *Adapter) TestAgent(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, cwd string) *AgentTestResult {
	start := time.Now()
	res := &AgentTestResult{}
	if ag == nil || strings.TrimSpace(ag.Command) == "" {
		res.Error = "缺少可执行命令路径"
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}
	resolved, found := ResolveExecutable(ag.Command)
	if ag.IsIsolated() {
		_, found = a.isolatedProfile(ag.SandboxID())
		resolved = ag.Command
	}
	res.CommandFound = found
	res.ResolvedCommand = resolved
	if !found {
		res.Error = fmt.Sprintf("未在宿主机找到可执行命令：%s", ag.Command)
		res.LatencyMs = time.Since(start).Milliseconds()
		if ag.ID != "" {
			a.recordAgentError(ag.ID, errors.New(res.Error))
		}
		return res
	}
	if tc == nil {
		res.Error = tenant.ErrUnauthenticated.Error()
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	timeout := 20 * time.Second
	if profile, ok := a.isolatedProfile(ag.SandboxID()); ok && profile.KVM != nil {
		timeout = 90 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := actor.RunRequest{
		Tenant:   tc,
		ThreadID: "probe-test-" + ag.ID,
		Agent:    ag,
		CWD:      cwd,
	}
	c, err := a.spawnConn(probeCtx, req, false)
	if err != nil {
		res.Error = err.Error()
		res.LatencyMs = time.Since(start).Milliseconds()
		if ag.ID != "" {
			a.recordAgentError(ag.ID, err)
		}
		return res
	}
	defer c.close()

	res.Reachable = true
	res.ProtocolVersion = c.protocolVersion
	res.AgentName = c.agentInfoName
	res.AgentVersion = c.agentInfoVersion
	res.SupportsLoadSession = c.supportsLoad
	res.SupportsMCPHttp = c.mcpCapHTTP
	res.SupportsMCPSse = c.mcpCapSSE
	for _, m := range c.advertisedAuthMethods {
		switch {
		case m.Agent != nil:
			res.AuthMethods = append(res.AuthMethods, AuthMethod{ID: m.Agent.Id, Name: m.Agent.Name})
		case m.Terminal != nil:
			res.AuthMethods = append(res.AuthMethods, AuthMethod{ID: m.Terminal.Id, Name: m.Terminal.Name})
		case m.EnvVar != nil:
			res.AuthMethods = append(res.AuthMethods, AuthMethod{ID: m.EnvVar.Id, Name: m.EnvVar.Name})
		}
	}

	_, _, sessErr := c.ensureSession(probeCtx, req)
	if c.stderrBuf != nil {
		if tail := strings.TrimSpace(c.stderrBuf.String()); tail != "" {
			if len(tail) > 2048 {
				tail = tail[len(tail)-2048:]
			}
			res.Stderr = tail
		}
	}
	if sessErr != nil {
		var reqErr *sdk.RequestError
		if errors.As(sessErr, &reqErr) && reqErr.Code == -32000 {
			res.AuthRequired = true
			res.Error = "代理进程已连通，但尚未完成账号登录授权"
		} else {
			res.Error = sessErr.Error()
		}
		res.LatencyMs = time.Since(start).Milliseconds()
		if ag.ID != "" && !res.AuthRequired {
			a.recordAgentError(ag.ID, sessErr)
		}
		return res
	}

	meta := c.snapshotMeta()
	res.OK = true
	res.Modes = meta.Modes
	res.Commands = meta.Commands
	if modelID := findModelConfigOptionID(meta); modelID != "" {
		for _, opt := range meta.ConfigOptions {
			if opt.ID == modelID {
				res.Models = opt.Options
				break
			}
		}
	}
	if effortID := findEffortConfigOptionID(meta); effortID != "" {
		for _, opt := range meta.ConfigOptions {
			if opt.ID == effortID {
				res.Efforts = opt.Options
				break
			}
		}
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	if ag.ID != "" {
		a.clearAgentError(ag.ID)
	}
	return res
}
