package workbench_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

type recordedContactCtrl struct {
	recipients []int64
	event      share.ContactControlEvent
}

type recordedShareCtrl struct {
	recipients []int64
	event      share.ControlEvent
}

type recordedWSRevoke struct {
	ownerID int64
	wsID    string
	target  int64
}

type mockShareNotifier struct {
	mu           sync.Mutex
	shareEvents  []recordedShareCtrl
	contactEvs   []recordedContactCtrl
	wsRevokes    []recordedWSRevoke
	memberRevoke []int64
}

func (m *mockShareNotifier) NotifyShareControl(recipientIDs []int64, ev share.ControlEvent) {
	m.mu.Lock()
	m.shareEvents = append(m.shareEvents, recordedShareCtrl{
		recipients: append([]int64(nil), recipientIDs...),
		event:      ev,
	})
	m.mu.Unlock()
}

func (m *mockShareNotifier) NotifyContactControl(recipientIDs []int64, ev share.ContactControlEvent) {
	m.mu.Lock()
	m.contactEvs = append(m.contactEvs, recordedContactCtrl{
		recipients: append([]int64(nil), recipientIDs...),
		event:      ev,
	})
	m.mu.Unlock()
}

func (m *mockShareNotifier) RevokeWorkspaceAccess(ownerUserID int64, workspaceID string, targetUserID int64) {
	m.mu.Lock()
	m.wsRevokes = append(m.wsRevokes, recordedWSRevoke{ownerID: ownerUserID, wsID: workspaceID, target: targetUserID})
	m.mu.Unlock()
}

func (m *mockShareNotifier) RevokeThreadAccess(ownerUserID int64, threadID string, targetUserID int64) {}

func (m *mockShareNotifier) RevokeMemberAccess(userID int64, affected []share.RevokedPair) {
	m.mu.Lock()
	m.memberRevoke = append(m.memberRevoke, userID)
	m.mu.Unlock()
}

func (m *mockShareNotifier) reset() {
	m.mu.Lock()
	m.shareEvents = nil
	m.contactEvs = nil
	m.wsRevokes = nil
	m.memberRevoke = nil
	m.mu.Unlock()
}

func (m *mockShareNotifier) snapshotShareEvents() []recordedShareCtrl {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recordedShareCtrl(nil), m.shareEvents...)
}

func (m *mockShareNotifier) snapshotContactEvents() []recordedContactCtrl {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recordedContactCtrl(nil), m.contactEvs...)
}

func (m *mockShareNotifier) snapshotWSRevokes() []recordedWSRevoke {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recordedWSRevoke(nil), m.wsRevokes...)
}

func TestWorkbench_MutualContactConsent_GateAntiEnumAndBidirectionalRevoke(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	aliceRoot := filepath.Join(dir, "ws", "alice")
	bobRoot := filepath.Join(dir, "ws", "bob")
	carolRoot := filepath.Join(dir, "ws", "carol")
	aliceProj := filepath.Join(aliceRoot, "proj-a")
	bobProj := filepath.Join(bobRoot, "proj-b")
	for _, p := range []string{aliceProj, bobProj, carolRoot} {
		require.NoError(t, os.MkdirAll(p, 0o755))
	}

	alice := &store.UserRecord{Username: "alice", DisplayName: "Alice", PasswordHash: "x", Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bob := &store.UserRecord{Username: "bob", DisplayName: "Bob", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: bobRoot}
	carol := &store.UserRecord{Username: "carol", DisplayName: "Carol", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: carolRoot}
	disabledUser := &store.UserRecord{Username: "ghost", DisplayName: "Ghost", PasswordHash: "x", Role: tenant.RoleUser, Disabled: true}
	require.NoError(t, ctrl.CreateUser(alice))
	require.NoError(t, ctrl.CreateUser(bob))
	require.NoError(t, ctrl.CreateUser(carol))
	require.NoError(t, ctrl.CreateUser(disabledUser))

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

	notifier := &mockShareNotifier{}
	cfg := config.Default()
	cfg.DataDir = dir
	svc := workbench.NewService(cfg, ctrl, j, p, ws, gate, rt, nil)
	defer svc.CloseAutoArchive()
	svc.SetShareControl(idx, notifier)

	aliceTC := &tenant.Context{UserID: alice.ID, Username: alice.Username, DisplayName: alice.DisplayName, Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bobTC := &tenant.Context{UserID: bob.ID, Username: bob.Username, DisplayName: bob.DisplayName, Role: tenant.RoleUser, WorkspaceRoot: bobRoot}
	carolTC := &tenant.Context{UserID: carol.ID, Username: carol.Username, DisplayName: carol.DisplayName, Role: tenant.RoleUser, WorkspaceRoot: carolRoot}

	_, err = j.Append(aliceTC, journal.EventWorkspaceRegistered, "ws-a", "", "", "alice", projection.WorkspaceView{ID: "ws-a", Name: "Alice Proj", Path: aliceProj})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventThreadCreated, "ws-a", "th-a", "", "alice", projection.ThreadView{ID: "th-a", WorkspaceID: "ws-a", Title: "Alice Thread"})
	require.NoError(t, err)
	_, err = j.Append(bobTC, journal.EventWorkspaceRegistered, "ws-b", "", "", "bob", projection.WorkspaceView{ID: "ws-b", Name: "Bob Proj", Path: bobProj})
	require.NoError(t, err)
	_, err = j.Append(bobTC, journal.EventThreadCreated, "ws-b", "th-b", "", "bob", projection.ThreadView{ID: "th-b", WorkspaceID: "ws-b", Title: "Bob Thread"})
	require.NoError(t, err)

	dispatch := func(tc *tenant.Context, cmd string, payload any) (map[string]any, error) {
		raw, _ := json.Marshal(payload)
		return svc.Dispatch(t.Context(), tc, cmd, raw)
	}

	// 1. Hard sharing gate: BOTH admin (Alice) and non-admin (Bob) get 403 before mutual contact!
	_, err = dispatch(aliceTC, "share.thread.upsert", map[string]any{"threadId": "th-a", "targetUserId": bob.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	require.Contains(t, err.Error(), "请先添加对方为联系人并等待同意后再共享")

	_, err = dispatch(aliceTC, "share.workspace.upsert", map[string]any{"workspaceId": "ws-a", "targetUserId": bob.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)
	require.Contains(t, err.Error(), "请先添加对方为联系人并等待同意后再共享")

	_, err = dispatch(bobTC, "share.thread.upsert", map[string]any{"threadId": "th-b", "targetUserId": alice.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	_, err = dispatch(bobTC, "share.workspace.upsert", map[string]any{"workspaceId": "ws-b", "targetUserId": alice.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// 2. contact.request input validation: empty & self (including leading @ / ＠).
	_, err = dispatch(aliceTC, "contact.request", map[string]any{"username": "   "})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	_, err = dispatch(aliceTC, "contact.request", map[string]any{"username": "@"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	_, err = dispatch(aliceTC, "contact.request", map[string]any{"username": "alice"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	require.Contains(t, err.Error(), "不能添加自己为联系人")
	_, err = dispatch(aliceTC, "contact.request", map[string]any{"username": "＠alice"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)

	// 3. Anti-enumeration: unknown username, disabled username, valid pending, duplicate pending, rejected cooldown
	//    ALL return identical { ok: true, submitted: true }!
	unknownRes, err := dispatch(aliceTC, "contact.request", map[string]any{"username": "does-not-exist", "note": "hi"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ok": true, "submitted": true}, unknownRes)
	require.Empty(t, notifier.snapshotContactEvents())

	disabledRes, err := dispatch(aliceTC, "contact.request", map[string]any{"username": "ghost", "note": "hi"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ok": true, "submitted": true}, disabledRes)
	require.Empty(t, notifier.snapshotContactEvents())

	// Leading @ + note capped to 120 runes (multibyte Chinese runes).
	longNote := strings.Repeat("你", 150)
	pendingRes, err := dispatch(aliceTC, "contact.request", map[string]any{"username": "@bob", "note": "  " + longNote + "  "})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ok": true, "submitted": true}, pendingRes)
	evs := notifier.snapshotContactEvents()
	require.Len(t, evs, 1)
	require.Equal(t, []int64{bob.ID}, evs[0].recipients)
	require.Equal(t, journal.EventContactRequested, evs[0].event.Kind)
	require.NotNil(t, evs[0].event.Request)
	require.Equal(t, 120, len([]rune(evs[0].event.Request.Note)))

	// Duplicate pending: neutral response, NO extra WS push.
	notifier.reset()
	dupRes, err := dispatch(aliceTC, "contact.request", map[string]any{"username": "bob", "note": "ping again"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ok": true, "submitted": true}, dupRes)
	require.Empty(t, notifier.snapshotContactEvents())

	// Pending is NOT enough to share.
	_, err = dispatch(aliceTC, "share.thread.upsert", map[string]any{"threadId": "th-a", "targetUserId": bob.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// 4. Reject notifies ONLY rejecter (NEVER requester!), and subsequent retry within cooldown is silent neutral.
	notifier.reset()
	rejRes, err := dispatch(bobTC, "contact.reject", map[string]any{"userId": alice.ID})
	require.NoError(t, err)
	require.Equal(t, true, rejRes["ok"])
	evs = notifier.snapshotContactEvents()
	require.Len(t, evs, 1)
	require.Equal(t, []int64{bob.ID}, evs[0].recipients)
	require.Equal(t, journal.EventContactRejected, evs[0].event.Kind)
	require.Equal(t, alice.ID, evs[0].event.UserID)

	notifier.reset()
	coolRes, err := dispatch(aliceTC, "contact.request", map[string]any{"username": "bob", "note": "again"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ok": true, "submitted": true}, coolRes)
	require.Empty(t, notifier.snapshotContactEvents(), "rejected cooldown must NOT notify target")

	// Rejecting again returns 404.
	_, err = dispatch(bobTC, "contact.reject", map[string]any{"userId": alice.ID})
	require.ErrorIs(t, err, policy.ErrNotFound)

	// 5. Mutual request auto-accept: Bob requests Carol, then Carol requests Bob -> autoAccepted + WS to both!
	notifier.reset()
	_, err = dispatch(bobTC, "contact.request", map[string]any{"username": "carol", "note": "hi carol"})
	require.NoError(t, err)
	notifier.reset()

	autoRes, err := dispatch(carolTC, "contact.request", map[string]any{"username": "bob", "note": "hi bob"})
	require.NoError(t, err)
	require.Equal(t, true, autoRes["ok"])
	require.Equal(t, true, autoRes["autoAccepted"])
	evs = notifier.snapshotContactEvents()
	require.Len(t, evs, 2)
	for _, ce := range evs {
		require.Equal(t, journal.EventContactAccepted, ce.event.Kind)
		require.Equal(t, carol.ID, ce.event.AcceptedByUserID)
	}

	// Already contact response.
	notifier.reset()
	alreadyRes, err := dispatch(bobTC, "contact.request", map[string]any{"username": "carol"})
	require.NoError(t, err)
	require.Equal(t, true, alreadyRes["alreadyContact"])
	require.Empty(t, notifier.snapshotContactEvents())

	// 6. Explicit accept: Bob requests Alice (reversing previous rejection) -> Alice accepts!
	notifier.reset()
	_, err = dispatch(bobTC, "contact.request", map[string]any{"username": "alice", "note": "let's collaborate"})
	require.NoError(t, err)
	evs = notifier.snapshotContactEvents()
	require.Len(t, evs, 1)
	require.Equal(t, []int64{alice.ID}, evs[0].recipients)

	notifier.reset()
	accRes, err := dispatch(aliceTC, "contact.accept", map[string]any{"userId": bob.ID})
	require.NoError(t, err)
	require.Equal(t, true, accRes["ok"])
	evs = notifier.snapshotContactEvents()
	require.Len(t, evs, 2)
	require.Equal(t, []int64{alice.ID}, evs[0].recipients)
	require.Equal(t, bob.ID, evs[0].event.Contact.ID)
	require.Equal(t, alice.ID, evs[0].event.AcceptedByUserID)
	require.Equal(t, []int64{bob.ID}, evs[1].recipients)
	require.Equal(t, alice.ID, evs[1].event.Contact.ID)
	require.Equal(t, alice.ID, evs[1].event.AcceptedByUserID)

	// 7. Bidirectional sharing now succeeds, and contact.remove revokes BOTH directions + closes PTYs + emits WS frames!
	_, err = dispatch(aliceTC, "share.thread.upsert", map[string]any{"threadId": "th-a", "targetUserId": bob.ID, "permission": "collaborate"})
	require.NoError(t, err)
	_, err = dispatch(aliceTC, "share.workspace.upsert", map[string]any{"workspaceId": "ws-a", "targetUserId": bob.ID, "permission": "collaborate"})
	require.NoError(t, err)
	_, err = dispatch(bobTC, "share.thread.upsert", map[string]any{"threadId": "th-b", "targetUserId": alice.ID, "permission": "view"})
	require.NoError(t, err)
	_, err = dispatch(bobTC, "share.workspace.upsert", map[string]any{"workspaceId": "ws-b", "targetUserId": alice.ID, "permission": "collaborate"})
	require.NoError(t, err)

	notifier.reset()
	remRes, err := dispatch(aliceTC, "contact.remove", map[string]any{"userId": bob.ID})
	require.NoError(t, err)
	require.Equal(t, true, remRes["ok"])
	require.Equal(t, 4, remRes["revokedCount"])

	// Share index synchronously cleared in BOTH directions.
	require.Empty(t, idx.DirectThreadShares(alice.ID, "th-a"))
	require.Empty(t, idx.DirectWorkspaceShares(alice.ID, "ws-a"))
	require.Empty(t, idx.DirectThreadShares(bob.ID, "th-b"))
	require.Empty(t, idx.DirectWorkspaceShares(bob.ID, "ws-b"))

	// Share revoked frames emitted for all 4 shares + contact.removed emitted to both users.
	var revokedShareEvents []recordedShareCtrl
	for _, se := range notifier.snapshotShareEvents() {
		if se.event.Kind == journal.EventShareRevoked {
			revokedShareEvents = append(revokedShareEvents, se)
		}
	}
	require.Len(t, revokedShareEvents, 4)
	evs = notifier.snapshotContactEvents()
	require.Len(t, evs, 2)
	require.Equal(t, journal.EventContactRemoved, evs[0].event.Kind)
	require.Equal(t, []int64{alice.ID}, evs[0].recipients)
	require.Equal(t, bob.ID, evs[0].event.UserID)
	require.Equal(t, alice.ID, evs[0].event.RemovedByUserID)
	require.Equal(t, journal.EventContactRemoved, evs[1].event.Kind)
	require.Equal(t, []int64{bob.ID}, evs[1].recipients)
	require.Equal(t, alice.ID, evs[1].event.UserID)
	require.Equal(t, alice.ID, evs[1].event.RemovedByUserID)
	require.GreaterOrEqual(t, len(notifier.snapshotWSRevokes()), 2)

	// Re-sharing immediately blocked with 403 again!
	_, err = dispatch(aliceTC, "share.thread.upsert", map[string]any{"threadId": "th-a", "targetUserId": bob.ID, "permission": "view"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// Removing non-contact returns 404.
	_, err = dispatch(aliceTC, "contact.remove", map[string]any{"userId": bob.ID})
	require.ErrorIs(t, err, policy.ErrNotFound)

	// 8. Admin disable & delete notify accepted contacts (contact.removed) AND incoming-request targets (contact.rejected)!
	// Currently Bob <-> Carol are accepted contacts. Let Carol also send a pending request to Alice.
	_, err = dispatch(carolTC, "contact.request", map[string]any{"username": "alice", "note": "pending to alice"})
	require.NoError(t, err)

	notifier.reset()
	_, err = dispatch(aliceTC, "admin.user.update", map[string]any{"id": carol.ID, "disabled": true})
	require.NoError(t, err)
	var sawRemovedForBob, sawRejectedForAlice bool
	for _, ce := range notifier.snapshotContactEvents() {
		if ce.event.Kind == journal.EventContactRemoved && ce.event.UserID == carol.ID && len(ce.recipients) == 1 && ce.recipients[0] == bob.ID {
			sawRemovedForBob = true
		}
		if ce.event.Kind == journal.EventContactRejected && ce.event.UserID == carol.ID && len(ce.recipients) == 1 && ce.recipients[0] == alice.ID {
			sawRejectedForAlice = true
		}
	}
	require.True(t, sawRemovedForBob, "disabling Carol must emit contact.removed to accepted contact Bob")
	require.True(t, sawRejectedForAlice, "disabling Carol must emit contact.rejected to incoming-request target Alice")

	// Re-enable Carol then delete Carol -> same notifications fired before FK cascade deletes rows!
	_, err = dispatch(aliceTC, "admin.user.update", map[string]any{"id": carol.ID, "disabled": false})
	require.NoError(t, err)
	notifier.reset()
	_, err = dispatch(aliceTC, "admin.user.delete", map[string]any{"id": carol.ID})
	require.NoError(t, err)
	sawRemovedForBob, sawRejectedForAlice = false, false
	for _, ce := range notifier.snapshotContactEvents() {
		if ce.event.Kind == journal.EventContactRemoved && ce.event.UserID == carol.ID && len(ce.recipients) == 1 && ce.recipients[0] == bob.ID {
			sawRemovedForBob = true
		}
		if ce.event.Kind == journal.EventContactRejected && ce.event.UserID == carol.ID && len(ce.recipients) == 1 && ce.recipients[0] == alice.ID {
			sawRejectedForAlice = true
		}
	}
	require.True(t, sawRemovedForBob, "deleting Carol must emit contact.removed to accepted contact Bob")
	require.True(t, sawRejectedForAlice, "deleting Carol must emit contact.rejected to incoming-request target Alice")

	// 9. Sliding-window rate limit (10 requests per 10 min -> 11th returns 429 ErrRateLimited).
	dave := &store.UserRecord{Username: "dave", DisplayName: "Dave", PasswordHash: "x", Role: tenant.RoleUser}
	require.NoError(t, ctrl.CreateUser(dave))
	daveTC := &tenant.Context{UserID: dave.ID, Username: dave.Username, DisplayName: dave.DisplayName, Role: tenant.RoleUser}
	for i := 0; i < 10; i++ {
		res, err := dispatch(daveTC, "contact.request", map[string]any{"username": "unknown-probe"})
		require.NoError(t, err, "request #%d should pass rate limit", i+1)
		require.Equal(t, true, res["submitted"])
	}
	_, err = dispatch(daveTC, "contact.request", map[string]any{"username": "unknown-probe"})
	require.ErrorIs(t, err, policy.ErrRateLimited)
	require.Contains(t, err.Error(), "添加联系人操作过于频繁，请稍后再试")
}

type blockingSharedTransport struct {
	startedCh  chan string
	canceledCh chan string

	mu            sync.Mutex
	sharedCancels [][2]int64
}

func (b *blockingSharedTransport) RunTurn(ctx context.Context, req actor.RunRequest) (*actor.RunResult, error) {
	if req.Profile != actor.ProfileChat {
		return &actor.RunResult{}, nil
	}
	b.startedCh <- req.ThreadID
	<-ctx.Done()
	b.canceledCh <- req.ThreadID
	return nil, ctx.Err()
}

func (b *blockingSharedTransport) CancelThread(int64, string, string) {}
func (b *blockingSharedTransport) ResetThread(int64, string)          {}
func (b *blockingSharedTransport) CloseAll()                          {}
func (b *blockingSharedTransport) CancelUserConnections(int64)        {}

func (b *blockingSharedTransport) CancelSharedThread(ownerUserID, actorUserID int64, threadID, agentID string) {
	b.mu.Lock()
	b.sharedCancels = append(b.sharedCancels, [2]int64{ownerUserID, actorUserID})
	b.mu.Unlock()
}

func TestWorkbench_ContactRemoveCancelsActiveTurnsAndEvictsIdleACP(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	aliceRoot := filepath.Join(dir, "ws", "alice")
	bobRoot := filepath.Join(dir, "ws", "bob")
	aliceProj := filepath.Join(aliceRoot, "proj-a")
	bobProj := filepath.Join(bobRoot, "proj-b")
	require.NoError(t, os.MkdirAll(aliceProj, 0o755))
	require.NoError(t, os.MkdirAll(bobProj, 0o755))

	alice := &store.UserRecord{Username: "alice", DisplayName: "Alice", PasswordHash: "x", Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bob := &store.UserRecord{Username: "bob", DisplayName: "Bob", PasswordHash: "x", Role: tenant.RoleUser, WorkspaceRoot: bobRoot}
	require.NoError(t, ctrl.CreateUser(alice))
	require.NoError(t, ctrl.CreateUser(bob))
	require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "studio", Name: "Studio", Enabled: true, Command: "/bin/true"}))

	tr := &blockingSharedTransport{
		startedCh:  make(chan string, 4),
		canceledCh: make(chan string, 4),
	}

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, tr)
	defer rt.Close()
	idx, err := share.NewIndex(ctrl)
	require.NoError(t, err)
	rt.SetShareIndex(idx)

	cfg := config.Default()
	cfg.DataDir = dir
	svc := workbench.NewService(cfg, ctrl, j, p, ws, gate, rt, nil)
	defer svc.CloseAutoArchive()
	svc.SetShareControl(idx, &mockShareNotifier{})

	aliceTC := &tenant.Context{UserID: alice.ID, Username: alice.Username, DisplayName: alice.DisplayName, Role: tenant.RoleAdmin, WorkspaceRoot: aliceRoot}
	bobTC := &tenant.Context{UserID: bob.ID, Username: bob.Username, DisplayName: bob.DisplayName, Role: tenant.RoleUser, WorkspaceRoot: bobRoot}

	_, err = j.Append(aliceTC, journal.EventWorkspaceRegistered, "ws-a", "", "", "alice", projection.WorkspaceView{ID: "ws-a", Name: "Alice Proj", Path: aliceProj})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventThreadCreated, "ws-a", "th-a", "", "alice", projection.ThreadView{ID: "th-a", WorkspaceID: "ws-a", Title: "Alice Thread", AgentID: "studio"})
	require.NoError(t, err)
	_, err = j.Append(bobTC, journal.EventWorkspaceRegistered, "ws-b", "", "", "bob", projection.WorkspaceView{ID: "ws-b", Name: "Bob Proj", Path: bobProj})
	require.NoError(t, err)
	_, err = j.Append(bobTC, journal.EventThreadCreated, "ws-b", "th-b", "", "bob", projection.ThreadView{ID: "th-b", WorkspaceID: "ws-b", Title: "Bob Thread", AgentID: "studio"})
	require.NoError(t, err)

	dispatch := func(tc *tenant.Context, cmd string, payload any) (map[string]any, error) {
		raw, _ := json.Marshal(payload)
		return svc.Dispatch(t.Context(), tc, cmd, raw)
	}

	// Establish mutual contact and bidirectional collaborate thread shares.
	_, err = dispatch(aliceTC, "contact.request", map[string]any{"username": "bob"})
	require.NoError(t, err)
	_, err = dispatch(bobTC, "contact.accept", map[string]any{"userId": alice.ID})
	require.NoError(t, err)
	_, err = dispatch(aliceTC, "share.thread.upsert", map[string]any{"threadId": "th-a", "targetUserId": bob.ID, "permission": "collaborate"})
	require.NoError(t, err)
	_, err = dispatch(bobTC, "share.thread.upsert", map[string]any{"threadId": "th-b", "targetUserId": alice.ID, "permission": "collaborate"})
	require.NoError(t, err)

	// Start active cross-tenant turns in BOTH directions.
	_, err = dispatch(bobTC, "thread.send", map[string]any{"ownerUserId": alice.ID, "threadId": "th-a", "content": "@studio run on alice"})
	require.NoError(t, err)
	_, err = dispatch(aliceTC, "thread.send", map[string]any{"ownerUserId": bob.ID, "threadId": "th-b", "content": "@studio run on bob"})
	require.NoError(t, err)

	started := map[string]bool{}
	for len(started) < 2 {
		select {
		case tid := <-tr.startedCh:
			started[tid] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("expected both active turns to start, got %v", started)
		}
	}

	// Remove contact -> MUST cancel BOTH active cross-tenant turns AND evict idle ACP sessions in BOTH directions!
	remRes, err := dispatch(aliceTC, "contact.remove", map[string]any{"userId": bob.ID})
	require.NoError(t, err)
	require.Equal(t, 2, remRes["revokedCount"])

	canceled := map[string]bool{}
	for len(canceled) < 2 {
		select {
		case tid := <-tr.canceledCh:
			canceled[tid] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("expected both active turns to be canceled on contact.remove, got %v", canceled)
		}
	}
	require.True(t, canceled["th-a"])
	require.True(t, canceled["th-b"])

	tr.mu.Lock()
	pairs := append([][2]int64(nil), tr.sharedCancels...)
	tr.mu.Unlock()
	require.Contains(t, pairs, [2]int64{alice.ID, bob.ID})
	require.Contains(t, pairs, [2]int64{bob.ID, alice.ID})
}
