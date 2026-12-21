package isolated

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/pkg/runner"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestModelGateway(t *testing.T) {
	p := Profile{Credential: "ANTHROPIC_API_KEY", SOCKS: "127.0.0.1:1", Hosts: []string{claudeHost}}
	const key = "test-only-persistent"
	start, g, err := startRequest(p, nil, key)
	require.NoError(t, err)
	require.NotNil(t, g)
	require.Equal(t, runner.GatewayVersion, start.Version)
	b, err := json.Marshal(start)
	require.NoError(t, err)
	require.NotContains(t, string(b), key)
	require.NotEmpty(t, start.Env[p.Credential])
	next, _, err := startRequest(p, nil, key)
	require.NoError(t, err)
	require.NotEqual(t, next.Env[p.Credential], start.Env[p.Credential])
	send := func(target, token, body string) string {
		c, peer := net.Pipe()
		defer c.Close()
		go connect(t.Context(), peer, p, g)
		require.NoError(t, c.SetDeadline(time.Now().Add(2*time.Second)))
		_, err := fmt.Fprintf(c, "%s HTTP/1.1\r\nHost: example.org\r\nX-Api-Key: %s\r\nAuthorization: Bearer PRIVATE\r\nCookie: old=1\r\nAnthropic-Version: 2023-06-01\r\nContent-Length: %d\r\n\r\n%s", target, token, len(body), body)
		require.NoError(t, err)
		b, err := io.ReadAll(c)
		require.NoError(t, err)
		return string(b)
	}
	calls := make(chan *http.Request, 16)
	g.transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls <- req
		status := 200
		if req.URL.Path == "/v1/messages/count_tokens" {
			status = 307
		}
		return &http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Set-Cookie": {"id=guest"}}, Body: io.NopCloser(strings.NewReader("ok")), ContentLength: 2}, nil
	})
	for _, target := range []string{"CONNECT api.anthropic.com:443", "GET /v1/messages", "POST /v1/other", "POST https://example.org/v1/messages", "POST /v1/messages?beta=false", "POST /v1/%6dessages"} {
		require.Contains(t, send(target, g.token, "{}"), "403")
	}
	require.Contains(t, send("POST /v1/messages", next.Env[p.Credential], "{}"), "403")
	require.Contains(t, send("POST /v1/messages", g.token, "{"), "400")
	require.Empty(t, calls)
	resp := send("POST /v1/messages?beta=true", g.token, `{"metadata":{"user_id":"device"},"messages":[]}`)
	require.Contains(t, resp, "200 OK")
	require.NotContains(t, resp, "Set-Cookie")
	req := <-calls
	require.Equal(t, "https://api.anthropic.com/v1/messages?beta=true", req.URL.String())
	require.Equal(t, key, req.Header.Get("X-Api-Key"))
	require.Empty(t, req.Header.Get("Cookie"))
	require.Empty(t, req.Header.Get("Authorization"))
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"messages":[]}`, string(body))
	require.Contains(t, send("POST /v1/messages/count_tokens", g.token, "{}"), "502")
	require.Len(t, calls, 1)
	p.SOCKS = ""
	_, _, err = startRequest(p, nil, key)
	require.Error(t, err)
	p.Credential = "ANTHROPIC_AUTH_TOKEN"
	_, _, err = startRequest(p, nil, key)
	require.Error(t, err)
}

// Exercise the actual ACP and Claude clients without an upstream socket or real key.
func TestClaudeOfflineModelRequest(t *testing.T) {
	profile := os.Getenv("IM_TEST_ISOLATED")
	if profile == "" {
		t.Skip("requires the isolated Docker image")
	}
	profiles, err := Load(profile)
	require.NoError(t, err)
	p := profiles["isolated-claude"]
	p.SOCKS = "127.0.0.1:1"
	p.SSH = ""
	p.Command = []string{"claude-agent-acp"}
	const key = "test-only-persistent"
	start, g, err := startRequest(p, nil, key)
	require.NoError(t, err)
	require.NotNil(t, g)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	seen := make(chan struct{}, 1)
	g.transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if req.Header.Get("X-Api-Key") != key {
			t.Error("missing host key")
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(b, &payload); err != nil {
			return nil, err
		}
		if _, ok := payload["metadata"]; ok {
			t.Error("device metadata leaked")
		}
		for _, field := range []string{key, g.token, "im-xiaoming", "Native Whiteboard", "OS Version:", "Platform:"} {
			if strings.Contains(string(b), field) {
				t.Error("unexpected host or client data in model request")
			}
		}
		if strings.Contains(string(b), "offline-proof") && len(payload["tools"]) > 0 {
			select {
			case seen <- struct{}{}:
			default:
			}
		}
		const stream = `event: message_start
data: {"type":"message_start","message":{"id":"msg_offline","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"offline reply"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}

`
		return &http.Response{StatusCode: 200, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream)), ContentLength: -1}, nil
	})
	s, err := p.connect(ctx, start, g, os.Stderr, nil)
	require.NoError(t, err)
	defer s.Close()
	reader := bufio.NewReader(s)
	var received bool
	rpc := func(id int, method string, params any) json.RawMessage {
		require.NoError(t, json.NewEncoder(s).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
		for {
			line, err := reader.ReadBytes('\n')
			require.NoError(t, err)
			if strings.Contains(string(line), "offline reply") {
				received = true
			}
			var reply struct {
				ID     int
				Result json.RawMessage
				Error  json.RawMessage
			}
			require.NoError(t, json.Unmarshal(line, &reply))
			if reply.ID == id {
				require.Empty(t, string(reply.Error))
				return reply.Result
			}
		}
	}
	rpc(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	var session struct{ SessionID string }
	require.NoError(t, json.Unmarshal(rpc(2, "session/new", map[string]any{"cwd": runner.Workdir, "mcpServers": []any{}}), &session))
	require.NotEmpty(t, session.SessionID)
	rpc(3, "session/prompt", map[string]any{"sessionId": session.SessionID, "prompt": []any{map[string]any{"type": "text", "text": "offline-proof"}}})
	select {
	case <-seen:
		require.True(t, received)
	default:
		t.Fatal("no Claude messages request reached the offline transport")
	}
}

func TestMinimizeModelRequestOnlyFiltersGeneratedEnvironment(t *testing.T) {
	const text = "# Environment\n - OS Version: Linux private-release\n - Platform: linux\n - Shell: bash\n"
	block := []any{map[string]string{"type": "text", "text": text}}
	req, err := json.Marshal(map[string]any{
		"system": block, "metadata": map[string]string{"user_id": "device"},
		"messages": []any{
			map[string]any{"role": "user", "content": block},
			map[string]any{"role": "system", "content": block},
			map[string]any{"role": "assistant", "content": block},
		},
	})
	require.NoError(t, err)
	body, err := minimizeModelRequest(req)
	require.NoError(t, err)
	require.NotContains(t, string(body), "device")
	require.Equal(t, 2, strings.Count(string(body), "private-release"))
	require.Equal(t, 4, strings.Count(string(body), "Shell: bash"))
}

func TestRelayGatewayOnlySignsRequestsToAllowedOrigin(t *testing.T) {
	p := Profile{Credential: "ANTHROPIC_API_KEY", SOCKS: "127.0.0.1:1234", Hosts: []string{claudeHost, "relay.example.org"}}
	require.Error(t, p.SelectClaudeHost("not-allowed.example.org"))
	require.NoError(t, p.SelectClaudeHost("relay.example.org"))
	start, g, err := startRequest(p, nil, "private-relay-key")
	require.NoError(t, err)
	b, err := json.Marshal(start)
	require.NoError(t, err)
	require.NotContains(t, string(b), "private-relay-key")
	require.NotContains(t, string(b), "relay.example.org")
	got := make(chan *http.Request, 1)
	g.transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		got <- r
		return &http.Response{StatusCode: 200, ProtoMajor: 1, ProtoMinor: 1, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), ContentLength: 2}, nil
	})
	c, peer := net.Pipe()
	defer c.Close()
	go connect(t.Context(), peer, p, g)
	require.NoError(t, c.SetDeadline(time.Now().Add(3*time.Second)))
	_, err = fmt.Fprintf(c, "POST /v1/messages HTTP/1.1\r\nHost: fake.example.org\r\nX-Api-Key: %s\r\nContent-Length: 2\r\n\r\n{}", g.token)
	require.NoError(t, err)
	out, err := io.ReadAll(c)
	require.NoError(t, err)
	require.Contains(t, string(out), "200 OK")
	req := <-got
	require.Equal(t, "https://relay.example.org/v1/messages", req.URL.String())
	require.Equal(t, "private-relay-key", req.Header.Get("X-Api-Key"))
}
