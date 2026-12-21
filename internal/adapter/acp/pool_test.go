package acp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func leasedSession(t *testing.T, a *Adapter, req actor.RunRequest) (*connClient, string, func()) {
	t.Helper()
	l, err := a.prepareLaunch(t.Context(), req)
	require.NoError(t, err)
	c, sid, _, err := a.openSession(t.Context(), req, l, false)
	require.NoError(t, err)
	return c, sid, func() { a.release(l.key, c, true) }
}

func TestIdleProcessHandoffPinsEveryCallbackToTheCurrentSession(t *testing.T) {
	tc := testAdminTenant(t)
	ag := helperAgentRecord("generic", "config-reject")
	broker, err := native.NewBroker(filepath.Join(t.TempDir(), "n.sock"))
	require.NoError(t, err)
	defer broker.Close()
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	a.SetNativeBroker(broker)
	a.SetNativeService(automaticNativeService{})
	defer a.CloseAll()
	req := actor.RunRequest{Agent: ag, Tenant: tc, ThreadID: "a", CWD: tc.WorkspaceRoot, Profile: actor.ProfileChat}
	first, sidA, finish := leasedSession(t, a, req)
	tokenA := first.nativeToken
	require.NotEmpty(t, tokenA)
	first.stateMu.Lock()
	first.meta.Commands = []actor.SlashCommand{{Name: "only-a"}}
	first.sessionCostUSD = 42
	first.sessionInputTokens = 123
	first.stateMu.Unlock()
	finish()

	var text strings.Builder
	b := req
	b.ThreadID = "b"
	b.WorkspaceID = "other"
	b.CWD = t.TempDir()
	b.OnEvent = func(event actor.StreamEvent) {
		if event.Type == "text_delta" {
			text.WriteString(event.Data.(map[string]string)["text"])
		}
	}
	next, sidB, endB := leasedSession(t, a, b)
	require.Same(t, first, next)
	require.NotEqual(t, sidA, sidB)
	require.NotEqual(t, tokenA, next.nativeToken)
	require.Empty(t, next.snapshotMeta().Commands)
	turn := next.beginTurn(b)
	require.Zero(t, turn.costBaseUSD)
	require.Zero(t, turn.tokenBaseInput)
	callbacks := sessionCallbacks{next}
	for _, id := range []sdk.SessionId{"", sdk.SessionId(sidA)} {
		require.NoError(t, callbacks.SessionUpdate(t.Context(), sdk.SessionNotification{SessionId: id, Update: sdk.UpdateAgentMessageText("old")}))
		_, err := callbacks.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{SessionId: id, Path: "check", Content: "bad"})
		require.ErrorIs(t, err, tenant.ErrForbidden)
		_, err = callbacks.RequestPermission(t.Context(), sdk.RequestPermissionRequest{SessionId: id})
		require.ErrorIs(t, err, tenant.ErrForbidden)
		_, err = callbacks.CreateTerminal(t.Context(), sdk.CreateTerminalRequest{SessionId: id, Command: "true"})
		require.ErrorIs(t, err, tenant.ErrForbidden)
	}
	require.NoError(t, callbacks.SessionUpdate(t.Context(), sdk.SessionNotification{SessionId: sdk.SessionId(sidB), Update: sdk.UpdateAgentMessageText("new")}))
	require.Equal(t, "new", text.String())
	_, err = callbacks.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{SessionId: sdk.SessionId(sidB), Path: "check", Content: "ok"})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(req.CWD, "check"))
	data, err := os.ReadFile(filepath.Join(b.CWD, "check"))
	require.NoError(t, err)
	require.Equal(t, "ok", string(data))

	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", broker.SocketPath())
	}}}
	defer client.CloseIdleConnections()
	status := func(token string) (int, string) {
		r, err := http.NewRequestWithContext(t.Context(), "POST", "http://native.local/native", strings.NewReader("{\"name\":\"workspace_status\"}"))
		require.NoError(t, err)
		r.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(r)
		require.NoError(t, err)
		defer res.Body.Close()
		var reply struct{ Text string }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&reply))
		return res.StatusCode, reply.Text
	}
	code, _ := status(tokenA)
	require.Equal(t, 403, code)
	code, body := status(next.nativeToken)
	require.Equal(t, 200, code)
	require.Contains(t, body, b.CWD)
	next.endTurn()
	endB()
	req.ACPSessionID = sidA
	restored, sid, release := leasedSession(t, a, req)
	require.Same(t, first, restored)
	require.Equal(t, sidA, sid)
	require.NotEqual(t, tokenA, restored.nativeToken)
	release()
}

func TestPoolBoundariesAndDuplicateSessionFallback(t *testing.T) {
	for _, kind := range []string{"tenant", "member", "profile", "busy", "expired", "idle-timeout", "config", "duplicate-id", "open-terminal", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			tc := testAdminTenant(t)
			a := NewAdapter(nil, nil)
			defer a.CloseAll()
			ag := helperAgentRecord("custom", kind)
			if kind == "member" {
				tc.Role = tenant.RoleUser
			}
			req := actor.RunRequest{Agent: ag, Tenant: tc, ThreadID: "a", Profile: actor.ProfileChat}
			c, _, releaseA := leasedSession(t, a, req)
			if kind == "busy" {
				defer releaseA()
			} else {
				releaseA()
			}
			req.ThreadID = "b"
			switch kind {
			case "tenant":
				other := *tc
				other.UserID++
				req.Tenant = &other
			case "profile":
				req.Profile = actor.ProfileTitle
			case "expired":
				c.born = time.Now().Add(-maxProcessAge)
			case "idle-timeout":
				c.lastUsed.Store(time.Now().Add(-a.IdleTTL()).UnixNano())
			case "config":
				other := *ag
				other.Env = map[string]string{"GO_WANT_ACP_HELPER": "ok"}
				req.Agent = &other
			case "open-terminal":
				done := make(chan struct{})
				close(done)
				c.terminals["old"] = &acpTerm{done: done}
			case "cancelled":
				a.CancelThread(tc.UserID, "a", ag.ID)
			}
			second, _, releaseB := leasedSession(t, a, req)
			require.NotSame(t, c, second)
			releaseB()
			if kind == "busy" {
				total, busy := a.PoolStats()
				require.Equal(t, 2, total)
				require.Equal(t, 1, busy)
			}
		})
	}
}

func TestCatalogueRefreshAndProbeToChatReuse(t *testing.T) {
	tc := testAdminTenant(t)
	ag := helperAgentRecord("custom", "model-effort")
	log := filepath.Join(t.TempDir(), "starts")
	update := log + ".new"
	ag.Env["GO_ACP_START_LOG"] = log
	ag.Env["GO_ACP_NEW_MODEL"] = update
	a := NewAdapter(nil, nil)
	defer a.CloseAll()
	starts := func() int {
		log, err := os.ReadFile(log)
		require.NoError(t, err)
		return len(strings.Fields(string(log)))
	}
	probe := func(mode actor.ProbeMode) *actor.AgentMeta {
		meta, err := a.ProbeAgent(t.Context(), tc, ag, "", "model-a", "old", mode)
		require.NoError(t, err)
		return meta
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			_, err := a.ProbeAgent(t.Context(), tc, ag, "", "model-b", "", actor.ProbeCached)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	require.Equal(t, 1, starts())
	initial := probe(actor.ProbeCached)
	require.Len(t, modelConfigOption(initial).Options, 2)
	req := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "old", Profile: actor.ProfileChat, Prompt: "hello"}
	result, err := a.RunTurn(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, 1, starts())
	require.NotEmpty(t, result.ACPSessionID)
	require.NoError(t, os.WriteFile(update, []byte("ready"), 0600))
	age := func(d time.Duration) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for k, e := range a.metaCache {
			e.observed = time.Now().Add(-d)
			a.metaCache[k] = e
		}
	}
	age(metaSoftTTL)
	stale := probe(actor.ProbeCached)
	require.True(t, stale.Refreshing)
	require.Len(t, modelConfigOption(stale).Options, 2)
	fresh := probe(actor.ProbeWait)
	require.False(t, fresh.Refreshing)
	require.Len(t, modelConfigOption(fresh).Options, 3)
	variant, err := a.ProbeAgent(t.Context(), tc, ag, "", "model-b", "old", actor.ProbeCached)
	require.NoError(t, err)
	require.Len(t, modelConfigOption(variant).Options, 3)
	require.Equal(t, "model-b", modelConfigOption(variant).CurrentValue)
	require.Equal(t, 2, starts())
	require.Len(t, modelConfigOption(probe(actor.ProbeForce)).Options, 3)
	require.Equal(t, 3, starts())
	age(metaHardTTL)
	require.False(t, a.HasLiveMeta(tc, ag.ID))
	require.False(t, probe(actor.ProbeCached).Refreshing)
	require.Equal(t, 4, starts())
	total, busy := a.PoolStats()
	require.Equal(t, 1, total)
	require.Zero(t, busy)
}
