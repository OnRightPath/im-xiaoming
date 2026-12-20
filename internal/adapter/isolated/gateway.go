package isolated

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"im-xiaoming/internal/pkg/runner"
)

const (
	claudeHost   = "api.anthropic.com"
	maxModelBody = 32 << 20
)

// The gateway is private to one runner's mux. It has no host listening socket.
// Only the trusted transport can build a credentialed, origin-bound request.
type modelGateway struct {
	transport        http.RoundTripper
	token, key, host string
	requests         chan struct{}
}

func (p Profile) modelGateway() bool {
	return p.Credential == "ANTHROPIC_API_KEY" || p.Credential == "CLAUDE_API_KEY"
}

func ValidModelHost(host string) bool { return len(host) <= 253 && domain.MatchString(host) }

// SelectClaudeHost narrows a provisioned gateway to exactly one permitted destination.
func (p *Profile) SelectClaudeHost(host string) error {
	if !p.modelGateway() || !ValidModelHost(host) || p.SOCKS == "" || !slices.Contains(p.Hosts, host) {
		return errors.New("请先在隔离环境中启用 Claude 密钥、代理并允许此中转域名")
	}
	p.modelHost = host
	p.Hosts = []string{host}
	return nil
}

// EffectiveHosts is shared by the approval card and launcher. Older
// configurations may still contain web or console hosts.
func (p Profile) EffectiveHosts() ([]string, error) {
	if p.modelGateway() {
		host := p.modelHost
		if host == "" {
			host = claudeHost
		}
		if p.SOCKS == "" || !slices.Contains(p.Hosts, host) {
			return nil, errors.New("Claude 模型接口未获准联网")
		}
		return []string{host}, nil
	}
	if p.Credential != "" && (p.ID == "isolated-claude" || strings.HasPrefix(p.Credential, "ANTHROPIC_") || strings.HasPrefix(p.Credential, "CLAUDE_") || len(p.Command) > 0 && path.Base(p.Command[0]) == "claude-agent-acp") {
		return nil, errors.New("Claude 隔离代理仅支持由宿主代管的 API 密钥")
	}
	return slices.Clone(p.Hosts), nil
}

func startRequest(p Profile, files map[string]runner.File, secret string) (runner.Start, *modelGateway, error) {
	start := runner.Start{Version: 1, Files: files}
	if secret == "" || p.Credential == "" {
		return start, nil, nil
	}
	hosts, err := p.EffectiveHosts()
	if err != nil {
		return start, nil, err
	}
	if !p.modelGateway() {
		start.Env = map[string]string{p.Credential: secret}
		return start, nil, nil
	}
	d, err := socksDialer(p.SOCKS)
	if err != nil {
		return start, nil, err
	}
	g := &modelGateway{host: hosts[0], key: secret, token: rand.Text(), requests: make(chan struct{}, 2), transport: &http.Transport{
		DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute, DisableKeepAlives: true, DisableCompression: true,
	}}
	start.Version = runner.GatewayVersion
	start.Env = map[string]string{"ANTHROPIC_API_KEY": g.token}
	return start, g, nil
}

// Claude's environment block can include the host kernel release even in
// Docker. Only edit generated system text, never user, assistant or tool data.
var hostFacts = regexp.MustCompile(`(?im)^[ \t]*-[ \t]*(Platform|OS Version|Architecture):[^\n]*\n?`)

func minimizeModelRequest(body []byte) ([]byte, error) {
	type object map[string]json.RawMessage
	var payload object
	if json.Unmarshal(body, &payload) != nil || payload == nil {
		return nil, errors.New("invalid model request")
	}
	delete(payload, "metadata")
	filter := func(raw json.RawMessage) json.RawMessage {
		var blocks []object
		if !bytes.Contains(raw, []byte("# Environment")) || json.Unmarshal(raw, &blocks) != nil {
			return raw
		}
		for _, block := range blocks {
			var text string
			if json.Unmarshal(block["text"], &text) == nil && strings.HasPrefix(text, "# Environment\n") {
				block["text"], _ = json.Marshal(hostFacts.ReplaceAllString(text, ""))
			}
		}
		filtered, _ := json.Marshal(blocks)
		return filtered
	}
	if system, ok := payload["system"]; ok {
		payload["system"] = filter(system)
	}
	if raw := payload["messages"]; bytes.Contains(raw, []byte("# Environment")) {
		var messages []object
		if err := json.Unmarshal(raw, &messages); err != nil {
			return nil, err
		}
		for _, msg := range messages {
			if string(msg["role"]) == `"system"` {
				msg["content"] = filter(msg["content"])
			}
		}
		payload["messages"], _ = json.Marshal(messages)
	}
	return json.Marshal(payload)
}

func socksDialer(addr string) (proxy.ContextDialer, error) {
	d, err := proxy.SOCKS5("tcp", addr, nil, &net.Dialer{Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	return d.(proxy.ContextDialer), nil
}

// Never follow redirects, forward guest auth headers, or sign arbitrary URLs.
// RoundTrip streams the response (including SSE) back over this single stream.
func (g *modelGateway) forward(ctx context.Context, c net.Conn, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("X-Api-Key") != g.token || r.ContentLength <= 0 || r.ContentLength > maxModelBody ||
		r.Header.Get("Content-Encoding") != "" || len(r.TransferEncoding) != 0 {
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	switch strings.TrimSuffix(r.RequestURI, "?beta=true") {
	case "/v1/messages", "/v1/messages/count_tokens":
	default:
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	select {
	case g.requests <- struct{}{}:
		defer func() { <-g.requests }()
	case <-ctx.Done():
		return
	}
	body, err := io.ReadAll(r.Body)
	if err == nil {
		body, err = minimizeModelRequest(body)
	}
	if err != nil {
		io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+g.host+r.RequestURI, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	for _, name := range []string{"Anthropic-Version", "Anthropic-Beta", "Accept"} {
		if value := r.Header.Get(name); value != "" {
			req.Header.Set(name, value)
		}
	}
	req.Header.Set("X-Api-Key", g.key)
	c.SetDeadline(time.Time{})
	resp, err := g.transport.RoundTrip(req)
	if err != nil {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	resp.Close = true
	resp.Header.Del("Set-Cookie")
	resp.Header.Del("X-Api-Key")
	resp.Write(c)
}
