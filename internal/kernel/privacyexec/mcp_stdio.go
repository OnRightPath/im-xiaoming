package privacyexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"im-xiaoming/internal/kernel/native"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const maxConcurrentMCPCalls = 16

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const privacyExecToolDescription = `Execute a shell command or script directly on the real workspace with zero-knowledge privacy restoration.
Any privacy placeholders (such as [[PHONE_1]], [[EMAIL_1]], [[ID_CARD_1]], [[PERSON_1]], [[SECRET_1]], [[API_KEY_1]]) in command, stdin, env, or workspace files are automatically restored to their real values ONLY inside the local child process, while all stdout/stderr is automatically re-masked before returning to you.
ALWAYS use privacy_exec instead of run_command/bash whenever running scripts, logins, curl/HTTP API calls, or tools that need real values for [[...]] placeholders.`

var privacyExecToolSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"command": map[string]any{
			"type":        "string",
			"description": "Shell command to run via bash -lc. May contain [[TYPE_N]] placeholders which will be restored locally before execution.",
		},
		"stdin": map[string]any{
			"type":        "string",
			"description": "Optional standard input (e.g. inline Python script or payload). [[TYPE_N]] placeholders are restored locally.",
		},
		"env": map[string]any{
			"type":                 "object",
			"additionalProperties": map[string]any{"type": "string"},
			"description":          "Optional extra environment variables (values may contain [[TYPE_N]] placeholders).",
		},
		"cwd": map[string]any{
			"type":        "string",
			"description": "Optional working directory (relative to workspace or absolute inside workspace).",
		},
		"timeout_seconds": map[string]any{
			"type":        "integer",
			"description": "Optional timeout in seconds (default 120, max 600).",
		},
	},
	"required": []string{"command"},
}

func canonicalRPCID(raw json.RawMessage) string {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return strings.TrimSpace(string(raw))
	}
	b, err := json.Marshal(v)
	if err != nil {
		return strings.TrimSpace(string(raw))
	}
	return string(b)
}

// RunMCPStdio serves a newline-delimited JSON-RPC 2.0 MCP server over stdin/stdout,
// forwarding privacy_exec tool invocations to the host Broker over sockPath.
func RunMCPStdio(in io.Reader, out io.Writer, sockPath, token string) error {
	if strings.TrimSpace(sockPath) == "" {
		sockPath = strings.TrimSpace(os.Getenv("IM_XIAOMING_PRIVACY_EXEC_SOCK"))
	}
	if strings.TrimSpace(token) == "" {
		token = strings.TrimSpace(os.Getenv("IM_XIAOMING_PRIVACY_EXEC_TOKEN"))
	}

	return runStdio(in, out, sockPath, token, false)
}

func RunNativeStdio(in io.Reader, out io.Writer) error {
	return runStdio(in, out, os.Getenv("IM_XIAOMING_NATIVE_SOCK"), os.Getenv("IM_XIAOMING_NATIVE_TOKEN"), true)
}

func runStdio(in io.Reader, out io.Writer, sockPath, token string, platform bool) error {
	name := "privacy-exec"
	var catalog any = []map[string]any{{"name": "privacy_exec", "description": privacyExecToolDescription, "inputSchema": privacyExecToolSchema}}
	if platform {
		name = "im-xiaoming"
		catalog = native.Tools
	}
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		},
		Timeout: maxExecTimeout + 30*time.Second,
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	enc := json.NewEncoder(out)
	var writeMu sync.Mutex

	writeResp := func(resp rpcResponse) error {
		resp.JSONRPC = "2.0"
		writeMu.Lock()
		defer writeMu.Unlock()
		return enc.Encode(resp)
	}

	type activeCallEntry struct {
		cancel context.CancelFunc
	}
	var activeMu sync.Mutex
	activeCalls := make(map[string]*activeCallEntry)
	sem := make(chan struct{}, maxConcurrentMCPCalls)
	var wg sync.WaitGroup

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		// Notifications have no id -> handle cancellation notifications, ignore others.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			if req.Method == "notifications/cancelled" || req.Method == "$/cancelRequest" {
				var cancelParams struct {
					RequestID json.RawMessage `json:"requestId"`
					ID        json.RawMessage `json:"id"`
				}
				if json.Unmarshal(req.Params, &cancelParams) == nil {
					target := cancelParams.RequestID
					if len(target) == 0 {
						target = cancelParams.ID
					}
					if len(target) > 0 && string(target) != "null" {
						key := canonicalRPCID(target)
						activeMu.Lock()
						entry := activeCalls[key]
						activeMu.Unlock()
						if entry != nil {
							entry.cancel()
						}
					}
				}
			}
			continue
		}

		switch req.Method {
		case "initialize":
			proto := "2024-11-05"
			var initParams struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			if json.Unmarshal(req.Params, &initParams) == nil && initParams.ProtocolVersion != "" {
				proto = initParams.ProtocolVersion
			}
			_ = writeResp(rpcResponse{
				ID: req.ID,
				Result: map[string]any{
					"protocolVersion": proto,
					"capabilities": map[string]any{
						"tools": map[string]any{},
					},
					"serverInfo": map[string]any{
						"name":    name,
						"version": "1.0.0",
					},
				},
			})

		case "ping":
			_ = writeResp(rpcResponse{ID: req.ID, Result: map[string]any{}})

		case "tools/list":
			_ = writeResp(rpcResponse{
				ID: req.ID,
				Result: map[string]any{
					"tools": catalog,
				},
			})

		case "tools/call":
			var callParams struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &callParams); err != nil {
				_ = writeResp(rpcResponse{ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}})
				continue
			}
			if !platform && callParams.Name != "privacy_exec" {
				_ = writeResp(rpcResponse{ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool: " + callParams.Name}})
				continue
			}
			var execReq ExecRequest
			if err := json.Unmarshal(callParams.Arguments, &execReq); !platform && err != nil {
				_ = writeResp(rpcResponse{
					ID: req.ID,
					Result: map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "invalid arguments: " + err.Error()}},
					},
				})
				continue
			}

			reqID := append(json.RawMessage(nil), req.ID...)
			idKey := canonicalRPCID(reqID)
			callCtx, callCancel := context.WithCancel(context.Background())
			entry := &activeCallEntry{cancel: callCancel}

			activeMu.Lock()
			if prev, exists := activeCalls[idKey]; exists {
				prev.cancel()
			}
			activeCalls[idKey] = entry
			activeMu.Unlock()

			wg.Add(1)
			go func(id json.RawMessage, key string, ent *activeCallEntry, ctx context.Context, er ExecRequest) {
				defer wg.Done()
				defer ent.cancel()
				defer func() {
					activeMu.Lock()
					if activeCalls[key] == ent {
						delete(activeCalls, key)
					}
					activeMu.Unlock()
				}()

				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					_ = writeResp(rpcResponse{
						ID:    id,
						Error: &rpcError{Code: -32800, Message: "request cancelled"},
					})
					return
				}

				var execResp ExecResponse
				var callErr error
				if platform {
					execResp, callErr = callNative(ctx, httpClient, token, native.Call{Name: callParams.Name, Arguments: callParams.Arguments})
				} else {
					execResp, callErr = callBroker(ctx, httpClient, token, er)
				}
				if callErr != nil {
					if ctx.Err() != nil || errors.Is(callErr, context.Canceled) {
						_ = writeResp(rpcResponse{
							ID:    id,
							Error: &rpcError{Code: -32800, Message: "request cancelled"},
						})
						return
					}
					_ = writeResp(rpcResponse{
						ID: id,
						Result: map[string]any{
							"isError": true,
							"content": []map[string]any{{"type": "text", "text": name + " broker error: " + callErr.Error()}},
						},
					})
					return
				}
				if execResp.Error != "" {
					_ = writeResp(rpcResponse{
						ID: id,
						Result: map[string]any{
							"isError": true,
							"content": []map[string]any{{"type": "text", "text": execResp.Error}},
						},
					})
					return
				}
				resultText := execResp.Stdout
				if !platform {
					resultText = formatExecResult(execResp)
				}
				_ = writeResp(rpcResponse{ID: id, Result: map[string]any{"isError": false,
					"content": []map[string]any{{"type": "text", "text": resultText}},
				},
				})
			}(reqID, idKey, entry, callCtx, execReq)

		default:
			_ = writeResp(rpcResponse{
				ID:    req.ID,
				Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method},
			})
		}
	}
	wg.Wait()
	return scanner.Err()
}

func callBroker(ctx context.Context, client *http.Client, token string, req ExecRequest) (ExecResponse, error) {
	return postBroker(ctx, client, token, "/exec", req)
}
func postBroker(ctx context.Context, client *http.Client, token, path string, req any) (ExecResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return ExecResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://privacy-exec.local"+path, bytes.NewReader(body))
	if err != nil {
		return ExecResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(httpReq)
	if err != nil {
		return ExecResponse{}, err
	}
	defer resp.Body.Close()

	var out ExecResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ExecResponse{}, fmt.Errorf("decode broker response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK && out.Error == "" {
		out.Error = fmt.Sprintf("broker HTTP %d", resp.StatusCode)
	}
	return out, nil
}

func formatExecResult(r ExecResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "exit_code: %d", r.ExitCode)
	if r.TimedOut {
		b.WriteString(" (timed_out)")
	}
	if r.Stdout != "" {
		b.WriteString("\n--- stdout ---\n")
		b.WriteString(r.Stdout)
	}
	if r.Stderr != "" {
		b.WriteString("\n--- stderr ---\n")
		b.WriteString(r.Stderr)
	}
	return b.String()
}
