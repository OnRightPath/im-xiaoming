package transport

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/store"
)

const (
	shareHubFanoutBufSize = 2048
	shareClientBufSize    = 256
)

type shareFanoutItem struct {
	ownerID int64
	ev      journal.Event
}

// shareClientSub receives relayed cross-tenant events and seq:0 share control frames
// for one live /api/stream WebSocket connection.
type shareClientSub struct {
	id           uint64
	userID       int64
	isAdmin      bool
	ch           chan journal.Event
	resyncNotify chan struct{}

	mu           sync.Mutex
	resyncOwners map[int64]bool
	closed       bool
}

func (c *shareClientSub) enqueue(ev journal.Event, ownerID int64) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	select {
	case c.ch <- ev:
	default:
		c.markResync(ownerID)
	}
}

func (c *shareClientSub) markResync(ownerID int64) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.resyncOwners == nil {
		c.resyncOwners = make(map[int64]bool)
	}
	c.resyncOwners[ownerID] = true
	c.mu.Unlock()
	select {
	case c.resyncNotify <- struct{}{}:
	default:
	}
}

func (c *shareClientSub) popResyncOwners() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.resyncOwners) == 0 {
		return nil
	}
	out := make([]int64, 0, len(c.resyncOwners))
	for oid := range c.resyncOwners {
		out = append(out, oid)
	}
	clear(c.resyncOwners)
	return out
}

func (c *shareClientSub) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

// ShareHub fans out allowlisted, sanitized owner-journal events to authorized family
// recipients over their single /api/stream WebSocket without ever blocking journal.tl.wmu.
type ShareHub struct {
	server *Server
	index  *share.Index
	proj   *projection.Engine

	mu        sync.RWMutex
	nextID    uint64
	clients   map[int64]map[uint64]*shareClientSub
	fanoutCh  chan shareFanoutItem
	stopCh    chan struct{}
	doneCh    chan struct{}
	closeOnce sync.Once
}

func NewShareHub(srv *Server, idx *share.Index, j *journal.Engine, proj *projection.Engine) *ShareHub {
	h := &ShareHub{
		server:   srv,
		index:    idx,
		proj:     proj,
		clients:  make(map[int64]map[uint64]*shareClientSub),
		fanoutCh: make(chan shareFanoutItem, shareHubFanoutBufSize),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go h.fanoutLoop()
	if j != nil {
		j.OnAppend(h.OnJournalAppend)
	}
	return h
}

func (h *ShareHub) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		close(h.stopCh)
		<-h.doneCh
	})
}

func (h *ShareHub) Subscribe(userID int64, isAdmin bool) *shareClientSub {
	sub := &shareClientSub{
		userID:       userID,
		isAdmin:      isAdmin,
		ch:           make(chan journal.Event, shareClientBufSize),
		resyncNotify: make(chan struct{}, 1),
	}
	h.mu.Lock()
	h.nextID++
	sub.id = h.nextID
	if h.clients[userID] == nil {
		h.clients[userID] = make(map[uint64]*shareClientSub)
	}
	h.clients[userID][sub.id] = sub
	h.mu.Unlock()
	return sub
}

func (h *ShareHub) Unsubscribe(sub *shareClientSub) {
	if h == nil || sub == nil {
		return
	}
	sub.close()
	h.mu.Lock()
	if bucket := h.clients[sub.userID]; bucket != nil {
		delete(bucket, sub.id)
		if len(bucket) == 0 {
			delete(h.clients, sub.userID)
		}
	}
	h.mu.Unlock()
}

// isShareRelayedKind implements the strict allowlist from contract §2.C.
// Private spokes (scratch.*, learn.*, agenda.*, schedule.updated, usage.recorded,
// workspace.registered, turn.patch) are NEVER forwarded across tenant boundaries.
func isShareRelayedKind(kind journal.EventKind) bool {
	switch kind {
	case journal.EventThreadCreated,
		journal.EventThreadForked,
		journal.EventThreadUpdated,
		journal.EventThreadDeleted,
		journal.EventTurnUserMessage,
		journal.EventTurnStarted,
		journal.EventTurnBackground,
		journal.EventTurnTextDelta,
		journal.EventTurnToolEvent,
		journal.EventTurnPlanUpdated,
		journal.EventTurnContextUpdated,
		journal.EventTurnPermissionAsked,
		journal.EventTurnPermissionDecided,
		journal.EventTurnCompleted,
		journal.EventTurnInterrupted,
		journal.EventTurnDeleted,
		journal.EventTurnQueued,
		journal.EventTurnQueuePopped,
		journal.EventTurnQueueRevised,
		journal.EventTurnQueuePrioritized,
		journal.EventTurnQueueCleared,
		journal.EventSnapshotCreated,
		journal.EventSnapshotRestored,
		journal.EventWorkspaceUpdated,
		journal.EventWorkspaceDeleted,
		journal.EventWorkspaceFileMutated,
		journal.EventArtifactUpserted,
		journal.EventAnchorCreated,
		journal.EventAnchorUpdated,
		journal.EventAnchorReplied,
		journal.EventAnchorDeleted:
		return true
	default:
		return false
	}
}

// OnJournalAppend runs synchronously inside journal.publish; it MUST NEVER block.
func (h *ShareHub) OnJournalAppend(ownerID int64, ev journal.Event) {
	if h == nil || h.index == nil || !isShareRelayedKind(ev.Kind) {
		return
	}
	if !h.index.HasAnySharesFromOwner(ownerID) {
		return
	}
	select {
	case <-h.stopCh:
		return
	default:
	}
	select {
	case h.fanoutCh <- shareFanoutItem{ownerID: ownerID, ev: ev}:
	default:
		// Bounded fanout queue saturated: mark all connected clients for resync of ownerID.
		h.mu.RLock()
		for uid, bucket := range h.clients {
			if uid == ownerID {
				continue
			}
			for _, sub := range bucket {
				sub.markResync(ownerID)
			}
		}
		h.mu.RUnlock()
	}
}

func (h *ShareHub) fanoutLoop() {
	type streamKey struct {
		owner int64
		turn  string
	}
	tails := make(map[streamKey]string)
	defer close(h.doneCh)
	for {
		select {
		case <-h.stopCh:
			return
		case item := <-h.fanoutCh:
			ev := item.ev
			key := streamKey{item.ownerID, ev.TurnID}
			switch ev.Kind {
			case journal.EventTurnTextDelta:
				var delta journal.TextDelta
				if json.Unmarshal(ev.Payload, &delta) != nil {
					continue
				}
				delta.Text, tails[key] = share.RedactDelta(tails[key], delta.Text)
				ev.Payload, _ = json.Marshal(delta)
			case journal.EventTurnCompleted, journal.EventTurnInterrupted:
				delete(tails, key)
			}
			h.deliverJournalEvent(item.ownerID, ev)
		}
	}
}

func (h *ShareHub) deliverJournalEvent(ownerID int64, ev journal.Event) {
	recipients := h.resolveEventRecipients(ownerID, ev)
	if len(recipients) == 0 {
		return
	}
	slim := ev
	slim.OwnerUserID = ownerID

	var adminPayload, nonAdminPayload json.RawMessage
	adminPayload = sanitizeRelayedPayload(slim.Kind, slim.Payload, true)
	nonAdminPayload = adminPayload
	if slim.Kind == journal.EventWorkspaceUpdated {
		nonAdminPayload = sanitizeRelayedPayload(slim.Kind, slim.Payload, false)
	}
	if adminPayload == nil || nonAdminPayload == nil {
		return
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, r := range recipients {
		if r.UserID == ownerID {
			continue
		}
		bucket := h.clients[r.UserID]
		if len(bucket) == 0 {
			continue
		}
		for _, sub := range bucket {
			out := slim
			if sub.isAdmin {
				out.Payload = adminPayload
			} else {
				out.Payload = nonAdminPayload
			}
			sub.enqueue(out, ownerID)
		}
	}
}

func (h *ShareHub) resolveEventRecipients(ownerID int64, ev journal.Event) []share.RecipientAccess {
	if h.index == nil {
		return nil
	}
	switch ev.Kind {
	case journal.EventThreadCreated, journal.EventThreadForked, journal.EventThreadUpdated:
		if h.proj != nil && ev.ThreadID != "" {
			if st, err := h.proj.StateFor(ownerID); err == nil {
				if th, ok := st.GetThread(ev.ThreadID); ok {
					if th.ScheduledJobID != "" {
						return nil
					}
					return h.filterShareableThreadRecipients(ownerID, st, th)
				}
			}
		}
		return nil

	case journal.EventThreadDeleted:
		// threadDelete already pushes explicit share.revoked control frames to affected
		// recipients; never fall back to RecipientsForWorkspace when the deleted thread is
		// already gone from projection, avoiding leaking private/scheduled thread IDs.
		return nil

	case journal.EventTurnUserMessage,
		journal.EventTurnStarted,
		journal.EventTurnBackground,
		journal.EventTurnTextDelta,
		journal.EventTurnToolEvent,
		journal.EventTurnPlanUpdated,
		journal.EventTurnContextUpdated,
		journal.EventTurnPermissionAsked,
		journal.EventTurnPermissionDecided,
		journal.EventTurnCompleted,
		journal.EventTurnInterrupted,
		journal.EventTurnDeleted,
		journal.EventTurnQueued,
		journal.EventTurnQueuePopped,
		journal.EventTurnQueueRevised,
		journal.EventTurnQueuePrioritized,
		journal.EventTurnQueueCleared:
		if strings.HasPrefix(ev.ActorID, "isolated-") {
			return nil
		}
		if h.proj != nil && ev.ThreadID != "" {
			if st, err := h.proj.StateFor(ownerID); err == nil {
				th, ok := st.GetThread(ev.ThreadID)
				if !ok || th.ScheduledJobID != "" {
					return nil
				}
				// Never forward isolated project-export permissions or turns.
				if ev.Kind == journal.EventTurnPermissionAsked {
					var pv struct {
						Kind string `json:"kind"`
					}
					if json.Unmarshal(ev.Payload, &pv) == nil && pv.Kind == "project.export" {
						return nil
					}
				}
				if ev.TurnID != "" {
					if isIsolatedTurnInThread(st, th.ID, ev.TurnID) {
						return nil
					}
				}
				return h.filterShareableThreadRecipients(ownerID, st, th)
			}
		}
		return nil

	case journal.EventSnapshotCreated:
		// Skip isolated KVM worktree snapshots.
		var snap struct {
			TreeID string `json:"treeId"`
		}
		if json.Unmarshal(ev.Payload, &snap) == nil && snap.TreeID != "" {
			return nil
		}
		// Snapshot manifests belong to the workspace, never to a thread-only grant.
		if ev.WorkspaceID != "" && h.workspaceStillShareable(ownerID, nil, ev.WorkspaceID) {
			return h.index.RecipientsForWorkspace(ownerID, ev.WorkspaceID)
		}
		return nil

	case journal.EventSnapshotRestored, journal.EventWorkspaceUpdated, journal.EventWorkspaceDeleted, journal.EventWorkspaceFileMutated, journal.EventArtifactUpserted:
		if ev.WorkspaceID != "" && h.workspaceStillShareable(ownerID, nil, ev.WorkspaceID) {
			return h.index.RecipientsForWorkspace(ownerID, ev.WorkspaceID)
		}
		return nil

	case journal.EventAnchorCreated, journal.EventAnchorUpdated, journal.EventAnchorReplied, journal.EventAnchorDeleted:
		wsID := ev.WorkspaceID
		var st *projection.TenantState
		if h.proj != nil {
			st, _ = h.proj.StateFor(ownerID)
		}
		if wsID == "" && st != nil {
			var p struct {
				ID         string `json:"id"`
				AnchorID   string `json:"anchorId"`
				ArtifactID string `json:"artifactId"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			artID := p.ArtifactID
			if artID == "" {
				aid := p.ID
				if aid == "" {
					aid = p.AnchorID
				}
				if aid != "" {
					if anc, ok := st.GetAnchor(aid); ok {
						artID = anc.ArtifactID
					}
				}
			}
			if artID != "" {
				if art, ok := st.GetArtifact(artID); ok {
					wsID = art.WorkspaceID
				}
			}
		}
		if wsID != "" && h.workspaceStillShareable(ownerID, st, wsID) {
			return h.index.RecipientsForWorkspace(ownerID, wsID)
		}
		return nil
	}
	return nil
}

func (h *ShareHub) workspaceStillShareable(ownerID int64, st *projection.TenantState, wsID string) bool {
	if h == nil || h.server == nil {
		return true
	}
	return h.server.isOwnerWorkspaceShareable(ownerID, st, wsID)
}

func (h *ShareHub) filterShareableThreadRecipients(ownerID int64, st *projection.TenantState, th *projection.ThreadView) []share.RecipientAccess {
	all := h.index.RecipientsForThread(ownerID, th.ID, th.WorkspaceID, th.CreatedSeq)
	if len(all) == 0 || th.WorkspaceID == "" || h.workspaceStillShareable(ownerID, st, th.WorkspaceID) {
		return all
	}
	var out []share.RecipientAccess
	for _, r := range all {
		if direct := h.index.DirectThreadPermission(ownerID, th.ID, r.UserID); direct != "" {
			r.Permission = direct
			r.Source = store.ShareTargetThread
			out = append(out, r)
		}
	}
	return out
}

func isIsolatedTurnInThread(st *projection.TenantState, threadID, turnID string) bool {
	if st == nil || threadID == "" || turnID == "" {
		return false
	}
	page := st.ThreadSnapshot(threadID)
	for round, targets := range projection.DialogueRounds(page.Turns) {
		if targets.Native() {
			continue
		}
		for _, t := range round {
			if t != nil && t.ID == turnID {
				return true
			}
		}
	}
	return false
}

func sanitizeRelayedPayload(kind journal.EventKind, raw json.RawMessage, recipientIsAdmin bool) json.RawMessage {
	encode := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	switch kind {
	case journal.EventTurnThoughtDelta:
		return nil
	case journal.EventTurnToolEvent:
		var tool projection.ToolView
		if json.Unmarshal(raw, &tool) != nil {
			return nil
		}
		return encode(share.ToolSummary(tool))
	case journal.EventTurnPermissionAsked:
		var p projection.PermissionView
		if json.Unmarshal(raw, &p) != nil || p.Kind == "project.export" {
			return nil
		}
		return encode(share.PermissionSummary(p))
	case journal.EventTurnPlanUpdated:
		var steps []projection.PlanStep
		if json.Unmarshal(raw, &steps) != nil {
			return nil
		}
		for i := range steps {
			steps[i].Content = share.RedactText(steps[i].Content)
		}
		return encode(steps)
	case journal.EventThreadCreated, journal.EventThreadForked, journal.EventThreadUpdated,
		journal.EventTurnUserMessage, journal.EventTurnTextDelta, journal.EventTurnQueued,
		journal.EventTurnQueueRevised, journal.EventTurnQueuePopped, journal.EventTurnPermissionDecided,
		journal.EventTurnCompleted, journal.EventTurnInterrupted, journal.EventWorkspaceUpdated:
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		if m == nil {
			m = map[string]any{}
		}
		for _, key := range []string{"acpSessionId", "acpSessions", "directory", "savedTrees", "pendingWrite", "guestPhase", "writeNotice", "reviewedSeq", "rawInput", "rawOutput", "askCards", "project"} {
			delete(m, key)
		}
		if !recipientIsAdmin {
			delete(m, "path")
		}
		redactFields(m)
		return encode(m)
	default:
		return raw
	}
}

func redactFields(value any) {
	switch obj := value.(type) {
	case map[string]any:
		for k, v := range obj {
			if text, ok := v.(string); ok {
				switch k {
				case "text", "content", "title", "error", "name":
					obj[k] = share.RedactText(text)
				}
			} else {
				redactFields(v)
			}
		}
	case []any:
		for _, entry := range obj {
			redactFields(entry)
		}
	}
}

// NotifyShareControl implements share.Notifier by pushing seq:0 share control frames
// to all connected sessions of recipientIDs (deduplicated).
func (h *ShareHub) NotifyShareControl(recipientIDs []int64, ev share.ControlEvent) {
	if h == nil || len(recipientIDs) == 0 {
		return
	}
	payload := map[string]any{
		"targetType":    ev.TargetType,
		"targetId":      ev.TargetID,
		"ownerUserId":   ev.OwnerUserID,
		"ownerUsername": ev.OwnerUsername,
		"ownerName":     ev.OwnerName,
		"title":         share.RedactText(ev.Title),
	}
	if ev.Permission != "" {
		payload["permission"] = ev.Permission
	}
	if ev.IncludeExistingThreads != nil {
		payload["includeExistingThreads"] = *ev.IncludeExistingThreads
	}
	if ev.SharedWith != nil {
		payload["sharedWith"] = ev.SharedWith
	}
	if ev.Thread != nil {
		payload["thread"] = ev.Thread
	}
	if ev.Workspace != nil {
		payload["workspace"] = ev.Workspace
	}
	if ev.Summary != nil {
		payload["summary"] = ev.Summary
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := journal.Event{
		Seq:         0,
		ID:          uuid.NewString(),
		Kind:        ev.Kind,
		OwnerUserID: ev.OwnerUserID,
		Payload:     raw,
		Timestamp:   time.Now().UTC(),
	}

	seen := map[int64]bool{}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, uid := range recipientIDs {
		if uid <= 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		for _, sub := range h.clients[uid] {
			sub.enqueue(frame, ev.OwnerUserID)
		}
	}
}

// NotifyContactControl implements share.Notifier by pushing seq:0 contact control frames
// to all connected sessions of recipientIDs (deduplicated).
func (h *ShareHub) NotifyContactControl(recipientIDs []int64, ev share.ContactControlEvent) {
	if h == nil || len(recipientIDs) == 0 {
		return
	}
	payload := map[string]any{}
	switch ev.Kind {
	case journal.EventContactRequested:
		if ev.Request != nil {
			payload["request"] = ev.Request
		}
	case journal.EventContactAccepted:
		if ev.Contact != nil {
			payload["contact"] = ev.Contact
		}
		payload["acceptedByUserId"] = ev.AcceptedByUserID
	case journal.EventContactRejected:
		payload["userId"] = ev.UserID
	case journal.EventContactRemoved:
		payload["userId"] = ev.UserID
		payload["removedByUserId"] = ev.RemovedByUserID
	default:
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := journal.Event{
		Seq:       0,
		ID:        uuid.NewString(),
		Kind:      ev.Kind,
		Payload:   raw,
		Timestamp: time.Now().UTC(),
	}

	seen := map[int64]bool{}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, uid := range recipientIDs {
		if uid <= 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		for _, sub := range h.clients[uid] {
			sub.enqueue(frame, 0)
		}
	}
}

// RevokeWorkspaceAccess implements share.Notifier: immediately closes recipient's PTY sessions.
func (h *ShareHub) RevokeWorkspaceAccess(ownerUserID int64, workspaceID string, targetUserID int64) {
	if h == nil || h.server == nil {
		return
	}
	h.server.closeSharedPTYs(ownerUserID, workspaceID, targetUserID)
}

// RevokeThreadAccess implements share.Notifier.
func (h *ShareHub) RevokeThreadAccess(ownerUserID int64, threadID string, targetUserID int64) {
	if h == nil || h.server == nil || h.server.actor == nil {
		return
	}
	h.server.actor.CancelSharedUserRuns(ownerUserID, threadID, targetUserID)
}

// RevokeMemberAccess implements share.Notifier when a member is deleted or disabled:
// closes all WS & PTY sessions of userID, closes PTYs on userID's workspaces, and notifies peers.
func (h *ShareHub) RevokeMemberAccess(userID int64, affected []share.RevokedPair) {
	if h == nil || h.server == nil {
		return
	}
	h.server.closeUserStreams(userID)
	h.server.closeUserPTYs(userID)

	for _, pair := range affected {
		if pair.TargetType == store.ShareTargetWorkspace {
			h.server.closeSharedPTYs(pair.OwnerUserID, pair.TargetID, pair.TargetUserID)
		}
		peerID := pair.TargetUserID
		if peerID == userID {
			peerID = pair.OwnerUserID
		}
		if peerID == 0 || peerID == userID {
			continue
		}
		h.NotifyShareControl([]int64{peerID}, share.ControlEvent{
			Kind:        journal.EventShareRevoked,
			TargetType:  pair.TargetType,
			TargetID:    pair.TargetID,
			OwnerUserID: pair.OwnerUserID,
			Title:       pair.TargetID,
		})
	}
}
