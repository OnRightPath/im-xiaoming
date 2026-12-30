package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

// TestACPHelperProcess acts as a deterministic mock ACP agent subprocess when
// invoked with GO_WANT_ACP_HELPER=<mode>.
func TestACPHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_WANT_ACP_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)

	switch mode {
	case "init-stderr-fail":
		// Emit noisy stderr concurrently and exit with non-zero status before answering initialize.
		chunk := strings.Repeat("ERR_LINE_", 200) + "\n"
		for i := 0; i < 60; i++ {
			_, _ = os.Stderr.WriteString(chunk)
		}
		_, _ = os.Stderr.WriteString("FINAL_STDERR_TAIL_MARKER\n")
		os.Exit(2)
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	var writeMu sync.Mutex
	send := func(v any) {
		writeMu.Lock()
		_ = enc.Encode(v)
		writeMu.Unlock()
	}

	sessionNumber := 0
	if name := os.Getenv("GO_ACP_START_LOG"); name != "" {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			os.Exit(2)
		}
		fmt.Fprintln(f, os.Getpid())
		_ = f.Close()
	}
	curModel := "model-a"
	curMode := "code"
	curEffort := "medium"
	curSpeed := "off"
	makeConfigOptions := func() []map[string]any {
		return []map[string]any{
			{
				"type":         "select",
				"id":           "model",
				"name":         "Model",
				"category":     "model",
				"currentValue": curModel,
				"options": []map[string]any{
					{"value": "model-a", "name": "Model A"},
					{"value": "model-b", "name": "Model B"},
				},
			},
			{
				"type":         "select",
				"id":           "thought_level",
				"name":         "Thinking Effort",
				"category":     "thought_level",
				"currentValue": curEffort,
				"options": []map[string]any{
					{"value": "low", "name": "Low"},
					{"value": "medium", "name": "Medium"},
					{"value": "high", "name": "High"},
				},
			},
			{"type": "select", "id": "fast-mode", "name": "Fast mode", "currentValue": curSpeed, "options": []map[string]any{{"value": "off", "name": "Off"}, {"value": "on", "name": "On"}}},
		}
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			var initParams struct {
				ClientCapabilities struct {
					Plan json.RawMessage `json:"plan"`
				} `json:"clientCapabilities"`
			}
			_ = json.Unmarshal(req.Params, &initParams)
			if mode == "plan-updates" && len(initParams.ClientCapabilities.Plan) == 0 {
				send(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"error": map[string]any{"code": -32602, "message": "plan capability missing"},
				})
				continue
			}
			caps := map[string]any{
				"loadSession": mode == "config-reject" || mode == "resume-over-load" || mode == "resume-fallback-load" || mode == "load-disconnect" || mode == "resume-disconnect",
			}
			if mode == "resume-over-load" || mode == "resume-fallback-load" || mode == "resume-disconnect" {
				caps["sessionCapabilities"] = map[string]any{"resume": map[string]any{}}
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion":   sdk.ProtocolVersionNumber,
					"agentCapabilities": caps,
				},
			})
		case "session/resume":
			if mode == "resume-disconnect" {
				os.Exit(1)
			}
			if mode == "resume-fallback-load" {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32002, "message": "session not in process"},
				})
				continue
			}
			curModel = "model-b"
			curEffort = "high"
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": makeConfigOptions()}})
		case "session/load":
			if mode == "resume-over-load" || mode == "load-disconnect" || mode == "resume-disconnect" {
				os.Exit(1)
			}
			curModel = "model-b"
			curEffort = "high"
			send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": makeConfigOptions()}})
		case "session/new":
			sessionNumber++
			curModel, curMode, curEffort, curSpeed = "model-a", "code", "medium", "off"
			res := map[string]any{
				"sessionId": "mock-sess-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(sessionNumber),
			}
			if mode == "duplicate-id" {
				res["sessionId"] = "constant"
			}
			if mode == "config-reject" || mode == "model-effort" {
				res["modes"] = map[string]any{
					"currentModeId": curMode,
					"availableModes": []map[string]any{
						{"id": "code", "name": "Code"},
						{"id": "architect", "name": "Architect"},
					},
				}
				res["configOptions"] = makeConfigOptions()
				if mode == "model-effort" {
					choices := makeConfigOptions()[:1]
					if _, err := os.Stat(os.Getenv("GO_ACP_NEW_MODEL")); err == nil {
						choices[0]["options"] = append(choices[0]["options"].([]map[string]any), map[string]any{"value": "new-model", "name": "New Model"})
					}
					res["configOptions"] = choices
				}
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  res,
			})
			if mode == "block-stdin-after-session" {
				// Stop reading stdin forever so parent pipe writes block once buffer fills.
				time.Sleep(30 * time.Second)
				return
			}
			if mode == "slash" {
				time.Sleep(20 * time.Millisecond)
				send(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": res["sessionId"],
						"update": map[string]any{
							"sessionUpdate": "available_commands_update",
							"availableCommands": []any{
								map[string]any{"name": "/review", "description": "Review code", "input": map[string]string{"hint": "path"}},
							},
						},
					},
				})
			}
		case "session/set_mode":
			if mode == "minimal-no-config" {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "Method not found"},
				})
				continue
			}
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if mode == "config-reject" && p.ModeID != "code" && p.ModeID != "architect" {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "invalid mode: " + p.ModeID},
				})
				continue
			}
			curMode = p.ModeID
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
		case "session/set_config_option":
			if mode == "minimal-no-config" {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "Method not found"},
				})
				continue
			}
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if mode == "config-reject" || mode == "model-effort" {
				switch p.ConfigID {
				case "model":
					if p.Value == "model-reject" {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"error":   map[string]any{"code": -32602, "message": "unsupported model: " + p.Value},
						})
						continue
					}
					if p.Value == "model-silent-keep" {
						// Return success with configOptions still reporting the previous model.
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result":  map[string]any{"configOptions": makeConfigOptions()},
						})
						continue
					}
					if p.Value == "model-b" {
						curModel = "model-b"
						// Simulate a real agent resetting effort default when switching models.
						curEffort = "low"
					} else {
						curModel = p.Value
					}
				case "fast-mode":
					curSpeed = p.Value
				case "thought_level":
					if p.Value != "low" && p.Value != "medium" && p.Value != "high" {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"error":   map[string]any{"code": -32602, "message": "unsupported effort: " + p.Value},
						})
						continue
					}
					curEffort = p.Value
					if p.Value == "high" && curModel == "model-a" {
						curModel = "model-b"
					}
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"configOptions": makeConfigOptions()},
				})
				continue
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
		case "session/prompt":
			var p struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(req.Params, &p)
			promptText := ""
			if len(p.Prompt) > 0 {
				promptText = p.Prompt[0].Text
			}

			switch mode {
			case "agy-denied":
				warning := "\n⚠ PERMISSION_DENIED (code 403): The caller does not have permission\n"
				if promptText == "expired" {
					promptText, warning = "denied", "\n⚠ Authentication expired. Please log back in.\n"
				}
				for _, text := range []string{promptText, warning} {
					if text != "denied" {
						send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
							"sessionId": p.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}},
						}})
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"stopReason": "end_turn"}})
			case "background":
				update := func(data any) {
					send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": p.SessionID, "update": data}})
				}
				goal := func(status string) {
					update(map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"goal": map[string]string{"status": status}}})
				}
				if promptText == "start" {
					goal("active")
				}
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"stopReason": "end_turn"}})
				if promptText == "start" {
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "after prompt"}})
					goal("paused")
				}
			case "slash":
				if promptText != "/review src/main.go" {
					send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32602, "message": "wrong command"}})
					continue
				}
				send(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update":    map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}},
					},
				})
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"stopReason": "end_turn"}})
			case "codex-progress":
				if !strings.Contains(promptText, "update_plan") || strings.Count(promptText, "<im-xiaoming-plan>") != 1 {
					send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32602, "message": "missing or repeated plan guidance"}})
					continue
				}
				chunk := func(phase, text string) {
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": p.SessionID, "update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"_meta":         map[string]any{"codex": map[string]string{"phase": phase}},
							"content":       map[string]string{"type": "text", "text": text},
						}},
					})
				}
				chunk("commentary", "<im-xiao")
				chunk("commentary", `ming-plan>[{"content":"检查","status":"completed"},{"content":"验证","status":"in_progress"}]</im-`)
				chunk("commentary", "xiaoming-plan>")
				chunk("final_answer", "1. 普通列表\n2. 第二项")
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"stopReason": "end_turn"}})
			case "plan-updates":
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "plan_update",
							"plan": map[string]any{
								"type": "markdown", "planId": "approved-plan",
								"content": "1. Inspect the workspace\n2. Implement the approved plan",
							},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			case "delayed-stale-on-cancel":
				if strings.Contains(promptText, "TURN_A") {
					// Wait long enough for caller ctx cancellation, then emit a late stale chunk.
					time.Sleep(150 * time.Millisecond)
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "STALE_FROM_TURN_A"},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{"stopReason": "cancelled"},
					})
				} else {
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "FRESH_TURN_B"},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}
			case "usage-and-cost":
				turnNum := 1
				if strings.Contains(promptText, "T2") {
					turnNum = 2
				} else if strings.Contains(promptText, "T3") {
					turnNum = 3
				}
				cumCost := map[int]float64{1: 0.10, 2: 0.25, 3: 0.40}[turnNum]
				if turnNum == 1 {
					// Intermediate update inside turn 1 before final 0.10.
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "usage_update",
								"used":          1000,
								"size":          100000,
								"cost":          map[string]any{"amount": 0.04, "currency": "USD"},
							},
						},
					})
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "usage_update",
							"used":          5000 * turnNum,
							"size":          100000,
							"cost":          map[string]any{"amount": cumCost, "currency": "USD"},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"usage": map[string]any{
							"inputTokens":      1000 * turnNum,
							"outputTokens":     200 * turnNum,
							"totalTokens":      1200 * turnNum,
							"cachedReadTokens": 600 * turnNum,
						},
					},
				})
			case "config-reject":
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content": map[string]any{
								"type": "text",
								"text": fmt.Sprintf("model=%s;mode=%s;effort=%s", curModel, curMode, curEffort),
							},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			case "minimal-no-config":
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "MINIMAL_OK"},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			default:
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}
		}
	}
}

func helperAgentRecord(id, mode string) *store.AgentRecord {
	return &store.AgentRecord{
		ID:      id,
		Command: os.Args[0],
		Args:    []string{"-test.run=TestACPHelperProcess"},
		Env:     map[string]string{"GO_WANT_ACP_HELPER": mode},
	}
}

func testAdminTenant(t *testing.T) *tenant.Context {
	t.Helper()
	ws := t.TempDir()
	return &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: ws,
		SkillsRoot:    filepath.Join(ws, "skills"),
		RuntimeRoot:   filepath.Join(ws, "runtime"),
		AllowedAgents: []string{"*"},
	}
}

// [T-01] Every started ACP subprocess must have a single wait owner and be reaped cleanly.
func TestACP_SubprocessReapingOnProbeAndClose(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("mock-probe", "ok")

	for i := 0; i < 20; i++ {
		c, err := a.spawnConn(context.Background(), actor.RunRequest{
			Tenant:   tc,
			ThreadID: fmt.Sprintf("probe-%d", i),
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
		})
		require.NoError(t, err)
		pid := c.cmd.Process.Pid
		c.close()

		select {
		case <-c.waitDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: subprocess %d was not reaped", i, pid)
		}
		c.procMu.Lock()
		reaped := c.reaped
		timerCleared := c.killTimer == nil
		c.procMu.Unlock()
		require.True(t, reaped, "iteration %d: expected reaped=true", i)
		require.True(t, timerCleared, "iteration %d: expected killTimer stopped and cleared", i)

		// Verify process is no longer present as a zombie in /proc.
		_, statErr := os.Stat(fmt.Sprintf("/proc/%d", pid))
		require.Error(t, statErr, "iteration %d: expected reaped pid %d to disappear from /proc", i, pid)
	}
}

// [T-02] Blocked ACP stdin writes must not hang CancelThread or context-cancelled RunTurn.
func TestACP_CancelThreadAndRunTurnUnblockOnBlockedStdin(t *testing.T) {
	t.Run("CancelThread watchdog closes blocked stdin connection", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		a.cancelTimeout = 150 * time.Millisecond
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-block", "block-stdin-after-session")
		req := actor.RunRequest{
			Tenant:   tc,
			ThreadID: "th-block-1",
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
			// Oversized prompt (>256 KiB) overflows Linux pipe buffer (64 KiB) so stdin.Write blocks!
			Prompt: strings.Repeat("X", 512*1024),
		}

		turnDone := make(chan error, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			_, err := a.RunTurn(ctx, req)
			turnDone <- err
		}()

		// Wait until connection is pooled and has a session ID (i.e. entered Prompt and blocked on stdin).
		key := poolKey{userID: tc.UserID, threadID: req.ThreadID, agentID: ag.ID}
		require.Eventually(t, func() bool {
			a.mu.Lock()
			c := a.conns[key]
			a.mu.Unlock()
			return c != nil && c.sessionIDValue() != ""
		}, 3*time.Second, 15*time.Millisecond)

		start := time.Now()
		cancel()
		a.CancelThread(tc.UserID, req.ThreadID, ag.ID)
		require.Less(t, time.Since(start), 2*time.Second, "CancelThread must return within bounded deadline")

		select {
		case err := <-turnDone:
			require.Error(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("RunTurn hung on blocked stdin after CancelThread")
		}
	})

	t.Run("Context cancellation alone (shutdown path) unblocks blocked stdin", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		a.cancelTimeout = 150 * time.Millisecond
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-block-ctx", "block-stdin-after-session")
		req := actor.RunRequest{
			Tenant:   tc,
			ThreadID: "th-block-2",
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
			Prompt:   strings.Repeat("Y", 512*1024),
		}

		ctx, cancel := context.WithCancel(context.Background())
		turnDone := make(chan error, 1)
		go func() {
			_, err := a.RunTurn(ctx, req)
			turnDone <- err
		}()

		key := poolKey{userID: tc.UserID, threadID: req.ThreadID, agentID: ag.ID}
		require.Eventually(t, func() bool {
			a.mu.Lock()
			c := a.conns[key]
			a.mu.Unlock()
			return c != nil && c.sessionIDValue() != ""
		}, 3*time.Second, 15*time.Millisecond)

		cancel()
		select {
		case err := <-turnDone:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("RunTurn hung on blocked stdin after ctx cancellation")
		}
	})
}

// [T-03] Cancelled prompts must evict and close the connection so late notifications cannot contaminate the next turn.
func TestACP_CancelledPromptEvictsConnectionPreventingContamination(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
	defer a.CloseAll()

	tc := testAdminTenant(t)
	ag := helperAgentRecord("mock-stale", "delayed-stale-on-cancel")

	ctxA, cancelA := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelA()
	_, errA := a.RunTurn(ctxA, actor.RunRequest{
		Tenant:   tc,
		ThreadID: "th-cancel",
		Agent:    ag,
		CWD:      tc.WorkspaceRoot,
		Prompt:   "TURN_A",
	})
	require.ErrorIs(t, errA, context.DeadlineExceeded)

	// Connection must have been evicted on cancellation.
	total, _ := a.PoolStats()
	require.Equal(t, 0, total, "cancelled turn must evict connection from pool")

	// Next turn on the same thread spawns a fresh connection and must never see STALE_FROM_TURN_A.
	var turnBText strings.Builder
	resB, errB := a.RunTurn(context.Background(), actor.RunRequest{
		Tenant:   tc,
		ThreadID: "th-cancel",
		Agent:    ag,
		CWD:      tc.WorkspaceRoot,
		Prompt:   "TURN_B",
		OnEvent: func(ev actor.StreamEvent) {
			if ev.Type == "text_delta" {
				if m, ok := ev.Data.(map[string]string); ok {
					turnBText.WriteString(m["text"])
				}
			}
		},
	})
	require.NoError(t, errB)
	require.Equal(t, "end_turn", resB.StopReason)
	require.Equal(t, "FRESH_TURN_B", turnBText.String())
	require.NotContains(t, turnBText.String(), "STALE_FROM_TURN_A")
}

// [T-04] Context occupancy stays separate from output tokens, resp.Usage populates tokens,
// and cumulative session Cost.Amount produces per-turn deltas.
func TestACP_UsageAccountingDeltasAndContextSeparation(t *testing.T) {
	t.Run("context-only usage update does not create output tokens and ignores non-USD", func(t *testing.T) {
		client := &connClient{acpSessionID: "s"}
		turn := client.beginTurn(actor.RunRequest{})
		err := client.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s",
			Update: sdk.SessionUpdate{
				UsageUpdate: &sdk.SessionUsageUpdate{
					Used: 42000,
					Size: 200000,
					Cost: &sdk.Cost{Amount: 1.50, Currency: "EUR"},
				},
			},
		})
		require.NoError(t, err)
		snap := turn.snapshot()
		require.EqualValues(t, 42000, snap.ContextUsed)
		require.EqualValues(t, 200000, snap.ContextSize)
		require.EqualValues(t, 0, snap.OutputTokens, "context occupancy must not be recorded as output tokens")
		require.EqualValues(t, 0, snap.InputTokens)
		require.InDelta(t, 0.0, snap.CostUSD, 1e-9, "non-USD currency must not be recorded as USD")
	})

	t.Run("three turns with cumulative cost 0.10, 0.25, 0.40 total 0.40 and capture resp.Usage", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-usage", "usage-and-cost")

		var totalCost float64
		var lastSID string
		for i, prompt := range []string{"T1", "T2", "T3"} {
			res, err := a.RunTurn(context.Background(), actor.RunRequest{
				Tenant:       tc,
				ThreadID:     "th-usage",
				Agent:        ag,
				ACPSessionID: lastSID,
				CWD:          tc.WorkspaceRoot,
				Prompt:       prompt,
			})
			require.NoError(t, err)
			lastSID = res.ACPSessionID
			require.EqualValues(t, 1000, res.InputTokens)
			require.EqualValues(t, 200, res.OutputTokens)
			require.EqualValues(t, 600, res.CachedReadTokens)
			require.True(t, res.TokenUsageReported)
			require.True(t, res.CostReported)
			require.EqualValues(t, 5000*(i+1), res.ContextUsed)
			require.EqualValues(t, 100000, res.ContextSize)
			totalCost += res.CostUSD
		}
		require.InDelta(t, 0.40, totalCost, 1e-9)
	})
}

// [T-05] CreateTerminal racing with shutdown must reject creation and kill+reap the started subprocess.
func TestACP_CreateTerminalShutdownRace(t *testing.T) {
	tc := testAdminTenant(t)
	started := make(chan struct{})
	release := make(chan struct{})

	c := &connClient{
		tc:        tc,
		cwd:       tc.WorkspaceRoot,
		terminals: make(map[string]*acpTerm),
		onBeforeRegisterTerminal: func() {
			close(started)
			<-release
		},
	}

	var createErr error
	createDone := make(chan struct{})
	go func() {
		defer close(createDone)
		_, createErr = c.CreateTerminal(context.Background(), sdk.CreateTerminalRequest{
			Command: "/bin/sleep",
			Args:    []string{"60"},
		})
	}()

	<-started
	c.close()
	close(release)

	select {
	case <-createDone:
	case <-time.After(3 * time.Second):
		t.Fatal("CreateTerminal hung after shutdown race")
	}
	require.Error(t, createErr)

	// Subsequent CreateTerminal calls after close must also fail immediately.
	_, errAfter := c.CreateTerminal(context.Background(), sdk.CreateTerminalRequest{
		Command: "/bin/echo",
		Args:    []string{"hi"},
	})
	require.Error(t, errAfter)
}

// [T-06] Bounded tail buffers for terminal output (UTF-8 safe + Truncated) and race-free main stderr.
func TestACP_TailBufferAndBoundedTerminalOutput(t *testing.T) {
	// 1. UTF-8 boundary preservation on tail truncation.
	tb := newTailBuffer(5)
	_, err := tb.Write([]byte("a中文")) // 1 + 3 + 3 = 7 bytes; last 5 bytes split '中'
	require.NoError(t, err)
	out, truncated := tb.Snapshot()
	require.True(t, truncated)
	require.True(t, utf8.ValidString(out))
	require.Equal(t, "文", out)
	require.LessOrEqual(t, len(out), 5)

	// 2. Terminal honors OutputByteLimit and sets Truncated=true.
	tc := testAdminTenant(t)
	c := &connClient{
		tc:        tc,
		cwd:       tc.WorkspaceRoot,
		terminals: make(map[string]*acpTerm),
	}
	defer c.close()

	limit := 32
	resp, err := c.CreateTerminal(context.Background(), sdk.CreateTerminalRequest{
		Command:         "/bin/sh",
		Args:            []string{"-c", `printf '0123456789%.0s' $(seq 1 50); printf 'TAIL_END'`},
		OutputByteLimit: &limit,
	})
	require.NoError(t, err)
	_, err = c.WaitForTerminalExit(context.Background(), sdk.WaitForTerminalExitRequest{TerminalId: resp.TerminalId})
	require.NoError(t, err)

	outResp, err := c.TerminalOutput(context.Background(), sdk.TerminalOutputRequest{TerminalId: resp.TerminalId})
	require.NoError(t, err)
	require.True(t, outResp.Truncated)
	require.LessOrEqual(t, len(outResp.Output), limit)
	require.True(t, strings.HasSuffix(outResp.Output, "TAIL_END"))
	require.True(t, utf8.ValidString(outResp.Output))

	// 3. Main ACP init failure with concurrent verbose stderr passes -race and caps stderr size.
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
	defer a.CloseAll()
	_, spawnErr := a.spawnConn(context.Background(), actor.RunRequest{
		Tenant:   tc,
		ThreadID: "probe-stderr",
		Agent:    helperAgentRecord("mock-stderr", "init-stderr-fail"),
		CWD:      tc.WorkspaceRoot,
	})
	require.Error(t, spawnErr)
	require.Contains(t, spawnErr.Error(), "FINAL_STDERR_TAIL_MARKER")
	require.LessOrEqual(t, len(spawnErr.Error()), maxACPStderrBytes+512)
}

// [T-12] acquireConn reserves inFlight and refreshes lastUsed under a.mu so EvictIdle cannot close it.
func TestACP_AcquireConnReservesBeforeEvictIdle(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), time.Minute)
	dir := t.TempDir()
	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	ag := &store.AgentRecord{ID: "a1", Command: "/nonexistent"}

	live := newMockLiveConn(t)
	live.cwd = dir
	l, err := a.prepareLaunch(t.Context(), actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th-reserve", CWD: dir})
	require.NoError(t, err)
	live.configHash = l.config
	live.lastUsed.Store(time.Now().Add(-30 * time.Second).UnixNano())

	key := poolKey{userID: 1, threadID: "th-reserve", agentID: "a1"}
	a.mu.Lock()
	a.conns[key] = live
	a.mu.Unlock()

	got, err := a.acquireConn(context.Background(), actor.RunRequest{
		Tenant: tc, ThreadID: "th-reserve", Agent: ag, CWD: dir,
	})
	require.NoError(t, err)
	require.Same(t, live, got)
	require.Equal(t, int32(1), got.inFlight.Load())

	// Concurrent EvictIdle immediately after acquireConn must NOT evict the reserved connection.
	evicted := a.EvictIdle(time.Nanosecond)
	require.Equal(t, 0, evicted)
	require.True(t, got.isAlive())

	// After releasing reservation and letting TTL pass, EvictIdle evicts it.
	got.inFlight.Add(-1)
	got.lastUsed.Store(time.Now().Add(-10 * time.Minute).UnixNano())
	require.Equal(t, 1, a.EvictIdle(time.Minute))
	require.False(t, got.alive.Load())
}

// [T-13] ReadTextFile honors 1-based Line, Limit, empty/EOF/out-of-range, and max byte cap.
func TestTitleRequestsHaveNoWorkspaceTools(t *testing.T) {
	client := &connClient{noHostTools: true, tc: testAdminTenant(t), agent: &store.AgentRecord{Backend: "acp"}}
	require.Empty(t, client.sessionMCPServers())
	_, err := client.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: "note", Content: "title"})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	_, err = client.ReadTextFile(t.Context(), sdk.ReadTextFileRequest{Path: "note"})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	_, err = client.CreateTerminal(t.Context(), sdk.CreateTerminalRequest{Command: "true"})
	require.Error(t, err)
	response, err := client.RequestPermission(t.Context(), sdk.RequestPermissionRequest{})
	require.NoError(t, err)
	require.NotNil(t, response.Outcome.Cancelled)
}

func TestACP_ReadTextFileLineRangeAndBounds(t *testing.T) {
	tc := testAdminTenant(t)
	c := &connClient{tc: tc, cwd: tc.WorkspaceRoot}

	// Build 10,000-line fixture.
	var sb strings.Builder
	for i := 1; i <= 10000; i++ {
		fmt.Fprintf(&sb, "line-%05d\n", i)
	}
	bigFile := filepath.Join(tc.WorkspaceRoot, "big.log")
	require.NoError(t, os.WriteFile(bigFile, []byte(sb.String()), 0o644))

	emptyFile := filepath.Join(tc.WorkspaceRoot, "empty.txt")
	require.NoError(t, os.WriteFile(emptyFile, nil, 0o644))

	noTrailFile := filepath.Join(tc.WorkspaceRoot, "notrail.txt")
	require.NoError(t, os.WriteFile(noTrailFile, []byte("one\ntwo\nthree"), 0o644))

	intPtr := func(v int) *int { return &v }

	// Lines 101..110 (10 lines).
	resp, err := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path:  bigFile,
		Line:  intPtr(101),
		Limit: intPtr(10),
	})
	require.NoError(t, err)
	gotLines := strings.Split(strings.TrimSuffix(resp.Content, "\n"), "\n")
	require.Len(t, gotLines, 10)
	require.Equal(t, "line-00101", gotLines[0])
	require.Equal(t, "line-00110", gotLines[9])

	// Empty file.
	respEmpty, err := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path:  emptyFile,
		Line:  intPtr(1),
		Limit: intPtr(10),
	})
	require.NoError(t, err)
	require.Equal(t, "", respEmpty.Content)

	// Out-of-range start line.
	respOOR, err := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path:  bigFile,
		Line:  intPtr(20000),
		Limit: intPtr(5),
	})
	require.NoError(t, err)
	require.Equal(t, "", respOOR.Content)

	// Limit=0 returns empty.
	respZero, err := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path:  bigFile,
		Line:  intPtr(1),
		Limit: intPtr(0),
	})
	require.NoError(t, err)
	require.Equal(t, "", respZero.Content)

	// File without trailing newline at EOF boundary.
	respEOF, err := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path:  noTrailFile,
		Line:  intPtr(2),
		Limit: intPtr(10),
	})
	require.NoError(t, err)
	require.Equal(t, "two\nthree", respEOF.Content)

	// Byte-cap helper test with UTF-8 boundary.
	utf8File := filepath.Join(tc.WorkspaceRoot, "utf8.txt")
	require.NoError(t, os.WriteFile(utf8File, []byte("aaaa中文世界\n"), 0o644))
	capped, err := readBoundedTextLines(utf8File, nil, nil, 6) // 4 ASCII + 2 bytes of 3-byte '中' -> trims to 4 bytes
	require.NoError(t, err)
	require.True(t, utf8.ValidString(capped))
	require.Equal(t, "aaaa", capped)
	require.LessOrEqual(t, len(capped), 6)

	// FIFO in workspace must fail immediately with ErrNotRegularFile (never hang).
	fifoPath := filepath.Join(tc.WorkspaceRoot, "acp-hang.fifo")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o644))
	_, fifoErr := c.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: fifoPath})
	require.ErrorIs(t, fifoErr, tenant.ErrNotRegularFile)
}

// [T-14] Explicit model/mode/effort rejection must fail RunTurn instead of silently running
// with the previous configuration, while minimal agents without config options still work.
func TestACP_ExplicitConfigFailureDoesNotRunWrongModel(t *testing.T) {
	t.Run("rejects failed and unconfirmed model/mode/effort switches while keeping live meta accurate", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-cfg", "config-reject")
		key := poolKey{userID: tc.UserID, threadID: "th-cfg", agentID: ag.ID}

		// 1. Explicit JSON-RPC error when rejecting model-reject must abort BEFORE Prompt.
		var leakedText strings.Builder
		_, err := a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:   tc,
			ThreadID: "th-cfg",
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
			Model:    "model-reject",
			Prompt:   "should not execute",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						leakedText.WriteString(m["text"])
					}
				}
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "model-reject")
		require.Empty(t, leakedText.String(), "Prompt must not execute when model switch is rejected")

		// Session remains pooled with accurate state (still model-a, never claiming model-reject).
		a.mu.Lock()
		conn := a.conns[key]
		a.mu.Unlock()
		require.NotNil(t, conn)
		_, appliedModel, _ := conn.appliedConfig()
		require.Equal(t, "model-a", appliedModel)
		require.Equal(t, "model-a", findConfigOptionCurrentValue(conn.snapshotMeta(), "model"))
		sid := conn.sessionIDValue()
		require.NotEmpty(t, sid)

		// 2. Silent refusal (agent returns 200 with configOptions still showing model-a) must also fail.
		_, err = a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:       tc,
			ThreadID:     "th-cfg",
			ACPSessionID: sid,
			Agent:        ag,
			CWD:          tc.WorkspaceRoot,
			Model:        "model-silent-keep",
			Prompt:       "should not execute either",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						leakedText.WriteString(m["text"])
					}
				}
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "model-silent-keep")
		require.Contains(t, err.Error(), "model-a")
		require.Empty(t, leakedText.String())
		_, appliedModel, _ = conn.appliedConfig()
		require.Equal(t, "model-a", appliedModel)

		// 3. Explicit mode rejection fails cleanly without updating CurrentMode.
		_, err = a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:       tc,
			ThreadID:     "th-cfg",
			ACPSessionID: sid,
			Agent:        ag,
			CWD:          tc.WorkspaceRoot,
			Mode:         "bad-mode",
			Prompt:       "bad mode",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "bad-mode")
		appliedMode, _, _ := conn.appliedConfig()
		require.Equal(t, "code", appliedMode)
		require.Equal(t, "code", conn.snapshotMeta().CurrentMode)

		// 4. Explicit effort rejection fails cleanly without claiming unapplied effort.
		_, err = a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:         tc,
			ThreadID:       "th-cfg",
			ACPSessionID:   sid,
			Agent:          ag,
			CWD:            tc.WorkspaceRoot,
			ThinkingEffort: "bad-effort",
			Prompt:         "bad effort",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "bad-effort")
		_, _, appliedEffort := conn.appliedConfig()
		require.Equal(t, "medium", appliedEffort)
		require.Equal(t, "medium", findConfigOptionCurrentValue(conn.snapshotMeta(), "thought_level"))

		// 5. Valid switch to model-b (which resets effort to low) + ThinkingEffort=high + Mode=architect
		// applies all three and executes Prompt with confirmed config.
		var okText strings.Builder
		res, err := a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:         tc,
			ThreadID:       "th-cfg",
			ACPSessionID:   sid,
			Agent:          ag,
			CWD:            tc.WorkspaceRoot,
			Mode:           "architect",
			Model:          "model-b",
			ThinkingEffort: "high",
			FastMode:       "on",
			Prompt:         "run valid config",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						okText.WriteString(m["text"])
					}
				}
			},
		})
		require.NoError(t, err)
		require.Equal(t, "model=model-b;mode=architect;effort=high", okText.String())
		require.Equal(t, "architect", res.Meta.CurrentMode)
		require.Equal(t, "model-b", findConfigOptionCurrentValue(res.Meta, "model"))
		require.Equal(t, "high", findConfigOptionCurrentValue(res.Meta, "thought_level"))
		require.Equal(t, "on", findConfigOptionCurrentValue(res.Meta, "fast-mode"))
		res, err = a.RunTurn(context.Background(), actor.RunRequest{Tenant: tc, ThreadID: "th-cfg", ACPSessionID: sid, Agent: ag, CWD: tc.WorkspaceRoot, FastMode: "off", Prompt: "disable fast mode"})
		require.NoError(t, err)
		require.Equal(t, "off", findConfigOptionCurrentValue(res.Meta, "fast-mode"))
	})

	t.Run("minimal agent without advertised configOptions returning method-not-found still succeeds", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-minimal", "minimal-no-config")

		var got strings.Builder
		res, err := a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:   tc,
			ThreadID: "th-minimal",
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
			Mode:     "code",
			Model:    "studio-pro",
			Prompt:   "hello minimal",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						got.WriteString(m["text"])
					}
				}
			},
		})
		require.NoError(t, err)
		require.Equal(t, "end_turn", res.StopReason)
		require.Equal(t, "MINIMAL_OK", got.String())
	})

	t.Run("ProfileTitle automatically lowers advertised thinking effort when unspecified", func(t *testing.T) {
		a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
		defer a.CloseAll()

		tc := testAdminTenant(t)
		ag := helperAgentRecord("mock-title-effort", "config-reject")

		var got strings.Builder
		res, err := a.RunTurn(context.Background(), actor.RunRequest{
			Tenant:   tc,
			ThreadID: "title-effort-check",
			Agent:    ag,
			CWD:      tc.WorkspaceRoot,
			Profile:  actor.ProfileTitle,
			Model:    "model-a",
			Prompt:   "generate concise title",
			OnEvent: func(ev actor.StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						got.WriteString(m["text"])
					}
				}
			},
		})
		require.NoError(t, err)
		require.Equal(t, "end_turn", res.StopReason)
		require.Equal(t, "model=model-a;mode=code;effort=low", got.String())
	})
}

func TestACP_CreateTerminalSandboxesNonAdmin(t *testing.T) {
	tmp := t.TempDir()
	aliceWS := filepath.Join(tmp, "ws-alice")
	bobWS := filepath.Join(tmp, "ws-bob")
	require.NoError(t, os.MkdirAll(aliceWS, 0o755))
	require.NoError(t, os.MkdirAll(bobWS, 0o755))
	bobSecret := filepath.Join(bobWS, "secret.txt")
	require.NoError(t, os.WriteFile(bobSecret, []byte("bob-top-secret"), 0o600))

	tc := &tenant.Context{
		UserID:        22,
		Username:      "alice",
		Role:          tenant.RoleUser,
		WorkspaceRoot: aliceWS,
		SkillsRoot:    filepath.Join(tmp, "skills-alice"),
		RuntimeRoot:   filepath.Join(tmp, "runtime-alice"),
	}
	sb := sandbox.NewEngine(sandbox.ModeStrict, false)
	_, bwrapOK := sb.Probe()
	a := NewAdapter(policy.NewGate(nil), sb, time.Minute)
	defer a.CloseAll()

	c := &connClient{
		adapter:   a,
		tc:        tc,
		cwd:       aliceWS,
		terminals: make(map[string]*acpTerm),
	}
	defer c.close()

	resp, err := c.CreateTerminal(context.Background(), sdk.CreateTerminalRequest{
		Command: "/bin/sh",
		Args:    []string{"-c", "test ! -e '" + bobSecret + "' && printf SANDBOXED_OK"},
	})
	if !bwrapOK {
		require.ErrorIs(t, err, sandbox.ErrSandboxUnavailable, "non-admin CreateTerminal must fail closed when bwrap is unavailable")
		return
	}
	require.NoError(t, err)
	exitResp, err := c.WaitForTerminalExit(context.Background(), sdk.WaitForTerminalExitRequest{TerminalId: resp.TerminalId})
	require.NoError(t, err)
	require.NotNil(t, exitResp.ExitCode)
	require.Equal(t, 0, *exitResp.ExitCode)
	outResp, err := c.TerminalOutput(context.Background(), sdk.TerminalOutputRequest{TerminalId: resp.TerminalId})
	require.NoError(t, err)
	require.Equal(t, "SANDBOXED_OK", outResp.Output)
}

func TestACPSlashCommandDiscoveryAndSessionUpdates(t *testing.T) {
	adapter := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer adapter.CloseAll()
	tc := testAdminTenant(t)
	agent := helperAgentRecord("agent", "slash")
	probe := func(thread string) []actor.SlashCommand {
		meta, err := adapter.ProbeAgent(context.Background(), tc, agent, "", "", thread, actor.ProbeCached)
		require.NoError(t, err)
		return meta.Commands
	}
	defaults := []actor.SlashCommand{{Name: "review", Description: "Review code", InputHint: "path"}}
	require.Equal(t, defaults, probe(""))
	_, err := adapter.RunTurn(context.Background(), actor.RunRequest{
		Tenant: tc, Agent: agent, Profile: actor.ProfileChat, ThreadID: "thread", Prompt: "/review src/main.go",
	})
	require.NoError(t, err)
	require.Empty(t, probe("thread"))
	require.Equal(t, defaults, probe("other"))
}

func TestACPRejectsModelChangedByReasoningPreset(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("preset", "config-reject")
	_, err := a.RunTurn(context.Background(), actor.RunRequest{
		Tenant: tc, Agent: ag, ThreadID: "th", Model: "model-a", ThinkingEffort: "high", Prompt: "never run",
	})
	require.ErrorContains(t, err, "model-b")
	meta, err := a.ProbeAgent(context.Background(), tc, ag, tc.WorkspaceRoot, "", "", actor.ProbeCached)
	require.NoError(t, err)
	require.Equal(t, "model-b", findConfigOptionCurrentValue(meta, "model"))
	a.ResetThread(tc.UserID, "th")
}

func TestACPLoadRestoresLiveSettingsAndDropsPreviousDefaults(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("session-load", "config-reject")
	req := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th", ACPSessionID: "loaded"}
	c, err := a.spawnConn(context.Background(), req)
	require.NoError(t, err)
	defer c.close()
	c.setAppliedMode("stale")
	sid, fresh, err := c.ensureSession(context.Background(), req)
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, "loaded", sid)
	mode, model, effort := c.appliedConfig()
	require.Empty(t, mode)
	require.Empty(t, c.snapshotMeta().CurrentMode)
	require.Equal(t, "model-b", model)
	require.Equal(t, "high", effort)
	c.installSession("minimal", nil, nil, false)
	require.Empty(t, c.snapshotMeta().ConfigOptions)
}

func TestACPProbeCacheRespectsWorkspaceAndAuthChange(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("meta", "config-reject")
	ctx := context.Background()
	_, err := a.ProbeAgent(ctx, nil, ag, "", "", "", actor.ProbeCached)
	require.ErrorIs(t, err, tenant.ErrUnauthenticated)
	first, err := a.ProbeAgent(ctx, tc, ag, "", "", "", actor.ProbeCached)
	require.NoError(t, err)
	second, err := a.ProbeAgent(ctx, tc, ag, tc.WorkspaceRoot, "", "", actor.ProbeCached)
	require.NoError(t, err)
	require.Same(t, first, second)
	other, err := a.ProbeAgent(ctx, tc, ag, t.TempDir(), "", "", actor.ProbeCached)
	require.NoError(t, err)
	require.NotSame(t, first, other)
	finish, err := a.beginAuthChange("", ag.ID)
	require.NoError(t, err)
	require.False(t, a.HasLiveMeta(tc, ag.ID))
	_, err = a.ProbeAgent(ctx, tc, ag, "", "", "", actor.ProbeCached)
	require.ErrorIs(t, err, ErrAuthBusy)
	finish()
	require.False(t, a.HasLiveMeta(tc, ag.ID))
}

func TestACPRejectsInvalidWorkspaceBeforeCreatingDirectories(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	tc.Role = tenant.RoleUser
	outside := filepath.Join(t.TempDir(), "not-a-workspace")
	_, err := a.spawnConn(context.Background(), actor.RunRequest{Tenant: tc, Agent: helperAgentRecord("cwd", "ok"), CWD: outside})
	require.ErrorIs(t, err, tenant.ErrPathEscape)
	require.NoDirExists(t, outside)
}

func TestProbeDiscoversEffortForSelectedModel(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("relay", "model-effort")
	probe := func(model string) *actor.AgentMeta {
		meta, err := a.ProbeAgent(context.Background(), tc, ag, tc.WorkspaceRoot, model, "", actor.ProbeCached)
		require.NoError(t, err)
		return meta
	}
	initial := probe("model-a")
	require.Empty(t, findEffortConfigOptionID(initial))
	selected := probe("model-b")
	require.Equal(t, "model-b", findConfigOptionCurrentValue(selected, "model"))
	require.Equal(t, "low", findConfigOptionCurrentValue(selected, findEffortConfigOptionID(selected)))
	require.Len(t, selected.ConfigOptions[1].Options, 3)
	require.Same(t, selected, probe("model-b"))
	require.Empty(t, findEffortConfigOptionID(probe("model-a")))
	require.Empty(t, findEffortConfigOptionID(initial))
}

func TestAgyPermissionDeniedInEndTurn(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("antigravity", "agy-denied")
	ag.Backend = "antigravity"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := actor.RunRequest{Tenant: tc, ThreadID: "agy", Agent: ag, CWD: tc.WorkspaceRoot, Profile: actor.ProfileChat, Prompt: "denied"}
	_, err := a.RunTurn(ctx, req)
	require.ErrorContains(t, err, "403 PERMISSION_DENIED")
	req.Prompt = "expired"
	_, err = a.RunTurn(ctx, req)
	require.ErrorContains(t, err, "登录已过期")
	req.Prompt = "The message you quoted is:"
	_, err = a.RunTurn(ctx, req)
	require.NoError(t, err)
}

func TestACPPrefersResumeSessionOverLoadSession(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("session-resume", "resume-over-load")
	req := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th-resume", ACPSessionID: "resumed-1"}
	c, err := a.spawnConn(context.Background(), req)
	require.NoError(t, err)
	defer c.close()
	require.True(t, c.supportsResume)
	require.True(t, c.supportsLoad)

	sid, fresh, err := c.ensureSession(context.Background(), req)
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, "resumed-1", sid)
	_, model, effort := c.appliedConfig()
	require.Equal(t, "model-b", model)
	require.Equal(t, "high", effort)
	require.True(t, c.isAlive())
}

func TestACPResumeFallsBackToLoadWhenConnectionAlive(t *testing.T) {
	a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("session-resume-fallback", "resume-fallback-load")
	req := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th-fallback", ACPSessionID: "loaded-2"}
	c, err := a.spawnConn(context.Background(), req)
	require.NoError(t, err)
	defer c.close()

	sid, fresh, err := c.ensureSession(context.Background(), req)
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, "loaded-2", sid)
	_, model, effort := c.appliedConfig()
	require.Equal(t, "model-b", model)
	require.Equal(t, "high", effort)
}

func TestACPSessionRestoreFailsFastWhenPeerDisconnects(t *testing.T) {
	for _, mode := range []string{"load-disconnect", "resume-disconnect"} {
		t.Run(mode, func(t *testing.T) {
			a := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
			defer a.CloseAll()
			tc := testAdminTenant(t)
			ag := helperAgentRecord("session-"+mode, mode)
			req := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th-" + mode, ACPSessionID: "dead-sess"}
			c, err := a.spawnConn(context.Background(), req)
			require.NoError(t, err)
			defer c.close()

			_, _, err = c.ensureSession(context.Background(), req)
			require.Error(t, err)
			require.False(t, c.isAlive())
		})
	}
}
