package privacyexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestPrivacyExec_ZeroKnowledgeMCPEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "account.txt"), []byte("13812345678\n"), 0o644))

	guard := privacy.NewGuard(privacy.Config{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:1",
		VaultDir: filepath.Join(tmp, "vaults"),
	})
	defer guard.Close()

	// Seed thread vault via prompt masking (just like user sending "账号 13812345678").
	maskedPrompt, count, err := guard.MaskPrompt(context.Background(), 2, "th-chaoxing", "账号 13812345678，姓名：张伟")
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Contains(t, maskedPrompt, "[[PHONE_1]]")
	require.Contains(t, maskedPrompt, "[[PERSON_1]]")

	sb := sandbox.NewEngine(sandbox.ModeAuto, false)
	sockPath := filepath.Join(tmp, "privacy-exec.sock")
	broker, err := NewBroker(sockPath, guard, sb)
	require.NoError(t, err)
	defer broker.Close()

	tc := &tenant.Context{
		UserID:        2,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: wsDir,
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
		AllowedAgents: []string{"*"},
	}
	token := broker.RegisterSession(tc, "th-chaoxing", wsDir)
	require.NotEmpty(t, token)

	// Send MCP JSON-RPC 2.0 session: initialize -> tools/list -> tools/call(privacy_exec).
	pyScript := `
import os, sys
from pathlib import Path
inline_phone = "[[PHONE_1]]"
env_phone = os.environ["LOGIN_PHONE"]
file_phone = Path("account.txt").read_text().strip()
assert inline_phone == "13812345678" and inline_phone.isdigit() and len(inline_phone) == 11, inline_phone
assert env_phone == inline_phone
assert file_phone == inline_phone
print("VALID_LOGIN_OK user=[[PERSON_1]] phone=" + inline_phone)
print("DEBUG_STDERR phone=" + inline_phone, file=sys.stderr)
`
	callArgs, _ := json.Marshal(map[string]any{
		"name": "privacy_exec",
		"arguments": map[string]any{
			"command": "python3 -",
			"stdin":   pyScript,
			"env":     map[string]string{"LOGIN_PHONE": "[[PHONE_1]]"},
		},
	})
	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":` + string(callArgs) + `}`,
	}, "\n") + "\n"

	var outBuf bytes.Buffer
	require.NoError(t, RunMCPStdio(strings.NewReader(inputLines), &outBuf, sockPath, token))

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	require.Len(t, lines, 3)

	// 1. initialize response
	var initResp rpcResponse
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &initResp))
	require.Nil(t, initResp.Error)

	// 2. tools/list advertises privacy_exec
	require.Contains(t, lines[1], `"name":"privacy_exec"`)

	// 3. tools/call ran with REAL phone inside Python, AND masked BOTH stdout and stderr on return!
	var callResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[2]), &callResp))
	require.False(t, callResp.Result.IsError)
	require.Len(t, callResp.Result.Content, 1)
	text := callResp.Result.Content[0].Text
	require.Contains(t, text, "exit_code: 0")
	require.Contains(t, text, "VALID_LOGIN_OK")
	require.Contains(t, text, "[[PHONE_1]]")
	require.Contains(t, text, "[[PERSON_1]]")
	require.NotContains(t, text, "13812345678", "raw phone leaked in privacy_exec output!")
	require.NotContains(t, text, "张伟", "raw name leaked in privacy_exec output!")

	// 4. Revoked token must be rejected cleanly.
	broker.RevokeSession(token)
	var deniedBuf bytes.Buffer
	deniedReq := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":` + string(callArgs) + "}\n"
	require.NoError(t, RunMCPStdio(strings.NewReader(deniedReq), &deniedBuf, sockPath, token))
	require.Contains(t, deniedBuf.String(), `"isError":true`)
}

// [T-18] Long-running tools/call must execute asynchronously so ping responds promptly
// and notifications/cancelled interrupts the in-flight broker command.
func TestPrivacyExec_MCPAsyncCancelAndPingDuringLongCall(t *testing.T) {
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "ws")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))

	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	sb := sandbox.NewEngine(sandbox.ModeDisabled, false)
	sockPath := filepath.Join(tmp, "privacy-exec-cancel.sock")
	broker, err := NewBroker(sockPath, guard, sb)
	require.NoError(t, err)
	defer broker.Close()

	tc := &tenant.Context{
		UserID:        3,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: wsDir,
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "runtime"),
		AllowedAgents: []string{"*"},
	}
	token := broker.RegisterSession(tc, "th-cancel-mcp", wsDir)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	runDone := make(chan error, 1)
	go func() {
		runDone <- RunMCPStdio(inR, outW, sockPath, token)
		_ = outW.Close()
	}()

	respCh := make(chan rpcResponse, 8)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var r rpcResponse
			if json.Unmarshal(sc.Bytes(), &r) == nil {
				respCh <- r
			}
		}
	}()

	// Start a long-running sleep command (id=10).
	_, err = io.WriteString(inW, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"privacy_exec","arguments":{"command":"sleep 30"}}}`+"\n")
	require.NoError(t, err)

	// Send ping (id=11) immediately while id=10 is still running -> ping must reply promptly!
	_, err = io.WriteString(inW, `{"jsonrpc":"2.0","id":11,"method":"ping"}`+"\n")
	require.NoError(t, err)

	select {
	case r := <-respCh:
		require.Equal(t, "11", canonicalRPCID(r.ID))
		require.Nil(t, r.Error)
	case <-time.After(2 * time.Second):
		t.Fatal("ping blocked behind long-running tools/call")
	}

	// Cancel id=10 via MCP notifications/cancelled -> must abort sleep promptly!
	start := time.Now()
	_, err = io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":10}}`+"\n")
	require.NoError(t, err)

	select {
	case r := <-respCh:
		require.Equal(t, "10", canonicalRPCID(r.ID))
		require.NotNil(t, r.Error)
		require.Equal(t, -32800, r.Error.Code)
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled tools/call did not abort within deadline")
	}
	require.Less(t, time.Since(start), 3*time.Second)

	require.NoError(t, inW.Close())
	select {
	case runErr := <-runDone:
		require.NoError(t, runErr)
	case <-time.After(2 * time.Second):
		t.Fatal("RunMCPStdio did not exit after stdin closed")
	}
}
