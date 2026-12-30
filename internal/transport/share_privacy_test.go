package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestSharedHistoryAndRelayKeepToolDataPrivate(t *testing.T) {
	const secret = "/home/private/.self-evolve/private.md"
	tool := projection.ToolView{ToolCallID: "one", Title: "cat " + secret, Kind: "read", HasDetails: true, ActionContext: &projection.ToolActionContext{Command: "private command"}}
	perm := projection.PermissionView{RequestID: "req", RawInput: "private input", Title: secret}
	turns := []*projection.TurnView{
		{Role: "user", Content: secret, IsolatedTargets: []string{}},
		{Role: "assistant", Content: "result " + secret, Thinking: "private thoughts", HasThinking: true, Blocks: []projection.TurnBlock{{Kind: "thought", Text: "private thoughts"}, {Kind: "text", Text: secret}}, Tools: []projection.ToolView{tool}, Permissions: []projection.PermissionView{perm}, AskCards: "private input"},
	}
	filtered := filterSharedTurns(turns)
	require.Len(t, filtered, 2)
	raw, err := json.Marshal(filtered)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private")
	require.Contains(t, string(raw), "result [path]")
	require.False(t, filtered[1].Tools[0].HasDetails)
	require.Equal(t, secret, turns[1].Blocks[1].Text)
	require.NotNil(t, turns[1].Tools[0].ActionContext)
	for kind, data := range map[journal.EventKind]any{
		journal.EventTurnTextDelta:       journal.TextDelta{Text: secret},
		journal.EventTurnUserMessage:     projection.UserMessage{Content: secret},
		journal.EventTurnToolEvent:       projection.ToolEvent{ToolCallID: "one", Kind: "read", RawInput: "private", RawOutput: "private", ActionContext: tool.ActionContext, Title: secret},
		journal.EventTurnPermissionAsked: perm,
		journal.EventTurnCompleted:       map[string]any{"error": secret, "askCards": "private"},
		journal.EventThreadUpdated:       map[string]any{"acpSessions": "private", "title": secret},
	} {
		raw, err := json.Marshal(data)
		require.NoError(t, err)
		for _, admin := range []bool{false, true} {
			got := sanitizeRelayedPayload(kind, raw, admin)
			require.True(t, json.Valid(got))
			require.NotContains(t, string(got), "private", kind)
		}
	}
	require.False(t, isShareRelayedKind(journal.EventTurnThoughtDelta))
	var combined, tail string
	for _, part := range []string{"hello /ho", "me/pri", "vate/.self-evolve", "/notes.md", " rest", " ok"} {
		chunk, next := share.RedactDelta(tail, part)
		combined += chunk
		tail = next
	}
	require.NotContains(t, combined, "private")
	require.NotContains(t, combined, "notes.md")
	require.Contains(t, combined, " rest ok")
	s := &Server{}
	for _, get := range []func(http.ResponseWriter, *http.Request, *tenant.Context){s.HandleQueryThreadThinking, s.HandleQueryThreadTool} {
		w := httptest.NewRecorder()
		get(w, httptest.NewRequest("GET", "/?ownerUserId=1&turnId=t&toolCallId=one", nil), &tenant.Context{UserID: 2, Role: tenant.RoleAdmin})
		require.Equal(t, http.StatusForbidden, w.Code)
	}
}

func TestThreadOnlyFilesRequireShareableDirectoryAndPublishedOutput(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	owner := &store.UserRecord{Username: "owner", PasswordHash: "x", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	reader := &store.UserRecord{Username: "reader", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: t.TempDir()}
	require.NoError(t, ctrl.CreateUser(owner))
	require.NoError(t, ctrl.CreateUser(reader))
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	idx, err := share.NewIndex(ctrl)
	require.NoError(t, err)
	srv := &Server{journal: j, proj: proj, shares: idx, control: ctrl, auth: NewAuthService(config.Default(), ctrl), policy: policy.NewGate(proj)}
	for id, path := range map[string]string{"system": "/", "home": dir, "project": filepath.Join(dir, "sub")} {
		appendEvent := func(kind journal.EventKind, turnID string, data any) {
			_, err := j.AppendForUser(owner.ID, kind, id, id, turnID, "owner", data)
			require.NoError(t, err)
		}
		appendEvent(journal.EventWorkspaceRegistered, "", projection.WorkspaceView{ID: id, Path: path})
		appendEvent(journal.EventThreadCreated, "", projection.ThreadView{ID: id, WorkspaceID: id})
		appendEvent(journal.EventTurnUserMessage, id+"u", projection.UserMessage{IsolatedTargets: []string{}, Content: "test"})
		appendEvent(journal.EventTurnStarted, id+"a", nil)
		appendEvent(journal.EventTurnToolEvent, id+"a", projection.ToolEvent{ToolCallID: "call", ActionContext: &projection.ToolActionContext{Paths: []projection.ToolActionPath{{Path: "input.md"}, {Path: "out.md", Write: true}}}})
		appendEvent(journal.EventTurnUserMessage, id+"guest", projection.UserMessage{IsolatedTargets: []string{}, SenderUserID: reader.ID, Content: "input.md"})
		appendEvent(journal.EventTurnStarted, id+"reply", map[string]any{"triggeredByUserId": reader.ID})
		appendEvent(journal.EventTurnToolEvent, id+"reply", projection.ToolEvent{ToolCallID: "guest-call", ActionContext: &projection.ToolActionContext{Paths: []projection.ToolActionPath{{Path: "input.md", Write: true}}}})
		_, rec, err := ctrl.UpsertThreadShare(owner.ID, id, reader.ID, store.SharePermissionView)
		require.NoError(t, err)
		idx.UpsertThreadShare(rec)
		for _, file := range []string{"input.md", "out.md"} {
			_, _, _, ro, err := srv.resolveReadableFileTargetForOwner(srv.auth.TenantContext(reader), owner.ID, id, id, file)
			if id == "project" && file == "out.md" {
				require.NoError(t, err)
				require.True(t, ro)
			} else {
				require.ErrorIs(t, err, tenant.ErrForbidden)
			}
		}
	}
}
