package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"im-xiaoming/internal/config"
)

type AgentConfig struct {
	Server     string
	Code       string
	Name       string
	Version    string
	ApproveAll bool
	Input      io.Reader
	Output     io.Writer
	Error      io.Writer
	HTTPClient *http.Client
	Dialer     *websocket.Dialer
}

type Agent struct {
	cfg       AgentConfig
	server    *url.URL
	wsURL     string
	input     *bufio.Reader
	output    io.Writer
	errorOut  io.Writer
	client    *http.Client
	dialer    *websocket.Dialer
	tasks     *taskManager
	token     string
	nodeID    string
	logMu     sync.Mutex
	confirmMu sync.Mutex
}

type agentSession struct {
	ctx       context.Context
	cancel    context.CancelFunc
	conn      *websocket.Conn
	agent     *Agent
	writeMu   sync.Mutex
	requestMu sync.Mutex
	requests  map[string]context.CancelFunc
	sem       chan struct{}
}

type permanentAgentError struct {
	err error
}

func (e *permanentAgentError) Error() string { return e.err.Error() }
func (e *permanentAgentError) Unwrap() error { return e.err }

func normalizeServer(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("server must be an http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("server URL cannot contain credentials, query or fragment")
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, errors.New("remote server requires HTTPS")
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func RunAgent(ctx context.Context, cfg AgentConfig) error {
	server, err := normalizeServer(cfg.Server)
	if err != nil {
		return err
	}
	if cfg.Input == nil {
		cfg.Input = os.Stdin
	}
	if cfg.Output == nil {
		cfg.Output = os.Stdout
	}
	if cfg.Error == nil {
		cfg.Error = os.Stderr
	}
	if cfg.Version == "" {
		cfg.Version = config.Version
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 20 * time.Second}
	}
	if cfg.Dialer == nil {
		cfg.Dialer = &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	}
	a := &Agent{
		cfg:      cfg,
		server:   server,
		input:    bufio.NewReader(cfg.Input),
		output:   cfg.Output,
		errorOut: cfg.Error,
		client:   cfg.HTTPClient,
		dialer:   cfg.Dialer,
		tasks:    newTaskManager(),
	}
	ws := *server
	if ws.Scheme == "https" {
		ws.Scheme = "wss"
	} else {
		ws.Scheme = "ws"
	}
	ws.Path = strings.TrimRight(ws.Path, "/") + "/api/remote/ws"
	a.wsURL = ws.String()
	if strings.TrimSpace(cfg.Code) == "" {
		fmt.Fprint(a.output, "请输入原设备生成的配对码: ")
		code, err := a.input.ReadString('\n')
		if err != nil && strings.TrimSpace(code) == "" {
			return errors.New("无法读取配对码")
		}
		cfg.Code = code
		a.cfg.Code = code
	}
	if err := a.exchange(ctx); err != nil {
		return err
	}
	defer a.tasks.close()
	fmt.Fprintf(a.output, "配对成功，设备 ID：%s\n", a.nodeID)
	if cfg.ApproveAll {
		fmt.Fprintln(a.output, "已预先授权本次会话的全部运维请求；所有请求仍会显示在本机。")
	} else {
		fmt.Fprintln(a.output, "每项命令、文件读写或任务终止操作都需要在本机确认。按 Ctrl+C 结束并注销。")
	}
	backoff := time.Second
	for ctx.Err() == nil {
		connected, err := a.connectOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = time.Second
		}
		if err == nil {
			return nil
		}
		var permanent *permanentAgentError
		if errors.As(err, &permanent) {
			return permanent.err
		}
		a.logf("连接已断开：%v；%s 后重连。", err, backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
	return nil
}

func (a *Agent) exchange(ctx context.Context) error {
	endpoint := *a.server
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/remote/exchange"
	payload, _ := json.Marshal(ExchangeRequest{Code: normalizeCode(a.cfg.Code)})
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("pairing request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return errors.New("配对失败，请检查配对码是否有效或已过期")
	}
	var grant ExchangeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&grant); err != nil {
		return fmt.Errorf("invalid pairing response: %w", err)
	}
	if grant.NodeID == "" || grant.Token == "" {
		return errors.New("invalid pairing response")
	}
	a.nodeID = grant.NodeID
	a.token = grant.Token
	return nil
}

func (a *Agent) nodeInfo() NodeInfo {
	hostname, _ := os.Hostname()
	username := ""
	if current, err := user.Current(); err == nil {
		username = current.Username
	}
	name := strings.TrimSpace(a.cfg.Name)
	if name == "" {
		name = hostname
	}
	return NodeInfo{
		Name:     name,
		Hostname: hostname,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Username: username,
		Version:  a.cfg.Version,
		Confirm:  !a.cfg.ApproveAll,
	}
}

func (a *Agent) connectOnce(ctx context.Context) (bool, error) {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+a.token)
	conn, resp, err := a.dialer.DialContext(ctx, a.wsURL, header)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return false, &permanentAgentError{err: errors.New("设备授权已失效，请重新配对")}
		}
		return false, err
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	session := &agentSession{ctx: sessionCtx, cancel: cancel, conn: conn, agent: a, sem: make(chan struct{}, 8), requests: make(map[string]context.CancelFunc)}
	defer session.cancel()
	defer conn.Close()
	if err := session.send(Message{Type: "hello", Payload: a.nodeInfo()}); err != nil {
		return false, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var ready Message
	if err := conn.ReadJSON(&ready); err != nil || ready.Type != "ready" {
		return false, errors.New("server did not accept remote node")
	}
	connected := true
	stopClose := context.AfterFunc(ctx, func() {
		_ = session.send(Message{Type: "leave"})
		_ = conn.Close()
	})
	defer stopClose()
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	conn.SetPingHandler(func(data string) error {
		if err := session.writeControl(websocket.PongMessage, []byte(data)); err != nil {
			return err
		}
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	a.logf("已连接到小明，等待运维请求。")
	for {
		var message Message
		if err := conn.ReadJSON(&message); err != nil {
			if ctx.Err() != nil {
				return connected, nil
			}
			if websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
				return connected, &permanentAgentError{err: errors.New("设备已被原设备撤销，请重新配对")}
			}
			return connected, err
		}
		if message.Type == "cancel" {
			session.cancelRequest(message.ID)
			continue
		}
		if message.Type != "request" || message.ID == "" || message.Method == "" {
			continue
		}
		select {
		case session.sem <- struct{}{}:
			requestCtx, requestCancel := context.WithCancel(session.ctx)
			session.requestMu.Lock()
			session.requests[message.ID] = requestCancel
			session.requestMu.Unlock()
			go func() {
				defer func() { <-session.sem }()
				defer requestCancel()
				defer session.finishRequest(message.ID)
				session.handle(requestCtx, message)
			}()
		default:
			_ = session.send(Message{Type: "result", ID: message.ID, Error: "too many concurrent local requests"})
		}
	}
}

func (s *agentSession) send(message Message) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.conn.WriteJSON(message)
}

func (s *agentSession) writeControl(messageType int, data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.WriteControl(messageType, data, time.Now().Add(10*time.Second))
}

func decodePayload(payload any, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return errors.New("invalid request payload")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("invalid request payload")
	}
	return nil
}

func (s *agentSession) cancelRequest(id string) {
	s.requestMu.Lock()
	cancel := s.requests[id]
	s.requestMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *agentSession) finishRequest(id string) {
	s.requestMu.Lock()
	delete(s.requests, id)
	s.requestMu.Unlock()
}

func (s *agentSession) handle(ctx context.Context, message Message) {
	result, err := s.agent.execute(ctx, message.Method, message.Payload)
	response := Message{Type: "result", ID: message.ID, Payload: result}
	if err != nil {
		response.Payload = nil
		response.Error = err.Error()
	}
	_ = s.send(response)
}

func safeDisplay(value string) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	if len(value) > 4096 {
		value = value[:4096] + "…"
	}
	return value
}

func (a *Agent) logf(format string, args ...any) {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	fmt.Fprintf(a.output, format+"\n", args...)
}

func (a *Agent) authorize(operation string) error {
	a.logf("收到运维请求：%s", safeDisplay(operation))
	if a.cfg.ApproveAll {
		return nil
	}
	a.confirmMu.Lock()
	defer a.confirmMu.Unlock()
	fmt.Fprint(a.output, "输入 yes 允许本次操作，其他输入拒绝: ")
	answer, err := a.input.ReadString('\n')
	if err != nil && strings.TrimSpace(answer) == "" {
		return errors.New("local approval unavailable")
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	default:
		return errors.New("operation denied on remote computer")
	}
}

func (a *Agent) execute(ctx context.Context, method string, payload any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch method {
	case MethodExecStart:
		var req ExecRequest
		if err := decodePayload(payload, &req); err != nil {
			return nil, err
		}
		if err := a.authorize(fmt.Sprintf("执行命令\n%s", req.Command)); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return a.tasks.start(req)
	case MethodTask:
		var req TaskRequest
		if err := decodePayload(payload, &req); err != nil {
			return nil, err
		}
		if req.Action == "kill" {
			if err := a.authorize("终止任务 " + req.TaskID); err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		return a.tasks.handleContext(ctx, req)
	case MethodRead:
		var req ReadRequest
		if err := decodePayload(payload, &req); err != nil {
			return nil, err
		}
		if err := a.authorize("读取文件 " + req.Path); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return readRemoteFile(req.Path)
	case MethodWrite:
		var req WriteRequest
		if err := decodePayload(payload, &req); err != nil {
			return nil, err
		}
		if err := a.authorize(fmt.Sprintf("写入文件 %s（%d 字节）", req.Path, len(req.Content))); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return writeRemoteFile(req)
	default:
		return nil, fmt.Errorf("unknown remote method %q", method)
	}
}

func plainText(content []byte) bool {
	if !utf8.Valid(content) {
		return false
	}
	for _, r := range string(content) {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func readRemoteFile(path string) (ReadResult, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return ReadResult{}, errors.New("file path required")
	}
	f, err := os.Open(path)
	if err != nil {
		return ReadResult{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ReadResult{}, err
	}
	if !info.Mode().IsRegular() {
		return ReadResult{}, errors.New("only regular files can be read")
	}
	content, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return ReadResult{}, err
	}
	truncated := len(content) > MaxFileBytes
	if truncated {
		content = content[:MaxFileBytes]
	}
	result := ReadResult{Path: path, Size: info.Size(), Truncated: truncated, Encoding: "utf-8"}
	if plainText(content) {
		result.Content = string(content)
	} else {
		result.Encoding = "base64"
		result.Content = base64.StdEncoding.EncodeToString(content)
	}
	return result, nil
}

func writeRemoteFile(req WriteRequest) (WriteResult, error) {
	req.Path = strings.TrimSpace(req.Path)
	if req.Path == "" {
		return WriteResult{}, errors.New("file path required")
	}
	if len(req.Content) > MaxFileBytes {
		return WriteResult{}, errors.New("file content exceeds 64 KiB")
	}
	if req.Append {
		f, err := os.OpenFile(req.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return WriteResult{}, err
		}
		_, writeErr := io.WriteString(f, req.Content)
		closeErr := f.Close()
		if writeErr != nil {
			return WriteResult{}, writeErr
		}
		if closeErr != nil {
			return WriteResult{}, closeErr
		}
		return WriteResult{Path: req.Path, Bytes: len(req.Content)}, nil
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(req.Path); err == nil {
		if !info.Mode().IsRegular() {
			return WriteResult{}, errors.New("only regular files can be replaced")
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return WriteResult{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(req.Path), ".im-node-*")
	if err != nil {
		return WriteResult{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return WriteResult{}, err
	}
	if _, err := io.WriteString(tmp, req.Content); err != nil {
		_ = tmp.Close()
		return WriteResult{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return WriteResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return WriteResult{}, err
	}
	if err := os.Rename(tmpName, req.Path); err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Path: req.Path, Bytes: len(req.Content)}, nil
}
