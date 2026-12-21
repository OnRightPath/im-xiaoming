package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func RunStdio(in io.Reader, out io.Writer) error {
	return runStdio(in, out, os.Getenv("IM_XIAOMING_NATIVE_SOCK"), os.Getenv("IM_XIAOMING_NATIVE_TOKEN"))
}

func runStdio(in io.Reader, out io.Writer, sockPath, token string) error {
	const name = "im-xiaoming"
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		},
		Timeout: 10 * time.Minute,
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
					"tools": Tools,
				},
			})

		case "tools/call":
			var callParams Call
			if err := json.Unmarshal(req.Params, &callParams); err != nil {
				_ = writeResp(rpcResponse{ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}})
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
			go func(id json.RawMessage, key string, ent *activeCallEntry, ctx context.Context, call Call) {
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

				response, callErr := callNative(ctx, httpClient, token, call)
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
				if response.Error != "" {
					_ = writeResp(rpcResponse{
						ID: id,
						Result: map[string]any{
							"isError": true,
							"content": []map[string]any{{"type": "text", "text": response.Error}},
						},
					})
					return
				}
				resultText := response.Text
				_ = writeResp(rpcResponse{ID: id, Result: map[string]any{"isError": false,
					"content": []map[string]any{{"type": "text", "text": resultText}},
				},
				})
			}(reqID, idKey, entry, callCtx, callParams)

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

func callNative(ctx context.Context, client *http.Client, token string, req Call) (reply, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return reply{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.local/native", bytes.NewReader(body))
	if err != nil {
		return reply{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(httpReq)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()

	var out reply
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return reply{}, fmt.Errorf("decode broker response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK && out.Error == "" {
		out.Error = fmt.Sprintf("broker HTTP %d", resp.StatusCode)
	}
	return out, nil
}
