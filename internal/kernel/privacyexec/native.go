package privacyexec

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"

	"im-xiaoming/internal/kernel/native"
)

// Native tokens never authorize /exec, even when the two servers share a socket.
func (b *Broker) RegisterNative(fn native.Handler) string {
	if fn == nil {
		return ""
	}
	tok := rand.Text()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens[tok] = sessionBinding{native: fn}
	return tok
}

func (b *Broker) handleNative(w http.ResponseWriter, r *http.Request) {
	bind, ok := b.lookupToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if !ok || bind.native == nil || r.Method != http.MethodPost {
		writeExecJSON(w, http.StatusForbidden, ExecResponse{Error: "invalid native session"})
		return
	}
	var call native.Call
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&call); err != nil {
		writeExecJSON(w, 400, ExecResponse{Error: "invalid native call"})
		return
	}
	result, err := bind.native(r.Context(), call)
	if err != nil {
		writeExecJSON(w, 200, ExecResponse{Error: err.Error()})
		return
	}
	writeExecJSON(w, 200, ExecResponse{Stdout: result})
}

func callNative(ctx context.Context, client *http.Client, token string, call native.Call) (ExecResponse, error) {
	return postBroker(ctx, client, token, "/native", call)
}
