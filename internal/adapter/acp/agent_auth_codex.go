package acp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var (
	errCodexAuth      = errors.New("Codex 无法完成认证，请重试或检查服务器上的 Codex CLI")
	errRenewRejected  = errors.New("Codex 刷新凭证已失效或被撤销，请在小明内重新登录")
	errRenewNetwork   = errors.New("Codex 续期连接失败或超时，稍后会自动重试")
	errRenewUnchanged = errors.New("续期后未检测到新凭证，稍后会自动重试")
)

type renewalFailure struct {
	version [sha256.Size]byte
	cause   error
	retry   time.Time
}

func (f renewalFailure) blocked() bool {
	return errors.Is(f.cause, errRenewRejected) || time.Now().Before(f.retry)
}

func (a *Adapter) renewalFailure(key string) renewalFailure {
	v, _ := a.renewRetry.Load(key)
	f, _ := v.(renewalFailure)
	return f
}

type codexMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type codexLoginResult struct {
	Type    string `json:"type"`
	LoginID string `json:"loginId"`
	URL     string `json:"verificationUrl"`
	Code    string `json:"userCode"`
}

type codexCompletion struct {
	LoginID string `json:"loginId"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

type codexAuthPeer struct {
	id          int
	in          io.WriteCloser
	out         *bufio.Scanner
	stderr      *tailBuffer
	completions map[string]codexCompletion
	close       func()
}

func (p *codexAuthPeer) read() (codexMessage, error) {
	var m codexMessage
	if !p.out.Scan() || json.Unmarshal(p.out.Bytes(), &m) != nil {
		return m, errCodexAuth
	}
	if m.Method == "account/login/completed" {
		var completed codexCompletion
		if json.Unmarshal(m.Params, &completed) == nil && completed.LoginID != "" && len(p.completions) < 16 {
			p.completions[completed.LoginID] = completed
		}
	}
	return m, nil
}

func codexAuthError(detail string) error {
	m := strings.ToLower(detail)
	switch {
	case strings.Contains(m, "refresh_token_revoked"), strings.Contains(m, "refresh_token_reused"),
		strings.Contains(m, "refresh_token_expired"), strings.Contains(m, "invalid_grant"),
		strings.Contains(m, "refresh token") && (strings.Contains(m, "revoked") || strings.Contains(m, "already used") ||
			strings.Contains(m, "already been used") || strings.Contains(m, "expired")),
		strings.Contains(m, "access token could not be refreshed") && strings.Contains(m, "log out and sign in again"):
		return errRenewRejected
	case strings.Contains(m, "timed out"), strings.Contains(m, "timeout"), strings.Contains(m, "connection refused"),
		strings.Contains(m, "error sending request"), strings.Contains(m, "network error"), strings.Contains(m, "dns error"):
		return errRenewNetwork
	}
	if strings.Contains(m, "device code") && (strings.Contains(m, "not enabled") || strings.Contains(m, "status 403") || strings.Contains(m, "status 404")) {
		return errors.New("ChatGPT 未开放设备码登录，请在账号安全设置或工作区权限中启用")
	}
	return errCodexAuth
}

func (p *codexAuthPeer) send(method string, id int, params any) error {
	message := map[string]any{"method": method}
	if id > 0 {
		message["id"] = id
	}
	if params != nil {
		message["params"] = params
	}
	return json.NewEncoder(p.in).Encode(message)
}

func (p *codexAuthPeer) call(method string, params any, result any) error {
	p.id++
	if p.send(method, p.id, params) != nil {
		return errCodexAuth
	}
	for {
		m, err := p.read()
		if err != nil {
			return err
		}
		if m.ID != p.id || m.Method != "" {
			continue
		}
		if m.Error != nil {
			return codexAuthError(m.Error.Message)
		}
		if result != nil && json.Unmarshal(m.Result, result) != nil {
			return errCodexAuth
		}
		return nil
	}
}

func isDefaultCodexHome(home string) bool {
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return false
	}
	return canonicalPathWithParent(home) == canonicalPathWithParent(filepath.Join(userHome, ".codex"))
}

func (s *AgentAuth) openCodex(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (*codexAuthPeer, error) {
	home, err := s.validateCodexHome(tc, ag)
	if err != nil {
		return nil, err
	}
	bin := strings.TrimSpace(ag.Env["CODEX_PATH"])
	if bin == "" {
		bin = os.Getenv("CODEX_PATH")
	}
	if bin == "" {
		bin, _ = exec.LookPath("codex")
	}
	if bin == "" {
		return nil, ErrAuthUnsupported
	}
	args := []string{"app-server", "--listen", "stdio://", "-c", `cli_auth_credentials_store="file"`}
	env := map[string]string{"CODEX_HOME": home}
	cmd, cleanup, err := s.authCommand(ctx, tc, ag, bin, args, env, false)
	if err != nil {
		return nil, err
	}
	stderr := newTailBuffer(16 << 10)
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	stdin, stdout, closeCmd, err := startAuthPipes(cmd, cleanup)
	if err != nil {
		return nil, errCodexAuth
	}
	p := &codexAuthPeer{stderr: stderr, in: stdin, out: bufio.NewScanner(stdout), completions: make(map[string]codexCompletion), close: closeCmd}
	p.out.Buffer(make([]byte, 4096), 256<<10)
	if p.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "im-xiaoming-auth", "version": "1.0.0"}}, nil) != nil ||
		p.send("initialized", 0, nil) != nil {
		p.close()
		return nil, errCodexAuth
	}
	return p, nil
}

// Some CLI versions return a null account and only classify the failure on
// stderr. Never forward the actual RPC text, stderr or tokens to users/logs.
func (p *codexAuthPeer) refresh(ctx context.Context) error {
	var result struct {
		Account            json.RawMessage `json:"account"`
		RequiresOpenAIAuth bool            `json:"requiresOpenaiAuth"`
	}
	err := p.call("account/read", map[string]bool{"refreshToken": true}, &result)
	p.close()
	if ctx.Err() != nil {
		return errRenewNetwork
	}
	if err == errRenewRejected || err == errRenewNetwork {
		return err
	}
	detail := codexAuthError(p.stderr.String())
	if detail == errRenewRejected || detail == errRenewNetwork {
		return detail
	}
	if err != nil {
		return errCodexAuth
	}
	if result.RequiresOpenAIAuth && (len(result.Account) == 0 || string(result.Account) == "null") {
		return errCodexAuth
	}
	return nil
}

func (p *codexAuthPeer) account() (string, error) {
	var result struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
		RequiresOpenAIAuth bool `json:"requiresOpenaiAuth"`
	}
	if err := p.call("account/read", map[string]bool{"refreshToken": false}, &result); err != nil {
		return "unknown", err
	}
	if result.Account == nil {
		if !result.RequiresOpenAIAuth {
			return "noAuthRequired", nil
		}
		return "signedOut", nil
	}
	if result.Account.Type == "apiKey" {
		return "configured", nil
	}
	return "connected", nil
}

func (s *AgentAuth) codexStatus(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (string, error) {
	p, err := s.openCodex(ctx, tc, ag)
	if err != nil {
		return "unknown", err
	}
	defer p.close()
	return p.account()
}

func (s *AgentAuth) codexLogin(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, method string, f *authFlow) (retErr error) {
	params := map[string]string{"type": method}
	if method == "apiKey" {
		f.waitFor(AuthInteraction{Type: "credentials", Fields: []AuthField{{"apiKey", "OpenAI API 密钥"}}})
		v, err := f.input(ctx)
		if err != nil {
			return err
		}
		params["apiKey"] = v.Values["apiKey"]
		clear(v.Values)
		f.phase("verifying", "")
	}
	home, err := s.validateCodexHome(tc, ag)
	if err != nil {
		return err
	}
	// If switching from a relay back to official login, temporarily clear model_provider
	// and restore config.toml automatically if official login fails or is cancelled.
	cfgPath := filepath.Join(home, "config.toml")
	var prevCfg fileSnapshot
	hadPrevRelay := readCodexRelayConfig(home) != nil
	if hadPrevRelay {
		prevCfg, err = snapshotFile(cfgPath)
		if err != nil {
			return err
		}
		if err := clearCodexRelayConfig(home); err != nil {
			return err
		}
		defer func() {
			if retErr != nil {
				_ = restoreFileSnapshot(cfgPath, prevCfg)
			}
		}()
	}
	p, err := s.openCodex(ctx, tc, ag)
	if err != nil {
		return err
	}
	defer p.close()
	var result codexLoginResult
	err = p.call("account/login/start", params, &result)
	clear(params)
	if err != nil {
		return err
	}
	if method == "chatgptDeviceCode" {
		if result.Type != method || !validAuthURL(result.URL, "auth.openai.com") || result.Code == "" || len(result.Code) > 64 {
			return errCodexAuth
		}
		if _, err := uuid.Parse(result.LoginID); err != nil {
			return errCodexAuth
		}
		pending := true
		defer func() {
			if pending {
				p.id++
				_ = p.send("account/login/cancel", p.id, map[string]string{"loginId": result.LoginID})
			}
		}()
		f.waitFor(AuthInteraction{Type: "deviceCode", URL: result.URL, UserCode: result.Code})
		for {
			if completion, ok := p.completions[result.LoginID]; ok {
				pending = false
				if !completion.Success {
					return codexAuthError(completion.Error)
				}
				break
			}
			if _, err := p.read(); err != nil {
				return err
			}
		}
	} else if result.Type != "apiKey" {
		return errCodexAuth
	}
	f.phase("verifying", "")
	state, err := p.account()
	if err != nil || (state != "connected" && state != "configured") {
		return errCodexAuth
	}
	return nil
}

func (s *AgentAuth) codexLogout(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) error {
	home, err := s.validateCodexHome(tc, ag)
	if err != nil {
		return err
	}
	if readCodexRelayConfig(home) != nil {
		cfgPath := filepath.Join(home, "config.toml")
		prevCfg, snapErr := snapshotFile(cfgPath)
		if snapErr != nil {
			return snapErr
		}
		if err := clearCodexRelayConfig(home); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(home, "auth.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = restoreFileSnapshot(cfgPath, prevCfg)
			return errCodexAuth
		}
		return nil
	}
	p, err := s.openCodex(ctx, tc, ag)
	if err != nil {
		return err
	}
	defer p.close()
	if err := p.call("account/logout", nil, nil); err != nil {
		return err
	}
	state, err := p.account()
	if err != nil || (state != "signedOut" && state != "noAuthRequired") {
		return errCodexAuth
	}
	return nil
}

func validAuthURL(raw, host string) bool {
	if len(raw) > 4096 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Hostname() != "" &&
		(u.Port() == "" || u.Port() == "443") && (host == "" || strings.EqualFold(u.Hostname(), host))
}
