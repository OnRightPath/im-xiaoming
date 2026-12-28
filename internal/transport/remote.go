package transport

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/remote"
)

func remotePost(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return false
	}
	return true
}

func (s *Server) writeRemoteStatus(w http.ResponseWriter, userID int64) {
	writeJSON(w, http.StatusOK, map[string]any{
		"pair":  s.remoteHub.PairForUser(userID),
		"nodes": s.remoteHub.List(userID),
	})
}

func (s *Server) manageRemote(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if !remotePost(w, r) {
		return
	}
	if !tc.IsAdmin() {
		writeErr(w, http.StatusForbidden, "admin required")
		return
	}
	var req struct {
		Action string `json:"action"`
		NodeID string `json:"nodeId"`
	}
	if !decodeJSONBody(w, r, 4096, false, &req, "too large", "invalid request") {
		return
	}
	switch req.Action {
	case "issue":
		s.remoteHub.Issue(tc.UserID)
	case "status":
	case "revoke_pair":
		s.remoteHub.RevokePair(tc.UserID)
	case "revoke":
		if !s.remoteHub.Revoke(tc.UserID, req.NodeID) {
			writeErr(w, http.StatusNotFound, "remote node not found")
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "unknown action")
		return
	}
	s.writeRemoteStatus(w, tc.UserID)
}

func (s *Server) exchangeRemote(w http.ResponseWriter, r *http.Request) {
	if !remotePost(w, r) {
		return
	}
	var req remote.ExchangeRequest
	if !decodeJSONBody(w, r, 4096, false, &req, "too large", "invalid request") {
		return
	}
	grant, err := s.remoteHub.Exchange(req.Code)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid or expired pairing code")
		return
	}
	writeJSON(w, http.StatusOK, grant)
}

func (s *Server) handleRemoteWS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" || token == r.Header.Get("Authorization") {
		writeErr(w, http.StatusUnauthorized, "remote token required")
		return
	}
	if _, ok := s.remoteHub.Authorize(token); !ok {
		writeErr(w, http.StatusUnauthorized, "remote token expired or revoked")
		return
	}
	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			return r.Header.Get("Origin") == "" || (s.auth != nil && s.auth.IsAllowedOrigin(r))
		},
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(remote.MaxMessageBytes)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hello remote.Message
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "hello" {
		return
	}
	var info remote.NodeInfo
	raw, err := json.Marshal(hello.Payload)
	if err != nil || json.Unmarshal(raw, &info) != nil {
		return
	}
	link, err := s.remoteHub.Attach(token, info, conn)
	if err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "revoked"), time.Now().Add(5*time.Second))
		return
	}
	defer s.remoteHub.Detach(link)
	if err := link.Send(remote.Message{Type: "ready", Payload: map[string]string{"nodeId": link.NodeID()}}); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		s.remoteHub.Touch(link)
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	conn.SetPingHandler(func(data string) error {
		s.remoteHub.Touch(link)
		if err := link.Pong(data); err != nil {
			return err
		}
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if link.Ping() != nil {
					return
				}
			case <-done:
				return
			}
		}
	}()
	for {
		var message remote.Message
		if err := conn.ReadJSON(&message); err != nil {
			return
		}
		switch message.Type {
		case "result":
			s.remoteHub.Resolve(link, message)
		case "leave":
			s.remoteHub.Leave(link)
			return
		}
	}
}
