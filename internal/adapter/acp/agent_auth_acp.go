package acp

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

var errACPAuth = errors.New("代理未能完成认证，请检查授权后重试")
var stripTerminalControl = regexp.MustCompile("\x1b(?:\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\\[[0-?]*[ -/]*[@-~])")
var terminalLink = regexp.MustCompile(`https://[^[:space:]<>"]+`)

func (s *AgentAuth) authCommand(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, bin string, args []string, override map[string]string, tty bool) (*exec.Cmd, func(), error) {
	parent := ""
	if !tc.IsAdmin() {
		if tc.RuntimeRoot == "" || s.adapter.sandbox == nil {
			return nil, nil, ErrAuthUnsupported
		}
		parent = tc.RuntimeRoot
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, nil, ErrAuthUnsupported
		}
	}
	dir, err := os.MkdirTemp(parent, "agent-signin-")
	if err != nil {
		return nil, nil, ErrAuthUnsupported
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	identity := *tc
	identity.WorkspaceRoot = dir
	env := make(map[string]string)
	if ag.Backend != "codex" {
		for k, value := range ag.Env {
			env[k] = value
		}
		for k, value := range s.extraSecrets(tc, ag) {
			env[k] = value
		}
	}
	for k, value := range override {
		env[k] = value
	}
	env["BROWSER"] = "true"
	env["NO_COLOR"] = "1"
	env["TERM"] = "dumb"
	if !tc.IsAdmin() {
		// Configuration paths may be set by the admin, but the sandbox determines
		// what is readable or writable by the agent.
		delete(env, "HOME")
		delete(env, "XDG_CONFIG_HOME")
		delete(env, "XDG_CACHE_HOME")
		delete(env, "XDG_DATA_HOME")
	}
	cmdEnv := identity.SubprocessEnv(env)
	if s.adapter.sandbox != nil {
		mounts := buildAgentSandboxMounts(tc, ag, env, s.adapter.NonAdminAuthPolicy())
		var specBin string
		if tty {
			spec, err := s.adapter.sandbox.WrapInteractivePTYWithMounts(&identity, dir, bin, args, env, mounts)
			if err == nil && (tc.IsAdmin() || spec.Sandboxed) {
				specBin, args, cmdEnv = spec.Binary, spec.Args, spec.Env
			}
		} else {
			spec, err := s.adapter.sandbox.WrapCommandWithMounts(&identity, dir, bin, args, env, mounts)
			if err == nil && (tc.IsAdmin() || spec.Sandboxed) {
				specBin, args, cmdEnv = spec.Binary, spec.Args, spec.Env
			}
		}
		if specBin == "" {
			cleanup()
			return nil, nil, ErrAuthUnsupported
		}
		bin = specBin
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env = dir, cmdEnv
	cmd.Stderr = io.Discard
	if !tty {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return os.ErrProcessDone
		}
		return nil
	}
	return cmd, cleanup, nil
}

func startAuthPipes(cmd *exec.Cmd, cleanup func()) (io.WriteCloser, io.ReadCloser, func(), error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return nil, nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cleanup()
		return nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		cleanup()
		return nil, nil, nil, err
	}
	stop := func() {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Cancel()
		_ = cmd.Wait()
		cleanup()
	}
	return stdin, stdout, stop, nil
}

type loginACPClient struct {
	// Terminal lookup methods cannot find a terminal on this client. All calls
	// that could read/write files, open terminals, or request tools are denied.
	*connClient
	flow *authFlow
}

func (c *loginACPClient) ReadTextFile(context.Context, sdk.ReadTextFileRequest) (sdk.ReadTextFileResponse, error) {
	return sdk.ReadTextFileResponse{}, ErrAuthUnsupported
}

func (c *loginACPClient) WriteTextFile(context.Context, sdk.WriteTextFileRequest) (sdk.WriteTextFileResponse, error) {
	return sdk.WriteTextFileResponse{}, ErrAuthUnsupported
}

func (c *loginACPClient) CreateTerminal(context.Context, sdk.CreateTerminalRequest) (sdk.CreateTerminalResponse, error) {
	return sdk.CreateTerminalResponse{}, ErrAuthUnsupported
}

func (c *loginACPClient) RequestPermission(context.Context, sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
	return sdk.RequestPermissionResponse{}, ErrAuthUnsupported
}

func (c *loginACPClient) SessionUpdate(context.Context, sdk.SessionNotification) error { return nil }

func (c *loginACPClient) UnstableCreateElicitation(ctx context.Context, req sdk.UnstableCreateElicitationRequest) (sdk.UnstableCreateElicitationResponse, error) {
	decline := sdk.UnstableCreateElicitationResponse{Decline: &sdk.UnstableCreateElicitationDecline{Action: "decline"}}
	if c.flow == nil || req.Url == nil || !validAuthURL(req.Url.Url, "") {
		return decline, nil
	}
	c.flow.waitFor(AuthInteraction{Type: "browser", URL: req.Url.Url})
	response, err := c.flow.input(ctx)
	if err != nil || response.Action != "accept" {
		return decline, nil
	}
	c.flow.phase("verifying", "")
	return sdk.UnstableCreateElicitationResponse{Accept: &sdk.UnstableCreateElicitationAccept{Action: "accept"}}, nil
}

type authACP struct {
	rpc   *sdk.ClientSideConnection
	info  sdk.InitializeResponse
	dir   string
	close func()
}

func (s *AgentAuth) openACP(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, override map[string]string, flow *authFlow) (*authACP, error) {
	cmd, cleanup, err := s.authCommand(ctx, tc, ag, ag.Command, ag.Args, override, false)
	if err != nil {
		return nil, err
	}
	in, out, stop, err := startAuthPipes(cmd, cleanup)
	if err != nil {
		return nil, errACPAuth
	}
	client := &loginACPClient{connClient: &connClient{}, flow: flow}
	conn := sdk.NewClientSideConnection(client, in, out)
	caps := sdk.ClientCapabilities{Auth: sdk.AuthCapabilities{Terminal: s.writable(tc)}}
	if flow != nil {
		caps.Elicitation = &sdk.ElicitationCapabilities{Url: &sdk.ElicitationUrlCapabilities{}}
	}
	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	info, err := conn.Initialize(initCtx, sdk.InitializeRequest{ProtocolVersion: sdk.ProtocolVersionNumber,
		ClientInfo: &sdk.Implementation{Name: "im-xiaoming-auth", Version: "1.0.0"}, ClientCapabilities: caps})
	if err != nil {
		stop()
		return nil, errACPAuth
	}
	return &authACP{rpc: conn, info: info, dir: cmd.Dir, close: stop}, nil
}

type acpLoginMethod struct {
	AuthMethod
	kind   string
	args   []string
	fields []AuthField
	bin    string
}

func loginMethods(ag *store.AgentRecord, advertised []sdk.AuthMethod) []acpLoginMethod {
	out := make([]acpLoginMethod, 0)
	seen := map[string]bool{}
	add := func(m acpLoginMethod) {
		if m.ID != "" && len(m.ID) <= 128 && m.Name != "" && len(m.Name) <= 160 && !seen[m.ID] && len(out) < 24 {
			out = append(out, m)
			seen[m.ID] = true
		}
	}
	// Known fallbacks use only the registered CLI and literal login arguments.
	switch {
	case ag.Backend == "kimi" && filepath.Base(ag.Command) == "kimi":
		add(acpLoginMethod{AuthMethod: AuthMethod{"cli:kimi", "Kimi Code 登录"}, kind: "terminal", bin: ag.Command, args: []string{"login"}})
	case ag.Backend == "opencode" && filepath.Base(ag.Command) == "opencode":
		add(acpLoginMethod{AuthMethod: AuthMethod{"cli:opencode", "OpenCode 供应商登录"}, kind: "terminal", bin: ag.Command, args: []string{"auth", "login"}})
	case ag.Backend == "claude":
		bin := ag.Command
		if filepath.Base(bin) != "claude" {
			home, _ := os.UserHomeDir()
			bin = findBin([]string{"claude"}, []string{filepath.Join(home, ".local", "bin")})
		}
		if bin != "" {
			add(acpLoginMethod{AuthMethod: AuthMethod{"cli:claude", "Claude 订阅"}, kind: "terminal", bin: bin, args: []string{"auth", "login", "--claudeai"}})
			add(acpLoginMethod{AuthMethod: AuthMethod{"cli:console", "Anthropic Console"}, kind: "terminal", bin: bin, args: []string{"auth", "login", "--console"}})
		}
	}
	for _, m := range advertised {
		switch {
		case m.Agent != nil:
			add(acpLoginMethod{AuthMethod: AuthMethod{m.Agent.Id, m.Agent.Name}, kind: "agent"})
		case m.Terminal != nil:
			// A package launcher (npx etc.) must opt in to one exact command
			// via its registered launch arguments instead of interpreting ACP data.
			name := filepath.Base(ag.Command)
			if name == "npx" || name == "npm" || name == "sh" || name == "bash" || len(m.Terminal.Env) > 0 || len(m.Terminal.Args) > 16 {
				continue
			}
			add(acpLoginMethod{AuthMethod: AuthMethod{m.Terminal.Id, m.Terminal.Name}, kind: "terminal", bin: ag.Command, args: append(append([]string{}, ag.Args...), m.Terminal.Args...)})
		case m.EnvVar != nil:
			fields := []AuthField{}
			for _, v := range m.EnvVar.Vars {
				if !v.Secret || !authEnvName.MatchString(v.Name) {
					if v.Optional {
						continue
					}
					fields = nil
					break
				}
				label := v.Name
				if v.Label != nil && len(*v.Label) <= 160 {
					label = *v.Label
				}
				fields = append(fields, AuthField{v.Name, label})
			}
			if len(fields) > 0 && len(fields) <= 8 {
				add(acpLoginMethod{AuthMethod: AuthMethod{m.EnvVar.Id, m.EnvVar.Name}, kind: "credentials", fields: fields})
			}
		}
	}
	return out
}

func acpSessionStatus(ctx context.Context, peer *authACP) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result, err := peer.rpc.NewSession(ctx, sdk.NewSessionRequest{Cwd: peer.dir, McpServers: []sdk.McpServer{}})
	var reqErr *sdk.RequestError
	switch {
	case errors.As(err, &reqErr) && reqErr.Code == -32000:
		return "signedOut", errACPAuth
	case err != nil:
		return "unknown", errACPAuth
	}
	if result.SessionId != "" {
		_, _ = peer.rpc.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: result.SessionId})
	}
	return "connected", nil
}

func (s *AgentAuth) acpStatus(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (string, []AuthMethod, bool) {
	peer, err := s.openACP(ctx, tc, ag, nil, nil)
	if err != nil {
		var methods []AuthMethod
		if s.writable(tc) {
			for _, m := range loginMethods(ag, nil) {
				methods = append(methods, m.AuthMethod)
			}
		}
		return "unknown", methods, false
	}
	defer peer.close()
	state, _ := acpSessionStatus(ctx, peer)
	var methods []AuthMethod
	if s.writable(tc) {
		for _, m := range loginMethods(ag, peer.info.AuthMethods) {
			methods = append(methods, m.AuthMethod)
		}
	}
	return state, methods, s.writable(tc) && (len(s.extraSecrets(tc, ag)) > 0 ||
		(state == "connected" && peer.info.AgentCapabilities.Auth.Logout != nil))
}

func (s *AgentAuth) acpLogin(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, id string, f *authFlow) error {
	peer, err := s.openACP(ctx, tc, ag, nil, f)
	var advertised []sdk.AuthMethod
	if err == nil {
		defer peer.close()
		advertised = peer.info.AuthMethods
	}
	for _, method := range loginMethods(ag, advertised) {
		if method.ID != id {
			continue
		}
		switch method.kind {
		case "agent":
			if _, err := peer.rpc.Authenticate(ctx, sdk.AuthenticateRequest{MethodId: id}); err != nil {
				return errACPAuth
			}
			f.phase("verifying", "")
			_, err = acpSessionStatus(ctx, peer)
			return err
		case "terminal":
			if err := s.loginTerminal(ctx, tc, ag, method, f); err != nil {
				return err
			}
			f.phase("verifying", "")
			return s.verifyACP(ctx, tc, ag, nil)
		case "credentials":
			f.waitFor(AuthInteraction{Type: "credentials", Fields: method.fields})
			input, err := f.input(ctx)
			if err != nil {
				return err
			}
			defer clear(input.Values)
			f.phase("verifying", "")
			if err := s.verifyACP(ctx, tc, ag, input.Values); err != nil {
				return err
			}
			if s.saveSecrets(tc, ag, input.Values) != nil {
				return errors.New("无法保存此代理的登录凭据")
			}
			return nil
		}
	}
	return ErrAuthUnsupported
}

func (s *AgentAuth) verifyACP(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, override map[string]string) error {
	next, err := s.openACP(ctx, tc, ag, override, nil)
	if err != nil {
		return err
	}
	defer next.close()
	_, err = acpSessionStatus(ctx, next)
	return err
}

func (s *AgentAuth) acpLogout(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) error {
	if len(s.extraSecrets(tc, ag)) > 0 {
		if err := os.Remove(s.credentialsPath(tc, ag)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errACPAuth
		}
		return nil
	}
	peer, err := s.openACP(ctx, tc, ag, nil, nil)
	if err != nil {
		return err
	}
	defer peer.close()
	if peer.info.AgentCapabilities.Auth.Logout == nil {
		return ErrAuthUnsupported
	}
	if _, err := peer.rpc.Logout(ctx, sdk.LogoutRequest{}); err != nil {
		return errACPAuth
	}
	return nil
}

var terminalKeys = map[string]string{
	"up": "\x1b[A", "down": "\x1b[B", "left": "\x1b[D", "right": "\x1b[C",
	"enter": "\r", "escape": "\x1b", "tab": "\t",
}

func (s *AgentAuth) loginTerminal(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord, m acpLoginMethod, f *authFlow) error {
	cmd, cleanup, err := s.authCommand(ctx, tc, ag, m.bin, m.args, nil, true)
	if err != nil {
		return err
	}
	defer cleanup()
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 25, Cols: 96})
	if err != nil {
		return errACPAuth
	}
	defer term.Close()
	flags, err := unix.IoctlGetTermios(int(term.Fd()), unix.TCGETS)
	if err != nil {
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return errACPAuth
	}
	flags.Lflag &^= unix.ECHO
	if unix.IoctlSetTermios(int(term.Fd()), unix.TCSETS, flags) != nil {
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return errACPAuth
	}

	f.waitFor(AuthInteraction{Type: "terminal"})
	readDone := make(chan struct{})
	var inputMu sync.Mutex
	echoed := []string{}
	go func() {
		defer close(readDone)
		buf := make([]byte, 2048)
		out := ""
		for {
			n, err := term.Read(buf)
			if n > 0 {
				inputMu.Lock()
				out += string(buf[:n])
				for _, secret := range echoed {
					out = strings.ReplaceAll(out, secret, "••••••")
				}
				inputMu.Unlock()
				if len(out) > 8192 {
					out = out[len(out)-8192:]
				}
				clean := stripTerminalControl.ReplaceAllString(out, "")
				f.mu.Lock()
				if interaction := f.state.Interaction; interaction != nil && interaction.Type == "terminal" {
					interaction.Output = clean
					for _, link := range terminalLink.FindAllString(clean, 8) {
						if loginLinkAllowed(ag.Backend, link) {
							interaction.URL = link
							break
						}
					}
				}
				f.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		_ = term.Close()
		<-readDone
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for {
		select {
		case err := <-exited:
			if err != nil {
				return errACPAuth
			}
			return nil
		case <-ctx.Done():
			_ = cmd.Cancel()
			<-exited
			return ctx.Err()
		case response := <-f.response:
			data := terminalKeys[response.Key]
			if response.Key == "" {
				line := strings.TrimRight(response.Data, "\r\n")
				inputMu.Lock()
				if line != "" && len(echoed) < 32 {
					echoed = append(echoed, line)
				}
				inputMu.Unlock()
				data = line + "\r"
			}
			if _, err := io.WriteString(term, data); err != nil {
				_ = cmd.Cancel()
				<-exited
				return errACPAuth
			}
		}
	}
}

func loginLinkAllowed(backend, link string) bool {
	switch backend {
	case "claude":
		return validAuthURL(link, "claude.ai") || validAuthURL(link, "console.anthropic.com") || validAuthURL(link, "platform.claude.com")
	case "kimi":
		return validAuthURL(link, "www.kimi.com") || validAuthURL(link, "www.kimi.ai") || validAuthURL(link, "kimi.com") || validAuthURL(link, "kimi.ai")
	default:
		return false
	}
}
