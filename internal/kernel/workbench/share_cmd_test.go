package workbench_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func TestWorkbench_SharedNativeToolIsolationAndQueuePermissions(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	aliceRoot := filepath.Join(dir, "ws", "alice")
	bobRoot := filepath.Join(dir, "ws", "bob")
	projDir := filepath.Join(aliceRoot, "proj")
	require.NoError(t, os.MkdirAll(projDir, 0o755))
	require.NoError(t, os.MkdirAll(bobRoot, 0o755))

	alice := &store.UserRecord{Username: "alice", DisplayName: "Alice", PasswordHash: "x", Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bob := &store.UserRecord{Username: "bob", DisplayName: "Bob", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: bobRoot}
	require.NoError(t, ctrl.CreateUser(alice))
	require.NoError(t, ctrl.CreateUser(bob))

	ag := &store.AgentRecord{ID: "studio", Name: "Studio", Enabled: true, Command: "/bin/true"}
	isoAg := &store.AgentRecord{ID: "isolated-box", Name: "Iso", Backend: "isolated", Enabled: true, Command: "/bin/true"}
	require.NoError(t, ctrl.UpsertAgent(ag))
	require.NoError(t, ctrl.UpsertAgent(isoAg))

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, nil)
	idx, err := share.NewIndex(ctrl)
	require.NoError(t, err)
	rt.SetShareIndex(idx)

	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, rt, nil)
	svc.SetShareControl(idx, nil)

	aliceTC := &tenant.Context{UserID: alice.ID, Username: alice.Username, DisplayName: alice.DisplayName, Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bobTC := &tenant.Context{UserID: bob.ID, Username: bob.Username, DisplayName: bob.DisplayName, Role: tenant.RoleUser, WorkspaceRoot: bobRoot}

	_, err = j.Append(aliceTC, journal.EventWorkspaceRegistered, "ws-p", "", "", alice.Username, projection.WorkspaceView{
		ID: "ws-p", Name: "Proj", Path: projDir,
	})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventThreadCreated, "ws-p", "th-shared", "", alice.Username, projection.ThreadView{
		ID: "th-shared", WorkspaceID: "ws-p", Title: "Shared", AgentID: "studio",
	})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventArtifactUpserted, "ws-p", "", "", alice.Username, projection.ArtifactView{
		ID: "art-1", WorkspaceID: "ws-p",
	})
	require.NoError(t, err)

	// Share thread with Bob as collaborate.
	_, rec, err := ctrl.UpsertThreadShare(alice.ID, "th-shared", bob.ID, store.SharePermissionCollaborate)
	require.NoError(t, err)
	idx.UpsertThreadShare(rec)

	// 1. NativeTool blocks private-spoke tools during shared turns (for BOTH owner and collaborator).
	privateTools := []string{
		"scratch_list", "scratch_create", "scratch_update", "scratch_delete",
		"agenda_list", "agenda_create", "agenda_update", "agenda_delete",
		"schedule_list", "schedule_run", "schedule_delete", "schedule_create", "schedule_update",
		"remote_nodes", "remote_exec", "remote_task", "remote_read", "remote_write",
	}
	ownerSharedReq := actor.RunRequest{
		Tenant: aliceTC, OwnerUserID: alice.ID, WorkspaceID: "ws-p", ThreadID: "th-shared",
		Agent: ag, Profile: actor.ProfileChat, SharedThread: true, SharedWorkspaceWritable: true,
	}
	bobROSharedReq := actor.RunRequest{
		Tenant: bobTC, OwnerUserID: alice.ID, WorkspaceID: "ws-p", ThreadID: "th-shared",
		Agent: ag, Profile: actor.ProfileChat, SharedThread: true, SharedWorkspaceWritable: false,
	}
	bobRWSharedReq := actor.RunRequest{
		Tenant: bobTC, OwnerUserID: alice.ID, WorkspaceID: "ws-p", ThreadID: "th-shared",
		Agent: ag, Profile: actor.ProfileChat, SharedThread: true, SharedWorkspaceWritable: true,
	}

	for _, toolName := range privateTools {
		_, err := svc.NativeTool(t.Context(), ownerSharedReq, toolName, nil)
		require.ErrorIs(t, err, tenant.ErrForbidden, "owner shared turn must block %s", toolName)
		_, err = svc.NativeTool(t.Context(), bobRWSharedReq, toolName, nil)
		require.ErrorIs(t, err, tenant.ErrForbidden, "bob shared turn must block %s", toolName)
	}

	// canvas_* is blocked on thread-only (non-writable) shared turns, allowed on writable shared turns.
	_, err = svc.NativeTool(t.Context(), bobROSharedReq, "canvas_list", nil)
	require.ErrorIs(t, err, tenant.ErrForbidden)
	arts, err := svc.NativeTool(t.Context(), bobRWSharedReq, "canvas_list", nil)
	require.NoError(t, err)
	require.Len(t, arts, 1)

	// memory_recent & workspace_context still work on shared turns.
	_, err = svc.NativeTool(t.Context(), bobROSharedReq, "memory_recent", nil)
	require.NoError(t, err)

	// 2. Cross-tenant queue management: Bob can revise/remove/clear ONLY his own queued items,
	// and revising to an isolated agent or plain text without @agent is rejected.
	aliceQ := projection.QueueItem{ID: "q-alice", Content: "@studio alice q", SenderUserID: alice.ID, SenderUsername: "alice", IsolatedTargets: []string{}}
	bobQ := projection.QueueItem{ID: "q-bob", Content: "@studio bob q", SenderUserID: bob.ID, SenderUsername: "bob", IsolatedTargets: []string{}}
	_, err = j.AppendForUser(alice.ID, journal.EventTurnQueued, "ws-p", "th-shared", "", "alice", aliceQ)
	require.NoError(t, err)
	_, err = j.AppendForUser(alice.ID, journal.EventTurnQueued, "ws-p", "th-shared", "", "bob", bobQ)
	require.NoError(t, err)

	dispatch := func(tc *tenant.Context, cmd string, payload any) (map[string]any, error) {
		raw, _ := json.Marshal(payload)
		return svc.Dispatch(t.Context(), tc, cmd, raw)
	}

	// Bob cannot remove Alice's queue item.
	_, err = dispatch(bobTC, "thread.queue.remove", map[string]any{"ownerUserId": alice.ID, "threadId": "th-shared", "itemId": "q-alice"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// Bob cannot revise his queue item to mention an isolated agent or strip @agent.
	expected := []projection.QueueItem{aliceQ, bobQ}
	_, err = dispatch(bobTC, "thread.queue.revise", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "itemId": "q-bob",
		"expected": expected, "content": "@isolated-box steal",
	})
	require.ErrorIs(t, err, policy.ErrAgentDenied)

	_, err = dispatch(bobTC, "thread.queue.revise", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "itemId": "q-bob",
		"expected": expected, "content": "plain message without mention",
	})
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	// Bob CAN revise his own queued item to another valid @studio message.
	_, err = dispatch(bobTC, "thread.queue.revise", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "itemId": "q-bob",
		"expected": expected, "content": "@studio bob updated",
	})
	require.NoError(t, err)

	// Bob clearing queue clears ONLY Bob's item, preserving Alice's item!
	clearRes, err := dispatch(bobTC, "thread.queue.clear", map[string]any{"ownerUserId": alice.ID, "threadId": "th-shared"})
	require.NoError(t, err)
	st, err := p.StateFor(alice.ID)
	require.NoError(t, err)
	th, _ := st.GetThread("th-shared")
	require.Len(t, th.Queue, 1)
	require.Equal(t, "q-alice", th.Queue[0].ID)

	// Bob undoing clear while thread is idle returns ONLY Bob's cleared item for review.
	undoRes, err := dispatch(bobTC, "thread.queue.undo", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "seq": clearRes["seq"],
	})
	require.NoError(t, err)
	review := undoRes["review"].([]projection.QueueItem)
	require.Len(t, review, 1)
	require.Equal(t, "q-bob", review[0].ID)

	// 3. Cross-tenant permissionDecide: allows normal approvals with resolvedBy*, blocks restricted project/directory approvals.
	restrictedCh, _ := gate.RegisterProjectApproval("req-restricted", alice.ID, "th-shared", []string{"doc.md"})
	defer gate.UnregisterApproval("req-restricted")
	_, err = dispatch(bobTC, "thread.permission.decide", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "requestId": "req-restricted", "optionId": "allow_once",
	})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	select {
	case <-restrictedCh:
		t.Fatal("restricted approval must not be released by collaborator")
	default:
	}

	normalCh := gate.RegisterApproval("req-normal", alice.ID, "th-shared")
	defer gate.UnregisterApproval("req-normal")
	_, err = dispatch(bobTC, "thread.permission.decide", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "requestId": "req-normal", "optionId": "allow_once",
	})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	_, err = dispatch(aliceTC, "thread.permission.decide", map[string]any{
		"threadId": "th-shared", "requestId": "req-normal", "optionId": "allow_once",
	})
	require.NoError(t, err)
	require.Equal(t, "allow_once", <-normalCh)
	ownCh := gate.RegisterActorApproval("req-bob", alice.ID, bob.ID, "th-shared")
	defer gate.UnregisterApproval("req-bob")
	_, err = dispatch(bobTC, "thread.permission.decide", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-shared", "requestId": "req-bob", "optionId": "allow_once",
	})
	require.NoError(t, err)
	require.Equal(t, "allow_once", <-ownCh)

	// Unauthorized threadId returns ErrForbidden BEFORE probing ReserveApproval (no requestId oracle).
	_, err = j.Append(aliceTC, journal.EventThreadCreated, "ws-p", "th-private", "", alice.Username, projection.ThreadView{
		ID: "th-private", WorkspaceID: "ws-p", Title: "Private", AgentID: "studio",
	})
	require.NoError(t, err)
	_, err = dispatch(bobTC, "thread.permission.decide", map[string]any{
		"ownerUserId": alice.ID, "threadId": "th-private", "requestId": "nonexistent-req", "optionId": "allow_once",
	})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// 4. Cross-tenant artifact/anchor ID hijacking blocked!
	_, wsRec, err := ctrl.UpsertWorkspaceShare(alice.ID, "ws-p", bob.ID, store.SharePermissionCollaborate, false, 1)
	require.NoError(t, err)
	idx.UpsertWorkspaceShare(wsRec)

	privDir := filepath.Join(aliceRoot, "private-ws")
	require.NoError(t, os.MkdirAll(privDir, 0o755))
	_, err = j.Append(aliceTC, journal.EventWorkspaceRegistered, "ws-priv", "", "", alice.Username, projection.WorkspaceView{
		ID: "ws-priv", Name: "Private", Path: privDir,
	})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventArtifactUpserted, "ws-priv", "", "", alice.Username, projection.ArtifactView{
		ID: "art-priv", WorkspaceID: "ws-priv", Title: "Secret Doc",
	})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventAnchorCreated, "ws-priv", "", "", alice.Username, projection.AnchorView{
		ID: "anc-priv", ArtifactID: "art-priv", Quote: "secret quote", Note: "secret note",
	})
	require.NoError(t, err)

	// Bob tries to re-parent Alice's private artifact into shared ws-p -> ErrForbidden!
	_, err = dispatch(bobTC, "artifact.upsert", map[string]any{
		"ownerUserId": alice.ID, "id": "art-priv", "workspaceId": "ws-p", "title": "Hijacked",
	})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	st, _ = p.StateFor(alice.ID)
	privArt, ok := st.GetArtifact("art-priv")
	require.True(t, ok)
	require.Equal(t, "ws-priv", privArt.WorkspaceID)

	// Bob tries to overwrite Alice's private anchor ID onto shared art-1 -> ErrForbidden!
	_, err = dispatch(bobTC, "anchor.create", map[string]any{
		"ownerUserId": alice.ID, "id": "anc-priv", "artifactId": "art-1", "quote": "hijacked",
	})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	privAnc, ok := st.GetAnchor("anc-priv")
	require.True(t, ok)
	require.Equal(t, "art-priv", privAnc.ArtifactID)

	// 5. Cross-tenant workspace.file.trash stores trashed file under OWNER's RuntimeRoot, NOT Bob's!
	svcCfg := config.Default()
	svcCfg.DataDir = dir
	svcWithDir := workbench.NewService(svcCfg, ctrl, j, p, ws, gate, rt, nil)
	svcWithDir.SetShareControl(idx, nil)
	bobTC.RuntimeRoot = filepath.Join(dir, "runtime", "bob")
	require.NoError(t, os.MkdirAll(bobTC.RuntimeRoot, 0o700))
	targetFile := filepath.Join(projDir, "collab-trash.txt")
	require.NoError(t, os.WriteFile(targetFile, []byte("owner secret data"), 0o644))

	rawTrash, _ := json.Marshal(map[string]any{"ownerUserId": alice.ID, "workspaceId": "ws-p", "path": "collab-trash.txt"})
	trashRes, err := svcWithDir.Dispatch(t.Context(), bobTC, "workspace.file.trash", rawTrash)
	require.NoError(t, err)
	tok := trashRes["token"].(string)
	require.NotEmpty(t, tok)
	// Bob's RuntimeRoot/trash must remain empty/absent; Alice's RuntimeRoot/trash holds the slot!
	bobTrashEntries, _ := os.ReadDir(filepath.Join(bobTC.RuntimeRoot, "trash"))
	require.Empty(t, bobTrashEntries, "cross-tenant trash must NEVER place owner file in collaborator RuntimeRoot")
	aliceTrashEntries, err := os.ReadDir(filepath.Join(dir, "runtime", "alice", "trash"))
	require.NoError(t, err)
	require.Len(t, aliceTrashEntries, 1)

	// Bob restores via workspace.file.restore.
	rawRestore, _ := json.Marshal(map[string]any{"ownerUserId": alice.ID, "workspaceId": "ws-p", "path": "collab-trash.txt", "token": tok})
	_, err = svcWithDir.Dispatch(t.Context(), bobTC, "workspace.file.restore", rawRestore)
	require.NoError(t, err)
	restored, err := os.ReadFile(targetFile)
	require.NoError(t, err)
	require.Equal(t, "owner secret data", string(restored))
}

func TestSharedForkDestinationTimeAndStreamingBoundary(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	owner := &store.UserRecord{Username: "owner", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: t.TempDir()}
	reader := &store.UserRecord{Username: "reader", PasswordHash: "x", Role: tenant.RoleAdmin, WorkspaceRoot: t.TempDir()}
	require.NoError(t, ctrl.CreateUser(owner))
	require.NoError(t, ctrl.CreateUser(reader))
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	gate := policy.NewGate(proj)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	svc := workbench.NewService(config.Default(), ctrl, j, proj, ws, gate, nil, nil)
	idx, err := share.NewIndex(ctrl)
	require.NoError(t, err)
	svc.SetShareControl(idx, nil)
	tc := &tenant.Context{UserID: reader.ID, Username: reader.Username, WorkspaceRoot: reader.WorkspaceRoot, Role: reader.Role}
	// Load the projection before sending. Cold replay recovers abandoned turns as interrupted.
	_, err = proj.StateFor(owner.ID)
	require.NoError(t, err)
	old := time.Now().UTC().Add(-45 * 24 * time.Hour)
	_, err = j.AppendBatchForUser(owner.ID, []journal.BatchEvent{
		{Kind: journal.EventThreadCreated, ThreadID: "source", WorkspaceID: "orig", Timestamp: old, Payload: projection.ThreadView{ID: "source", WorkspaceID: "orig", Title: "Plan"}},
		{Kind: journal.EventTurnUserMessage, ThreadID: "source", TurnID: "u", Timestamp: old, Payload: projection.UserMessage{IsolatedTargets: []string{}, Content: "question"}},
		{Kind: journal.EventTurnStarted, ThreadID: "source", TurnID: "a", Timestamp: old, ActorID: "studio"},
		{Kind: journal.EventTurnTextDelta, ThreadID: "source", TurnID: "a", Timestamp: old, Payload: journal.TextDelta{Text: "in progress"}},
	})
	require.NoError(t, err)
	_, rec, err := ctrl.UpsertThreadShare(owner.ID, "source", reader.ID, store.SharePermissionView)
	require.NoError(t, err)
	idx.UpsertThreadShare(rec)
	for _, view := range []projection.WorkspaceView{
		{ID: "ws-default", Path: reader.WorkspaceRoot, Archived: true},
		{ID: "root", Path: "/"},
		{ID: "zzz", Path: t.TempDir()},
		{ID: "abc", Path: t.TempDir()},
	} {
		_, err := j.AppendBatchForUser(reader.ID, []journal.BatchEvent{{Kind: journal.EventWorkspaceRegistered, WorkspaceID: view.ID, Timestamp: old, Payload: view}})
		require.NoError(t, err)
	}
	fork := func(target, upTo string) (map[string]any, error) {
		raw, _ := json.Marshal(map[string]any{"ownerUserId": owner.ID, "threadId": "source", "targetWorkspaceId": target, "upToTurnId": upTo})
		return svc.Dispatch(t.Context(), tc, "share.thread.fork", raw)
	}
	state, err := proj.StateFor(reader.ID)
	require.NoError(t, err)
	for _, id := range []string{"ws-default", "root"} {
		_, err = fork(id, "u")
		require.ErrorIs(t, err, policy.ErrInvalidInput)
	}
	_, err = fork("", "")
	require.ErrorContains(t, err, "仍在生成")
	require.Empty(t, state.Bootstrap().Threads)
	result, err := fork("zzz", "u")
	require.NoError(t, err)
	require.Equal(t, "zzz", result["thread"].(projection.ThreadView).WorkspaceID)
	require.Equal(t, 1, result["copiedTurns"])
	_, err = j.AppendBatchForUser(owner.ID, []journal.BatchEvent{
		{Kind: journal.EventTurnTextDelta, ThreadID: "source", TurnID: "a", Timestamp: old, Payload: journal.TextDelta{Text: " and complete"}},
		{Kind: journal.EventTurnCompleted, ThreadID: "source", TurnID: "a", Timestamp: old, Payload: map[string]string{"status": "done"}},
	})
	require.NoError(t, err)
	before := time.Now().UTC()
	result, err = fork("", "")
	require.NoError(t, err)
	id := result["thread"].(projection.ThreadView).ID
	copy, ok := state.GetThread(id)
	require.True(t, ok)
	require.Equal(t, "abc", copy.WorkspaceID)
	require.False(t, copy.UpdatedAt.Before(before))
	turns, _ := state.ThreadTimeline(id)
	require.Len(t, turns, 2)
	require.Equal(t, "in progress and complete", turns[1].Content)
	require.Equal(t, "done", turns[1].Status)
	n, err := svc.AutoArchiveStaleThreadsForUser(reader.ID, time.Now().UTC())
	require.NoError(t, err)
	require.Zero(t, n)
}
