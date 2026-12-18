package app_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/tenant"
)

func buildStudioAgent(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "acp-studio-agent")
	goBin, err := exec.LookPath("go")
	if err != nil {
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			cand := filepath.Join(home, "go-toolchain", "go", "bin", "go")
			if _, sErr := os.Stat(cand); sErr == nil {
				goBin = cand
			}
		}
	}
	if goBin == "" {
		goBin = "go"
	}
	cmd := exec.Command(goBin, "build", "-o", bin, "../../cmd/acp-studio-agent")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build acp-studio-agent: %s", string(out))
	return bin
}

func TestKernelEndToEnd_JournalSnapshotsACPCollabAndIsolation(t *testing.T) {
	studioBin := buildStudioAgent(t)
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "test-admin-secret"
	cfg.StudioAgentBin = studioBin

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// 1. Login as bootstrap admin.
	loginBody, _ := json.Marshal(map[string]string{"username": cfg.BootstrapAdmin, "password": cfg.BootstrapPass})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var loginRes struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginRes))
	_ = resp.Body.Close()
	require.NotEmpty(t, loginRes.Token)

	requestJSON := func(method, path string, body any, expected int) map[string]any {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+loginRes.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, expected, res.StatusCode, "request %s %s failed", method, path)
		var out map[string]any
		require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
		return out
	}
	doJSON := func(method, path string, body any) map[string]any {
		t.Helper()
		return requestJSON(method, path, body, http.StatusOK)
	}

	// 2. Bootstrap query returns default workspace & welcome thread.
	boot := doJSON("GET", "/api/query/bootstrap", nil)
	bootData := boot["bootstrap"].(map[string]any)
	require.GreaterOrEqual(t, len(bootData["workspaces"].([]any)), 1)
	require.GreaterOrEqual(t, len(bootData["threads"].([]any)), 1)

	// 3. Send `/edit` turn -> real ACP agent writes file -> SnapshotCreated emitted!
	doJSON("POST", "/api/cmd", map[string]any{
		"type":    "thread.send",
		"payload": map[string]any{"threadId": "thread-welcome", "content": "/edit test snapshot"},
	})

	var afterTurns []any
	require.Eventually(t, func() bool {
		q := doJSON("GET", "/api/query/thread?id=thread-welcome", nil)
		turns := q["turns"].([]any)
		if len(turns) < 2 {
			return false
		}
		last := turns[len(turns)-1].(map[string]any)
		if last["status"] == "done" {
			afterTurns = turns
			return true
		}
		return false
	}, 10*time.Second, 80*time.Millisecond)

	assistantTurn := afterTurns[len(afterTurns)-1].(map[string]any)
	require.Contains(t, assistantTurn["content"].(string), "notes/v3-snapshot-demo.md")
	snap, ok := assistantTurn["snapshot"].(map[string]any)
	require.True(t, ok, "expected automatic turn snapshot")
	require.NotEmpty(t, snap["beforeOid"])
	require.NotEmpty(t, snap["afterOid"])

	// 4. Verify Diff query & Time-Travel Rollback!
	diffRes := doJSON("GET", "/api/query/git/diff?workspaceId=ws-default&from="+snap["beforeOid"].(string)+"&to="+snap["afterOid"].(string), nil)
	require.Contains(t, diffRes["diff"].(string), "im 小明 Snapshot Demo")

	doJSON("POST", "/api/cmd", map[string]any{
		"type":    "workspace.snapshot.restore",
		"payload": map[string]any{"workspaceId": "ws-default", "targetOid": snap["beforeOid"], "snapshotId": snap["id"]},
	})
	_, statErr := os.Stat(filepath.Join(cfg.WorkspaceBaseDir, cfg.BootstrapAdmin, "notes/v3-snapshot-demo.md"))
	require.True(t, os.IsNotExist(statErr), "time-travel rollback should remove newly created file")

	// 5. Verify AskQuestion card extraction on `/ask`.
	doJSON("POST", "/api/cmd", map[string]any{
		"type":    "thread.send",
		"payload": map[string]any{"threadId": "thread-welcome", "content": "/ask"},
	})
	require.Eventually(t, func() bool {
		q := doJSON("GET", "/api/query/thread?id=thread-welcome", nil)
		turns := q["turns"].([]any)
		if len(turns) < 4 {
			return false
		}
		last := turns[len(turns)-1].(map[string]any)
		return last["status"] == "done" && last["askCards"] != nil
	}, 10*time.Second, 80*time.Millisecond)

	// 6. Verify Unified Artifact + Anchor + SideThread + Vibe Learning.
	artRes := doJSON("POST", "/api/cmd", map[string]any{
		"type": "artifact.upsert",
		"payload": map[string]any{
			"id": "art-readme", "workspaceId": "ws-default", "kind": "file",
			"title": "README.md", "sourcePath": "README.md",
		},
	})
	require.NotNil(t, artRes["artifact"])

	ancRes := doJSON("POST", "/api/cmd", map[string]any{
		"type": "anchor.create",
		"payload": map[string]any{
			"id": "anc-1", "artifactId": "art-readme", "kind": "quickask",
			"quote": "原生快照工作区", "note": "如何保证不污染用户暂存区？",
		},
	})
	require.NotNil(t, ancRes["anchor"])

	replyRes := doJSON("POST", "/api/cmd", map[string]any{
		"type":    "anchor.reply",
		"payload": map[string]any{"anchorId": "anc-1", "question": "解释一下临时索引机制", "agentId": "studio-pilot"},
	})
	require.NotEmpty(t, replyRes["reply"])

	learnRes := doJSON("POST", "/api/cmd", map[string]any{
		"type": "learn.generate",
		"payload": map[string]any{
			"workspaceId": "ws-default", "artifactId": "art-readme",
			"title": "事件溯源投影", "sourceText": "Journal 驱动确定性状态投影",
		},
	})
	topic := learnRes["topic"].(map[string]any)
	require.Contains(t, topic["whiteboardSvg"].(string), "<svg")

	retellRes := doJSON("POST", "/api/cmd", map[string]any{
		"type":    "learn.retell",
		"payload": map[string]any{"topicId": topic["id"], "input": "所有事实按单调序号写入事件日志，所有前端视图与查询都由事件日志确定性投影生成，从而消灭状态漂移。"},
	})
	require.Zero(t, topic["masteryScore"])
	require.Equal(t, true, retellRes["attempt"].(map[string]any)["unrated"])
	require.Equal(t, topic["masteryScore"], retellRes["masteryScore"])
	require.NotEmpty(t, retellRes["attempt"].(map[string]any)["feedback"])

	// 7. Verify Workspace Create, Git Init, Deduplication, Archive, and Batch Archive/Restore.
	projParent := filepath.Join(tmp, "my-projects")
	require.NoError(t, os.MkdirAll(projParent, 0o755))

	ws1 := doJSON("POST", "/api/cmd", map[string]any{
		"type": "workspace.register",
		"payload": map[string]any{
			"name": "alpha-app", "parentDir": projParent, "createNew": true, "initGit": true,
		},
	})
	ws1ID := ws1["id"].(string)
	require.NotEmpty(t, ws1ID)
	require.DirExists(t, filepath.Join(projParent, "alpha-app", ".git"))

	save := func(content, version string, status int) map[string]any {
		t.Helper()
		return requestJSON("POST", "/api/cmd", map[string]any{
			"type":    "workspace.file.write",
			"payload": map[string]string{"workspaceId": ws1ID, "path": "file.txt", "content": content, "version": version},
		}, status)
	}
	first := save("first", "", http.StatusOK)
	fileURL := "/api/query/file?workspaceId=" + ws1ID + "&path=file.txt"
	opened := doJSON("GET", fileURL, nil)
	require.NotEmpty(t, opened["version"])
	require.Equal(t, first["version"], opened["version"])
	checkpoint := doJSON("POST", "/api/cmd", map[string]any{
		"type": "workspace.snapshot.capture", "payload": map[string]string{"workspaceId": ws1ID},
	})["snapshot"].(map[string]any)
	save("second", opened["version"].(string), http.StatusOK)
	save("stale", opened["version"].(string), http.StatusConflict)
	save("overwrite", "", http.StatusConflict)
	restore := func(snapshot map[string]any, whole bool, status int) {
		t.Helper()
		requestJSON("POST", "/api/cmd", map[string]any{
			"type": "workspace.snapshot.restore",
			"payload": map[string]any{
				"workspaceId": ws1ID, "snapshotId": snapshot["id"], "targetOid": snapshot["beforeOid"], "wholeWorkspace": whole,
			},
		}, status)
	}
	restore(checkpoint, false, http.StatusBadRequest)
	require.Equal(t, "second", doJSON("GET", fileURL, nil)["content"])
	restore(checkpoint, true, http.StatusOK)
	require.Equal(t, "first", doJSON("GET", fileURL, nil)["content"])
	snapshots := doJSON("GET", "/api/query/bootstrap", nil)["bootstrap"].(map[string]any)["snapshots"].([]any)
	backup := snapshots[len(snapshots)-1].(map[string]any)
	require.Equal(t, "恢复前自动备份", backup["label"])
	restore(backup, true, http.StatusOK)
	require.Equal(t, "second", doJSON("GET", fileURL, nil)["content"])

	ws2 := doJSON("POST", "/api/cmd", map[string]any{
		"type": "workspace.register",
		"payload": map[string]any{
			"name": "zombie-app", "parentDir": projParent, "createNew": true,
		},
	})
	ws2ID := ws2["id"].(string)
	require.NotEmpty(t, ws2ID)

	// Batch archive both workspaces.
	batchRes := doJSON("POST", "/api/cmd", map[string]any{
		"type":    "workspace.archive_batch",
		"payload": map[string]any{"ids": []string{ws1ID, ws2ID}, "archived": true},
	})
	require.Equal(t, float64(2), batchRes["count"])

	// Verify bootstrap projection reflects archived=true for both.
	bootAfterArchive := doJSON("GET", "/api/query/bootstrap", nil)
	wsList := bootAfterArchive["bootstrap"].(map[string]any)["workspaces"].([]any)
	archivedFlags := map[string]bool{}
	for _, raw := range wsList {
		w := raw.(map[string]any)
		if arch, ok := w["archived"].(bool); ok {
			archivedFlags[w["id"].(string)] = arch
		}
	}
	require.True(t, archivedFlags[ws1ID])
	require.True(t, archivedFlags[ws2ID])

	// Re-registering an archived workspace path automatically restores & reuses it.
	reused := doJSON("POST", "/api/cmd", map[string]any{
		"type":    "workspace.register",
		"payload": map[string]any{"name": "alpha-app", "path": filepath.Join(projParent, "alpha-app")},
	})
	require.Equal(t, ws1ID, reused["id"])
	require.Equal(t, true, reused["reused"])
	require.Equal(t, true, reused["unarchived"])

	// Update workspace name & archive state directly.
	doJSON("POST", "/api/cmd", map[string]any{
		"type":    "workspace.update",
		"payload": map[string]any{"id": ws2ID, "name": "revived-app", "archived": false},
	})
	bootAfterRestore := doJSON("GET", "/api/query/bootstrap", nil)
	foundRevived := false
	for _, raw := range bootAfterRestore["bootstrap"].(map[string]any)["workspaces"].([]any) {
		w := raw.(map[string]any)
		if w["id"] == ws2ID {
			require.Equal(t, "revived-app", w["name"])
			arch, _ := w["archived"].(bool)
			require.False(t, arch)
			foundRevived = true
		}
	}
	require.True(t, foundRevived)

	// 8. Verify Tenant Sandbox Containment (non-admin user cannot escape workspace root).
	tc := &tenant.Context{UserID: 99, Username: "alice", Role: tenant.RoleUser, WorkspaceRoot: filepath.Join(tmp, "alice")}
	require.NoError(t, tc.EnsureDirs())
	_, escErr := tc.ResolveWorkspacePath("../../etc/passwd")
	require.ErrorIs(t, escErr, tenant.ErrPathEscape)
}
