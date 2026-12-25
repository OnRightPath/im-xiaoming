package app_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestFamilySharing_EndToEndIntegration(t *testing.T) {
	dataDir := t.TempDir()
	studioBin := buildStudioAgent(t)

	cfg := config.Default()
	cfg.DataDir = dataDir
	cfg.WorkspaceBaseDir = filepath.Join(dataDir, "workspaces")
	cfg.BootstrapAdmin = "alice"
	cfg.BootstrapPass = "alice-pass-123"
	cfg.SandboxMode = sandbox.ModeDisabled
	cfg.AllowUnsandboxedNonAdmin = true
	cfg.StudioAgentBin = studioBin

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	login := func(user, pass string) (string, int64) {
		body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
		resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out struct {
			Token string `json:"token"`
			User  struct {
				ID int64 `json:"id"`
			} `json:"user"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out.Token, out.User.ID
	}

	reqJSON := func(token, method, path string, body any) (*http.Response, map[string]any) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, srv.URL+path, r)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		m := map[string]any{}
		_ = json.Unmarshal(raw, &m)
		return resp, m
	}

	cmd := func(token, cmdType string, payload any) (*http.Response, map[string]any) {
		return reqJSON(token, http.MethodPost, "/api/cmd", map[string]any{
			"type":    cmdType,
			"payload": payload,
		})
	}

	aliceTok, aliceID := login("alice", "alice-pass-123")

	// Create family members Bob and Carol.
	resp, bobCreate := cmd(aliceTok, "admin.user.create", map[string]any{
		"username": "bob", "displayName": "Bob", "password": "bob-pass-123", "role": "user",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = bobCreate
	resp, _ = cmd(aliceTok, "admin.user.create", map[string]any{
		"username": "carol", "displayName": "Carol", "password": "carol-pass-123", "role": "user",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	bobTok, bobID := login("bob", "bob-pass-123")
	_, carolID := login("carol", "carol-pass-123")

	// 1. Non-admin Bob can query GET /api/family/members.
	resp, membersBody := reqJSON(bobTok, http.MethodGet, "/api/family/members", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	members := membersBody["members"].([]any)
	require.Len(t, members, 3)

	// 2. Alice registers a shareable project workspace and creates two threads: one older private, one shared.
	resp, wsReg := cmd(aliceTok, "workspace.register", map[string]any{"name": "family-trip", "createNew": true, "initGit": true})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	wsID := wsReg["id"].(string)
	wsPath := wsReg["path"].(string)
	require.NoError(t, os.WriteFile(filepath.Join(wsPath, "plan.md"), []byte("# Trip Plan\nGo to Hangzhou"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsPath, "secret-unreferenced.txt"), []byte("top secret"), 0o644))

	// ws-default cannot be shared.
	resp, _ = cmd(aliceTok, "share.workspace.upsert", map[string]any{
		"workspaceId": "ws-default", "targetUserId": bobID, "permission": "view",
	})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Older private thread in wsID.
	resp, oldTh := cmd(aliceTok, "thread.create", map[string]any{"workspaceId": wsID, "title": "绝密私人备忘", "agentId": "studio-pilot"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	oldThreadID := oldTh["thread"].(map[string]any)["id"].(string)

	// Shared thread in wsID with a tool reference to plan.md.
	resp, shTh := cmd(aliceTok, "thread.create", map[string]any{"workspaceId": wsID, "title": "杭州出游讨论", "agentId": "studio-pilot"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	sharedThreadID := shTh["thread"].(map[string]any)["id"].(string)

	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnUserMessage, wsID, sharedThreadID, "u-ref", "alice", projection.UserMessage{
		Content:         "请看 " + filepath.Join(wsPath, "plan.md"),
		IsolatedTargets: []string{},
		SenderUserID:    aliceID,
		SenderUsername:  "alice",
		SenderName:      "Administrator",
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnStarted, wsID, sharedThreadID, "a-ref", "studio-pilot", map[string]any{
		"actorName": "Studio Pilot", "model": "studio-default",
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnToolEvent, wsID, sharedThreadID, "a-ref", "studio-pilot", projection.ToolEvent{
		ToolCallID: "tc-1", Title: "Read plan.md", Kind: "read", Status: "completed",
		ActionContext: &projection.ToolActionContext{
			Paths: []projection.ToolActionPath{{Path: "plan.md"}},
		},
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnTextDelta, wsID, sharedThreadID, "a-ref", "studio-pilot", journal.TextDelta{
		Text: "已查看计划，建议两天一晚！",
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnCompleted, wsID, sharedThreadID, "a-ref", "studio-pilot", map[string]any{
		"status": "done",
	})
	require.NoError(t, err)
	// Also append an isolated round with a tool call so we can verify omitting turnId never leaks it!
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnUserMessage, wsID, sharedThreadID, "u-iso", "alice", projection.UserMessage{
		Content:         "@isolated-box secret task",
		IsolatedTargets: []string{"isolated-box"},
		SenderUserID:    aliceID,
		SenderUsername:  "alice",
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnStarted, wsID, sharedThreadID, "a-iso", "isolated-box", map[string]any{
		"actorName": "Isolated Box",
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnToolEvent, wsID, sharedThreadID, "a-iso", "isolated-box", projection.ToolEvent{
		ToolCallID: "tc-iso", Title: "Secret Isolated Tool", Kind: "read", Status: "completed",
		RawOutput: map[string]any{"secret": "never-expose"},
	})
	require.NoError(t, err)
	_, err = c.Journal.AppendForUser(aliceID, journal.EventTurnCompleted, wsID, sharedThreadID, "a-iso", "isolated-box", map[string]any{
		"status": "done",
	})
	require.NoError(t, err)

	// 3. Connect Bob's WS stream BEFORE sharing so we observe live share.granted, relayed events, summary updates, and share.revoked.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/stream?afterSeq=0"
	hdr := http.Header{"Authorization": []string{"Bearer " + bobTok}}
	bobWS, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	require.NoError(t, err)
	defer bobWS.Close()

	bobEvents := make(chan journal.Event, 128)
	go func() {
		for {
			var ev journal.Event
			if err := bobWS.ReadJSON(&ev); err != nil {
				close(bobEvents)
				return
			}
			bobEvents <- ev
		}
	}()

	waitBobEvent := func(desc string, pred func(journal.Event) bool) journal.Event {
		t.Helper()
		var seen []string
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev, ok := <-bobEvents:
				require.True(t, ok, "bob WS closed unexpectedly while waiting for %s (seen=%v)", desc, seen)
				seen = append(seen, string(ev.Kind))
				if pred(ev) {
					return ev
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s on Bob's stream (seen=%v)", desc, seen)
			}
		}
	}

	// 4. Share thread with Bob as VIEW-ONLY (thread-only share, includeWorkspace=false).
	resp, upsertRes := cmd(aliceTok, "share.thread.upsert", map[string]any{
		"threadId": sharedThreadID, "targetUserId": bobID, "permission": "view", "includeWorkspace": false,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, false, upsertRes["workspaceShared"])

	// Bob receives seq:0 share.granted frame!
	grantedEv := waitBobEvent("share.granted", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareGranted && ev.Seq == 0 && ev.OwnerUserID == aliceID
	})
	require.Equal(t, uint64(0), grantedEv.Seq)

	// Bob receives share.summary.updated once async summary finishes (ready).
	sumEv := waitBobEvent("share.summary.updated", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareSummaryUpdated && ev.Seq == 0 && ev.OwnerUserID == aliceID
	})
	var sumCtrl struct {
		Summary struct {
			Status  string `json:"status"`
			Summary string `json:"summary"`
		} `json:"summary"`
	}
	require.NoError(t, json.Unmarshal(sumEv.Payload, &sumCtrl))
	require.Equal(t, "ready", sumCtrl.Summary.Status)
	require.NotEmpty(t, sumCtrl.Summary.Summary)

	// Bob's bootstrap shows the shared thread (sanitized) and NOT Alice's private thread.
	resp, bobBoot := reqJSON(bobTok, http.MethodGet, "/api/query/bootstrap", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	sharedObj := bobBoot["shared"].(map[string]any)
	sharedThreads := sharedObj["threads"].([]any)
	require.Len(t, sharedThreads, 1)
	st0 := sharedThreads[0].(map[string]any)
	require.Equal(t, sharedThreadID, st0["id"])
	require.Equal(t, "view", st0["sharePermission"])
	require.Equal(t, "thread", st0["shareSource"])
	require.Nil(t, st0["acpSessions"])

	// View-only Bob permissions check:
	// - thread.send -> 403
	resp, _ = cmd(bobTok, "thread.send", map[string]any{"ownerUserId": aliceID, "threadId": sharedThreadID, "content": "hi"})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	// - thread.update -> 403
	resp, _ = cmd(bobTok, "thread.update", map[string]any{"ownerUserId": aliceID, "threadId": sharedThreadID, "title": "hacked"})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	// - /api/query/files (workspace not shared) -> 403
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/files?workspaceId="+wsID+"&ownerUserId="+strconv.FormatInt(aliceID, 10), nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	// - /api/query/file for unreferenced file on thread-only share -> 403
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/file?workspaceId="+wsID+"&ownerUserId="+strconv.FormatInt(aliceID, 10)+"&threadId="+sharedThreadID+"&path=secret-unreferenced.txt", nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	// - /api/query/file for referenced plan.md on thread-only share -> 200 with readOnly: true!
	resp, fileRes := reqJSON(bobTok, http.MethodGet, "/api/query/file?workspaceId="+wsID+"&ownerUserId="+strconv.FormatInt(aliceID, 10)+"&threadId="+sharedThreadID+"&path=plan.md", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, true, fileRes["readOnly"])
	require.Contains(t, fileRes["content"], "Go to Hangzhou")

	// - /api/query/thread/tool omitting turnId MUST return 404 for isolated tool (tc-iso) and 200 for native tool (tc-1)!
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/thread/tool?ownerUserId="+strconv.FormatInt(aliceID, 10)+"&threadId="+sharedThreadID+"&toolCallId=tc-iso", nil)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp, toolRes := reqJSON(bobTok, http.MethodGet, "/api/query/thread/tool?ownerUserId="+strconv.FormatInt(aliceID, 10)+"&threadId="+sharedThreadID+"&toolCallId=tc-1", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "tc-1", toolRes["tool"].(map[string]any)["toolCallId"])

	// 5. View-only Bob CAN use POST /api/btw/ask (SSE) with zero journal pollution!
	btwBody, _ := json.Marshal(map[string]any{
		"ownerUserId": aliceID,
		"threadId":    sharedThreadID,
		"question":    "杭州有什么好吃的？",
		"agentId":     "studio-pilot",
	})
	btwReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/btw/ask", bytes.NewReader(btwBody))
	btwReq.Header.Set("Authorization", "Bearer "+bobTok)
	btwReq.Header.Set("Content-Type", "application/json")
	btwResp, err := http.DefaultClient.Do(btwReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, btwResp.StatusCode)
	require.Contains(t, btwResp.Header.Get("Content-Type"), "text/event-stream")
	var seenMeta, seenDelta, seenDone bool
	scanner := bufio.NewScanner(btwResp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "event: meta" {
			seenMeta = true
		} else if line == "event: delta" {
			seenDelta = true
		} else if line == "event: done" {
			seenDone = true
		}
	}
	_ = btwResp.Body.Close()
	require.True(t, seenMeta && seenDelta && seenDone, "SSE stream must emit meta, delta, and done")

	// 6. View-only Bob CAN fork via share.thread.fork (self-contained copy with redacted host paths).
	resp, forkRes := cmd(bobTok, "share.thread.fork", map[string]any{
		"ownerUserId": aliceID, "threadId": sharedThreadID,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, float64(2), forkRes["copiedTurns"])
	forkedID := forkRes["thread"].(map[string]any)["id"].(string)
	resp, forkedThRes := reqJSON(bobTok, http.MethodGet, "/api/query/thread?id="+forkedID, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	forkedTurns := forkedThRes["turns"].([]any)
	require.Len(t, forkedTurns, 2)
	require.NotContains(t, forkedTurns[0].(map[string]any)["content"].(string), wsPath, "fork must redact owner host path")

	// 7. Upgrade Bob to workspace collaborate (includeExistingThreads = false) -> hides oldThreadID, allows new threads, file writes, upload, and PTY!
	resp, _ = cmd(aliceTok, "share.workspace.upsert", map[string]any{
		"workspaceId": wsID, "targetUserId": bobID, "permission": "collaborate", "includeExistingThreads": false,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Wait for workspace share.granted frame.
	_ = waitBobEvent("workspace share.granted", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareGranted && ev.Seq == 0 && ev.OwnerUserID == aliceID
	})

	// Bob's /api/query/shared shows wsID with redacted path ("") and does NOT expose oldThreadID.
	resp, bobShared := reqJSON(bobTok, http.MethodGet, "/api/query/shared", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	sWorkspaces := bobShared["shared"].(map[string]any)["workspaces"].([]any)
	require.Len(t, sWorkspaces, 1)
	require.Equal(t, "", sWorkspaces[0].(map[string]any)["path"], "non-admin recipient must see redacted workspace path")
	for _, rawTh := range bobShared["shared"].(map[string]any)["threads"].([]any) {
		require.NotEqual(t, oldThreadID, rawTh.(map[string]any)["id"], "includeExistingThreads=false must not leak pre-existing private thread")
	}

	// Pre-existing sharedThreadID still has explicit view-only thread share (workspace includeExistingThreads=false does not upgrade it).
	resp, _ = cmd(bobTok, "thread.send", map[string]any{
		"ownerUserId": aliceID, "threadId": sharedThreadID, "content": "should still be view-only",
	})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Upgrade sharedThreadID to collaborate so Bob can brainstorm in it.
	resp, _ = cmd(aliceTok, "share.thread.upsert", map[string]any{
		"threadId": sharedThreadID, "targetUserId": bobID, "permission": "collaborate",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = waitBobEvent("thread share.updated", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareUpdated && ev.Seq == 0 && ev.OwnerUserID == aliceID
	})

	// Bob sends human-only brainstorming message on sharedThreadID, Alice's private scratch is NOT relayed to Bob!
	resp, _ = cmd(aliceTok, "scratch.create", map[string]any{"workspaceId": wsID, "title": "Private", "content": "Secret scratch"})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp, sendRes := cmd(bobTok, "thread.send", map[string]any{
		"ownerUserId": aliceID, "threadId": sharedThreadID, "content": "我带相机和充电宝",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, true, sendRes["humanOnly"])

	// Bob receives relayed turn.user_message with ownerUserId == aliceID (and never scratch.created).
	relayed := waitBobEvent("relayed turn.user_message", func(ev journal.Event) bool {
		require.NotEqual(t, journal.EventScratchCreated, ev.Kind, "private scratch event must NEVER fan out to recipients")
		return ev.Kind == journal.EventTurnUserMessage && ev.OwnerUserID == aliceID && ev.ThreadID == sharedThreadID
	})
	require.Equal(t, aliceID, relayed.OwnerUserID)

	// Bob invokes @studio-pilot in sharedThreadID -> real ACP turn executes, streams live to Bob,
	// commits turn.completed to Alice's journal, and bills usage to Bob's journal!
	resp, mentionRes := cmd(bobTok, "thread.send", map[string]any{
		"ownerUserId": aliceID, "threadId": sharedThreadID, "content": "@studio-pilot 请帮我们整理打包清单",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Nil(t, mentionRes["humanOnly"])
	_ = waitBobEvent("relayed turn.completed for @studio-pilot", func(ev journal.Event) bool {
		return ev.Kind == journal.EventTurnCompleted && ev.OwnerUserID == aliceID && ev.ThreadID == sharedThreadID
	})

	// Bob creates a new thread inside Alice's collaborative workspace -> createdByUserId == bobID.
	resp, bobNewTh := cmd(bobTok, "thread.create", map[string]any{
		"ownerUserId": aliceID, "workspaceId": wsID, "title": "Bob 发起的新话题",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, float64(bobID), bobNewTh["thread"].(map[string]any)["createdByUserId"])

	// Owner manually edits share summary (editedByUser: true), then explicitly regenerates it.
	resp, editSumRes := cmd(aliceTok, "share.summary.update", map[string]any{
		"targetType": "thread", "targetId": sharedThreadID,
		"summary": "手动编辑的杭州出游摘要", "highlights": []string{"两天一晚", "带相机"},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, true, editSumRes["summary"].(map[string]any)["editedByUser"])
	_ = waitBobEvent("manual share.summary.updated", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareSummaryUpdated && ev.Seq == 0 && ev.OwnerUserID == aliceID && strings.Contains(string(ev.Payload), "手动编辑的杭州出游摘要")
	})

	resp, regenRes := cmd(aliceTok, "share.summary.regenerate", map[string]any{
		"targetType": "thread", "targetId": sharedThreadID,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "generating", regenRes["summary"].(map[string]any)["status"])
	_ = waitBobEvent("regenerated share.summary.updated", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareSummaryUpdated && ev.Seq == 0 && ev.OwnerUserID == aliceID && strings.Contains(string(ev.Payload), `"status":"ready"`)
	})

	// Bob writes file & uploads file to Alice's collaborative workspace.
	resp, _ = cmd(bobTok, "workspace.file.write", map[string]any{
		"ownerUserId": aliceID, "workspaceId": wsID, "path": "notes-from-bob.txt", "content": "Hello from Bob",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	data, err := os.ReadFile(filepath.Join(wsPath, "notes-from-bob.txt"))
	require.NoError(t, err)
	require.Equal(t, "Hello from Bob", string(data))

	// Multipart upload with ownerUserId.
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	fw, err := mw.CreateFormFile("files", "upload-bob.txt")
	require.NoError(t, err)
	_, _ = fw.Write([]byte("uploaded by bob"))
	require.NoError(t, mw.Close())
	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/workspace/upload?workspaceId="+wsID+"&ownerUserId="+strconv.FormatInt(aliceID, 10), &upBuf)
	upReq.Header.Set("Authorization", "Bearer "+bobTok)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	require.NoError(t, err)
	_ = upResp.Body.Close()
	require.Equal(t, http.StatusOK, upResp.StatusCode)

	// Bob strictly blocked from owner-only commands cross-tenant (thread.delete, workspace.delete, scratch.create).
	for _, blocked := range []struct {
		typ string
		pl  map[string]any
	}{
		{"thread.delete", map[string]any{"ownerUserId": aliceID, "threadId": sharedThreadID}},
		{"workspace.delete", map[string]any{"ownerUserId": aliceID, "id": wsID}},
		{"scratch.create", map[string]any{"ownerUserId": aliceID, "content": "nope"}},
		{"thread.update", map[string]any{"ownerUserId": aliceID, "threadId": sharedThreadID, "pinned": true}},
	} {
		resp, _ = cmd(bobTok, blocked.typ, blocked.pl)
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "command %s must be forbidden cross-tenant", blocked.typ)
	}

	// 8. Bob opens /api/pty on Alice's shared workspace -> instant revocation closes Bob's PTY WS!
	ptyURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/pty?workspaceId=" + wsID + "&ownerUserId=" + strconv.FormatInt(aliceID, 10)
	bobPTY, _, err := websocket.DefaultDialer.Dial(ptyURL, hdr)
	require.NoError(t, err)
	ptyClosed := make(chan struct{})
	go func() {
		defer close(ptyClosed)
		for {
			if _, _, err := bobPTY.ReadMessage(); err != nil {
				return
			}
		}
	}()

	// Alice revokes Bob's workspace share -> Bob's PTY MUST close immediately + share.revoked frame received!
	resp, _ = cmd(aliceTok, "share.workspace.revoke", map[string]any{
		"workspaceId": wsID, "targetUserId": bobID,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	select {
	case <-ptyClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("Bob's PTY WebSocket was NOT closed upon workspace share revocation")
	}
	_ = waitBobEvent("workspace share.revoked", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareRevoked && ev.Seq == 0 && ev.OwnerUserID == aliceID
	})

	// Bob's workspace file query is now 403!
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/files?workspaceId="+wsID+"&ownerUserId="+strconv.FormatInt(aliceID, 10), nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 9. Forked thread survives BOTH share revocation AND owner thread deletion!
	resp, _ = cmd(aliceTok, "share.thread.revoke", map[string]any{"threadId": sharedThreadID, "targetUserId": bobID})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = cmd(aliceTok, "thread.delete", map[string]any{"threadId": sharedThreadID})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp, forkedAfter := reqJSON(bobTok, http.MethodGet, "/api/query/thread?id="+forkedID, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, forkedAfter["turns"].([]any), 2)

	// 10. Member deletion cascade: share workspace with Carol -> delete Carol -> shares wiped & Carol removed from familyMembers.
	resp, _ = cmd(aliceTok, "share.workspace.upsert", map[string]any{
		"workspaceId": wsID, "targetUserId": carolID, "permission": "view",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = cmd(aliceTok, "admin.user.delete", map[string]any{"id": carolID})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	wsShares, err := c.Control.ListAllWorkspaceShares()
	require.NoError(t, err)
	require.Empty(t, wsShares)
	resp, membersAfter := reqJSON(bobTok, http.MethodGet, "/api/family/members", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, membersAfter["members"].([]any), 2)

	// 11. Admin demotion immediately revokes shared host-path workspaces outside owner's WorkspaceRoot!
	hostDir := filepath.Join(t.TempDir(), "host-shared-proj")
	require.NoError(t, os.MkdirAll(hostDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hostDir, "host.txt"), []byte("host-data"), 0o644))
	resp, hostWS := cmd(aliceTok, "workspace.register", map[string]any{"name": "host-proj", "path": hostDir})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	hostWSID := hostWS["id"].(string)
	resp, hostTh := cmd(aliceTok, "thread.create", map[string]any{"workspaceId": hostWSID, "title": "Host Thread", "agentId": "studio-pilot"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	hostThID := hostTh["thread"].(map[string]any)["id"].(string)
	resp, _ = cmd(aliceTok, "share.workspace.upsert", map[string]any{
		"workspaceId": hostWSID, "targetUserId": bobID, "permission": "collaborate", "includeExistingThreads": true,
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = waitBobEvent("host workspace share.granted", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareGranted && ev.Seq == 0 && ev.OwnerUserID == aliceID && strings.Contains(string(ev.Payload), hostWSID)
	})
	// Create a second admin (dave) to demote Alice to user.
	resp, _ = cmd(aliceTok, "admin.user.create", map[string]any{
		"username": "dave", "displayName": "Dave", "password": "dave-pass-123", "role": "admin",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	daveTok, _ := login("dave", "dave-pass-123")
	resp, _ = cmd(daveTok, "admin.user.update", map[string]any{"id": aliceID, "role": "user"})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	_ = waitBobEvent("host workspace revoked after admin demotion", func(ev journal.Event) bool {
		return ev.Kind == journal.EventShareRevoked && ev.Seq == 0 && ev.OwnerUserID == aliceID && strings.Contains(string(ev.Payload), hostWSID)
	})
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/files?workspaceId="+hostWSID+"&ownerUserId="+strconv.FormatInt(aliceID, 10), nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = reqJSON(bobTok, http.MethodGet, "/api/query/thread?id="+hostThID+"&ownerUserId="+strconv.FormatInt(aliceID, 10), nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	wsSharesAfterDemote, err := c.Control.ListWorkspaceSharesByOwner(aliceID)
	require.NoError(t, err)
	require.Empty(t, wsSharesAfterDemote)
	_ = tenant.RoleUser
}
