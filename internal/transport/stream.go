package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"im-xiaoming/internal/adapter/pty"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type ptyStreamMeta struct {
	ownerUserID int64
	workspaceID string
	actorUserID int64
}

const (
	maxStreamCatchupEvents = 2000
	streamBatchSize        = 500
	wsWriteTimeout         = 10 * time.Second
	streamMaxReadBytes     = 64 * 1024
	ptyMaxReadBytes        = 1 * 1024 * 1024
	ptyInputQueueMaxItems  = 256
	ptyInputQueueMaxBytes  = 2 * 1024 * 1024
	streamToolSlimBytes    = 4096
)

func publicEvent(ev journal.Event) journal.Event {
	if ev.Kind == journal.EventLearnPracticeChanged || ev.Kind == journal.EventLearnGraphRevised || ev.Kind == journal.EventLearnEpisodeChanged {
		ev.Payload = json.RawMessage(`{}`)
		ev.ActorID, ev.ThreadID, ev.TurnID = "", "", ""
	}
	return ev
}

func slimStreamEvent(ev journal.Event) journal.Event {
	ev = publicEvent(ev)
	if ev.Kind != journal.EventTurnToolEvent || len(ev.Payload) <= streamToolSlimBytes {
		return ev
	}
	var tv projection.ToolEvent
	if err := json.Unmarshal(ev.Payload, &tv); err != nil {
		return ev
	}
	slim := projection.SlimToolEvent(tv)
	raw, err := json.Marshal(slim)
	if err != nil {
		return ev
	}
	ev.Payload = raw
	return ev
}

func (s *Server) newUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     s.auth.IsAllowedOrigin,
	}
}

// Register before rechecking auth so a deletion racing the upgrade cannot leave a live session.
func (s *Server) trackStream(conn *websocket.Conn, r *http.Request, userID int64) bool {
	s.streams.Store(conn, userID)
	tc, _, _, err := s.auth.AuthenticateRequest(r)
	if err != nil || tc.UserID != userID {
		s.streams.Delete(conn)
		return false
	}
	return true
}

func (s *Server) closeUserStreams(userID int64) {
	s.streams.Range(func(key, value any) bool {
		if value == userID {
			_ = key.(*websocket.Conn).Close()
		}
		return true
	})
}

func (s *Server) closeSharedPTYs(ownerUserID int64, workspaceID string, actorUserID int64) {
	s.ptyStreams.Range(func(key, value any) bool {
		meta, ok := value.(ptyStreamMeta)
		if !ok {
			return true
		}
		if meta.ownerUserID == ownerUserID && meta.actorUserID == actorUserID && (workspaceID == "" || meta.workspaceID == workspaceID) {
			_ = key.(*websocket.Conn).Close()
		}
		return true
	})
}

func (s *Server) closeUserPTYs(userID int64) {
	s.ptyStreams.Range(func(key, value any) bool {
		meta, ok := value.(ptyStreamMeta)
		if !ok {
			return true
		}
		if meta.actorUserID == userID || meta.ownerUserID == userID {
			_ = key.(*websocket.Conn).Close()
		}
		return true
	})
}

func writeWSJSON(conn *websocket.Conn, v any) error {
	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return conn.WriteJSON(v)
}

// HandleEventStream streams strictly monotonic seq Journal events with zero-gap catch-up
// (including afterSeq == 0) and explicit resync control frames if a slow consumer lags behind
// or a client reconnects ahead of a restored journal.
func (s *Server) HandleEventStream(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	var afterSeq uint64
	if rawAfter := strings.TrimSpace(r.URL.Query().Get("afterSeq")); rawAfter != "" {
		parsed, err := strconv.ParseUint(rawAfter, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid afterSeq")
			return
		}
		afterSeq = parsed
	}
	var shareSub *shareClientSub
	var shareCh <-chan journal.Event
	var shareResyncCh <-chan struct{}
	if s.shareHub != nil {
		shareSub = s.shareHub.Subscribe(tc.UserID, tc.IsAdmin())
		defer s.shareHub.Unsubscribe(shareSub)
		shareCh = shareSub.ch
		shareResyncCh = shareSub.resyncNotify
	}

	upgrader := s.newUpgrader()
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if !s.trackStream(conn, r, tc.UserID) {
		return
	}
	defer s.streams.Delete(conn)
	conn.SetReadLimit(streamMaxReadBytes)

	sub, snapshotSeq, err := s.journal.Subscribe(tc.UserID, 512)
	if err != nil {
		return
	}
	defer s.journal.Unsubscribe(sub)

	// If client cursor is ahead of the journal (e.g. after DB backup restore), trigger immediate resync.
	if afterSeq > snapshotSeq {
		_ = writeWSJSON(conn, journal.Event{
			Seq:       snapshotSeq,
			Kind:      journal.EventControlResync,
			Timestamp: time.Now().UTC(),
		})
		return
	}

	lastSentSeq := afterSeq

	// Zero-gap catch-up for afterSeq < seq <= snapshotSeq (including afterSeq == 0).
	if snapshotSeq > afterSeq {
		if snapshotSeq-afterSeq > maxStreamCatchupEvents {
			_ = writeWSJSON(conn, journal.Event{
				Seq:       snapshotSeq,
				Kind:      journal.EventControlResync,
				Timestamp: time.Now().UTC(),
			})
			return
		}
		cursor := afterSeq
		for cursor < snapshotSeq {
			batch, err := s.journal.ReplayRange(tc.UserID, cursor, snapshotSeq, streamBatchSize)
			if err != nil {
				return
			}
			if len(batch) == 0 {
				break
			}
			for _, ev := range batch {
				if ev.Seq <= lastSentSeq {
					continue
				}
				if err := writeWSJSON(conn, slimStreamEvent(ev)); err != nil {
					return
				}
				lastSentSeq = ev.Seq
			}
			cursor = batch[len(batch)-1].Seq
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	defer func() {
		_ = conn.Close()
		<-done
	}()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-done:
			return
		case <-sub.Done:
			if sub.Overflowed() {
				latest, _ := s.journal.LatestSeq(tc.UserID)
				_ = writeWSJSON(conn, journal.Event{
					Seq:       latest,
					Kind:      journal.EventControlResync,
					Timestamp: time.Now().UTC(),
				})
			}
			return
		case ev := <-sub.Ch:
			if ev.Seq <= lastSentSeq {
				continue
			}
			if err := writeWSJSON(conn, slimStreamEvent(ev)); err != nil {
				return
			}
			lastSentSeq = ev.Seq
		case sev := <-shareCh:
			if err := writeWSJSON(conn, sev); err != nil {
				return
			}
		case <-shareResyncCh:
			if shareSub != nil {
				for _, oid := range shareSub.popResyncOwners() {
					payload, _ := json.Marshal(map[string]any{"ownerUserId": oid})
					if err := writeWSJSON(conn, journal.Event{
						Seq:         0,
						Kind:        journal.EventControlSharedResync,
						OwnerUserID: oid,
						Payload:     payload,
						Timestamp:   time.Now().UTC(),
					}); err != nil {
						return
					}
				}
			}
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		}
	}
}

type ptySession interface {
	io.ReadWriteCloser
	Resize(rows, cols uint16) error
}

type ptyInputItem struct {
	data   []byte
	resize *[2]uint16
}

type ptyInputQueue struct {
	mu       sync.Mutex
	items    []ptyInputItem
	queued   int
	closed   bool
	notifyCh chan struct{}
}

func newPTYInputQueue() *ptyInputQueue {
	return &ptyInputQueue{notifyCh: make(chan struct{}, 1)}
}

func (q *ptyInputQueue) push(item ptyInputItem) bool {
	q.mu.Lock()
	if q.closed || len(q.items) >= ptyInputQueueMaxItems || q.queued+len(item.data) > ptyInputQueueMaxBytes {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, item)
	q.queued += len(item.data)
	q.mu.Unlock()
	select {
	case q.notifyCh <- struct{}{}:
	default:
	}
	return true
}

func (q *ptyInputQueue) pop() (ptyInputItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return ptyInputItem{}, false
	}
	item := q.items[0]
	q.items[0] = ptyInputItem{}
	q.items = q.items[1:]
	if len(q.items) == 0 {
		q.items = q.items[:0]
	}
	q.queued -= len(item.data)
	return item, true
}

func (q *ptyInputQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.queued = 0
	q.mu.Unlock()
	select {
	case q.notifyCh <- struct{}{}:
	default:
	}
}

func bridgePTYStream(conn *websocket.Conn, sess ptySession) {
	ctx, cancel := context.WithCancel(context.Background())
	queue := newPTYInputQueue()
	var closeOnce sync.Once
	shutdown := func() {
		closeOnce.Do(func() {
			cancel()
			queue.close()
			_ = conn.Close()
			_ = sess.Close()
		})
	}
	defer shutdown()

	var wg sync.WaitGroup

	// PTY stdout -> WebSocket
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer shutdown()
		buf := make([]byte, 4096)
		for {
			n, err := sess.Read(buf)
			if n > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
				if wErr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); wErr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// Bounded queue -> PTY stdin (decoupled from WebSocket reads so input backpressure never hides disconnects)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer shutdown()
		for {
			item, ok := queue.pop()
			if !ok {
				select {
				case <-ctx.Done():
					return
				case <-queue.notifyCh:
					continue
				}
			}
			if item.resize != nil {
				_ = sess.Resize(item.resize[0], item.resize[1])
				continue
			}
			for off := 0; off < len(item.data); {
				n, err := sess.Write(item.data[off:])
				if n > 0 {
					off += n
				}
				if err != nil || n == 0 {
					return
				}
			}
		}
	}()

	// WebSocket -> bounded input queue
	for {
		mt, msg, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var item ptyInputItem
		if mt == websocket.TextMessage && len(msg) > 0 && msg[0] == '{' {
			var ctrl struct {
				Type string `json:"type"`
				Rows uint16 `json:"rows"`
				Cols uint16 `json:"cols"`
				Data string `json:"data"`
			}
			if json.Unmarshal(msg, &ctrl) == nil {
				switch ctrl.Type {
				case "resize":
					item.resize = &[2]uint16{ctrl.Rows, ctrl.Cols}
				case "input":
					item.data = []byte(ctrl.Data)
				default:
					item.data = msg
				}
			} else {
				item.data = msg
			}
		} else {
			item.data = msg
		}
		if !queue.push(item) {
			break
		}
	}

	shutdown()
	wg.Wait()
}

// HandlePTYStream upgrades to an interactive PolicyGate + OS-sandboxed PTY terminal stream.
func (s *Server) HandlePTYStream(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	cwd, scopedTC, err := s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, true)
	if err != nil {
		writeDomainErr(w, err)
		return
	}

	upgrader := s.newUpgrader()
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if !s.trackStream(conn, r, tc.UserID) {
		return
	}
	defer s.streams.Delete(conn)

	// Register PTY session by (ownerUserID, workspaceID, actorUserID) BEFORE re-checking
	// share authorization so a concurrent revocation racing the upgrade can never survive.
	s.ptyStreams.Store(conn, ptyStreamMeta{
		ownerUserID: ownerUserID,
		workspaceID: wsID,
		actorUserID: tc.UserID,
	})
	defer s.ptyStreams.Delete(conn)
	if ownerUserID != tc.UserID {
		if s.shares == nil || s.shares.WorkspacePermission(ownerUserID, wsID, tc.UserID) != store.SharePermissionCollaborate {
			return
		}
	}
	conn.SetReadLimit(ptyMaxReadBytes)

	sess, err := pty.Start(s.policy, s.sandbox, scopedTC, cwd, 28, 100)
	if err != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		_ = conn.WriteMessage(websocket.TextMessage, []byte("Terminal start failed: "+err.Error()+"\r\n"))
		return
	}
	bridgePTYStream(conn, sess)
}
