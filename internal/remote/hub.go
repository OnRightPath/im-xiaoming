package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var (
	ErrNotFound = errors.New("remote node not found")
	ErrOffline  = errors.New("remote node is offline")
	ErrClosed   = errors.New("remote hub is closed")
)

type pairGrant struct {
	userID    int64
	expiresAt time.Time
}

type node struct {
	id        string
	userID    int64
	tokenHash string
	expiresAt time.Time

	mu      sync.Mutex
	info    NodeInfo
	conn    *websocket.Conn
	revoked bool
	pending map[string]chan Message
	writeMu sync.Mutex
}

type Hub struct {
	mu     sync.Mutex
	now    func() time.Time
	pairs  map[string]pairGrant
	nodes  map[string]*node
	tokens map[string]string
	closed bool
}

type Link struct {
	node *node
	conn *websocket.Conn
}

func (l *Link) NodeID() string {
	if l == nil || l.node == nil {
		return ""
	}
	return l.node.id
}

func NewHub() *Hub {
	return &Hub{
		now:    time.Now,
		pairs:  make(map[string]pairGrant),
		nodes:  make(map[string]*node),
		tokens: make(map[string]string),
	}
}

func randomToken(bytesCount int) string {
	buf := make([]byte, bytesCount)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func randomPairCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var b strings.Builder
	b.Grow(12)
	for range 12 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		b.WriteByte(alphabet[n.Int64()])
	}
	return b.String()
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func cleanNodeText(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 {
		value = value[:256]
	}
	return value
}

func (h *Hub) Issue(userID int64) Pair {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for code, grant := range h.pairs {
		if grant.userID == userID || !now.Before(grant.expiresAt) {
			delete(h.pairs, code)
		}
	}
	code := randomPairCode()
	for h.pairs[code].userID != 0 {
		code = randomPairCode()
	}
	grant := pairGrant{userID: userID, expiresAt: now.Add(PairTTL)}
	h.pairs[code] = grant
	return Pair{Code: code, ExpiresAt: grant.expiresAt}
}

func (h *Hub) PairForUser(userID int64) *Pair {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for code, grant := range h.pairs {
		if !now.Before(grant.expiresAt) {
			delete(h.pairs, code)
			continue
		}
		if grant.userID == userID {
			return &Pair{Code: code, ExpiresAt: grant.expiresAt}
		}
	}
	return nil
}

func (h *Hub) RevokePair(userID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for code, grant := range h.pairs {
		if grant.userID == userID {
			delete(h.pairs, code)
		}
	}
}

func (h *Hub) Exchange(code string) (ExchangeResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ExchangeResponse{}, ErrClosed
	}
	code = normalizeCode(code)
	grant, ok := h.pairs[code]
	now := h.now()
	if !ok || !now.Before(grant.expiresAt) {
		delete(h.pairs, code)
		return ExchangeResponse{}, ErrNotFound
	}
	delete(h.pairs, code)
	token := randomToken(32)
	hash := tokenDigest(token)
	id := "node-" + randomToken(12)
	n := &node{
		id:        id,
		userID:    grant.userID,
		tokenHash: hash,
		expiresAt: now.Add(SessionTTL),
		pending:   make(map[string]chan Message),
	}
	n.info = NodeInfo{ID: id, Name: id, LastSeen: now}
	h.nodes[id] = n
	h.tokens[hash] = id
	return ExchangeResponse{NodeID: id, Token: token, ExpiresAt: n.expiresAt}, nil
}

func (h *Hub) Authorize(token string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return "", false
	}
	id := h.tokens[tokenDigest(strings.TrimSpace(token))]
	n := h.nodes[id]
	if n == nil || !h.now().Before(n.expiresAt) {
		return "", false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return id, !n.revoked
}

func (h *Hub) Attach(token string, info NodeInfo, conn *websocket.Conn) (*Link, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	id := h.tokens[tokenDigest(strings.TrimSpace(token))]
	n := h.nodes[id]
	if n == nil || !h.now().Before(n.expiresAt) {
		return nil, ErrNotFound
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.revoked {
		return nil, ErrNotFound
	}
	if n.conn != nil {
		_ = n.conn.Close()
	}
	now := h.now().UTC()
	info.ID = n.id
	info.Name = cleanNodeText(info.Name)
	info.Hostname = cleanNodeText(info.Hostname)
	info.OS = cleanNodeText(info.OS)
	info.Arch = cleanNodeText(info.Arch)
	info.Username = cleanNodeText(info.Username)
	info.Version = cleanNodeText(info.Version)
	if info.Name == "" {
		info.Name = info.Hostname
	}
	if info.Name == "" {
		info.Name = n.id
	}
	info.Online = true
	info.ConnectedAt = now
	info.LastSeen = now
	n.info = info
	n.conn = conn
	n.expiresAt = h.now().Add(SessionTTL)
	return &Link{node: n, conn: conn}, nil
}

func (h *Hub) List(userID int64) []NodeInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	result := make([]NodeInfo, 0)
	for _, n := range h.nodes {
		if n.userID != userID || !now.Before(n.expiresAt) {
			continue
		}
		n.mu.Lock()
		if !n.revoked {
			result = append(result, n.info)
		}
		n.mu.Unlock()
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Online != result[j].Online {
			return result[i].Online
		}
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func (h *Hub) failPendingLocked(n *node, message string) {
	for id, ch := range n.pending {
		delete(n.pending, id)
		ch <- Message{Type: "result", ID: id, Error: message}
	}
}

func closeSocket(n *node, conn *websocket.Conn, code int, reason string) {
	if conn == nil {
		return
	}
	n.writeMu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(5*time.Second))
	n.writeMu.Unlock()
	_ = conn.Close()
}

func (h *Hub) removeNodeLocked(n *node, code int, reason string) *websocket.Conn {
	n.mu.Lock()
	if n.revoked {
		n.mu.Unlock()
		return nil
	}
	n.revoked = true
	n.info.Online = false
	conn := n.conn
	n.conn = nil
	h.failPendingLocked(n, ErrNotFound.Error())
	delete(h.nodes, n.id)
	delete(h.tokens, n.tokenHash)
	n.mu.Unlock()
	closeSocket(n, conn, code, reason)
	return conn
}

func (h *Hub) Revoke(userID int64, nodeID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.nodes[strings.TrimSpace(nodeID)]
	if n == nil || n.userID != userID {
		return false
	}
	h.removeNodeLocked(n, websocket.ClosePolicyViolation, "revoked by owner")
	return true
}

func (h *Hub) Leave(link *Link) {
	if link == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	link.node.mu.Lock()
	current := link.node.conn == link.conn
	link.node.mu.Unlock()
	if current {
		h.removeNodeLocked(link.node, websocket.CloseNormalClosure, "client closed")
	}
}

func (h *Hub) Detach(link *Link) {
	if link == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := link.node
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conn != link.conn || n.revoked {
		return
	}
	n.conn = nil
	n.info.Online = false
	n.info.LastSeen = h.now().UTC()
	h.failPendingLocked(n, ErrOffline.Error())
}

func (h *Hub) Touch(link *Link) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := link.node
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conn == link.conn && !n.revoked {
		n.info.LastSeen = h.now().UTC()
		n.expiresAt = h.now().Add(SessionTTL)
	}
}

func (l *Link) Send(message Message) error {
	if l == nil || l.node == nil || l.conn == nil {
		return ErrOffline
	}
	l.node.writeMu.Lock()
	defer l.node.writeMu.Unlock()
	_ = l.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return l.conn.WriteJSON(message)
}

func (l *Link) Ping() error {
	if l == nil || l.node == nil || l.conn == nil {
		return ErrOffline
	}
	l.node.writeMu.Lock()
	defer l.node.writeMu.Unlock()
	return l.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
}

func (l *Link) Pong(data string) error {
	if l == nil || l.node == nil || l.conn == nil {
		return ErrOffline
	}
	l.node.writeMu.Lock()
	defer l.node.writeMu.Unlock()
	return l.conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(10*time.Second))
}

func (h *Hub) Request(ctx context.Context, userID int64, nodeID, method string, payload any, out any) error {
	h.mu.Lock()
	n := h.nodes[strings.TrimSpace(nodeID)]
	h.mu.Unlock()
	if n == nil || n.userID != userID {
		return ErrNotFound
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	id := randomToken(12)
	ch := make(chan Message, 1)
	n.mu.Lock()
	if n.revoked {
		n.mu.Unlock()
		return ErrNotFound
	}
	if n.conn == nil || !n.info.Online {
		n.mu.Unlock()
		return ErrOffline
	}
	conn := n.conn
	link := &Link{node: n, conn: conn}
	n.pending[id] = ch
	n.mu.Unlock()
	if err := link.Send(Message{Type: "request", ID: id, Method: method, Payload: payload}); err != nil {
		n.mu.Lock()
		delete(n.pending, id)
		n.mu.Unlock()
		return fmt.Errorf("send remote request: %w", err)
	}
	select {
	case response := <-ch:
		if response.Error != "" {
			return errors.New(response.Error)
		}
		if out == nil || response.Payload == nil {
			return nil
		}
		raw, err := json.Marshal(response.Payload)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode remote response: %w", err)
		}
		return nil
	case <-ctx.Done():
		n.mu.Lock()
		if n.pending[id] == ch {
			delete(n.pending, id)
		}
		n.mu.Unlock()
		go func() { _ = link.Send(Message{Type: "cancel", ID: id}) }()
		return ctx.Err()
	}
}

func (h *Hub) Resolve(link *Link, message Message) {
	if link == nil {
		return
	}
	h.mu.Lock()
	n := link.node
	h.mu.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conn != link.conn || n.revoked {
		return
	}
	ch := n.pending[message.ID]
	if ch != nil {
		delete(n.pending, message.ID)
		ch <- message
	}
	n.info.LastSeen = h.now().UTC()
	n.expiresAt = h.now().Add(SessionTTL)
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	h.pairs = make(map[string]pairGrant)
	for _, n := range h.nodes {
		h.removeNodeLocked(n, websocket.CloseNormalClosure, "server shutting down")
	}
}
