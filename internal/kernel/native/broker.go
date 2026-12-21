package native

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type reply struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

// Broker connects the local stdio tool server to one authenticated ACP session.
type Broker struct {
	path     string
	server   *http.Server
	listener net.Listener
	mu       sync.RWMutex
	handlers map[string]Handler
}

func NewBroker(path string) (*Broker, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	b := &Broker{path: path, listener: ln, handlers: make(map[string]Handler)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /native", b.handle)
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go b.server.Serve(ln)
	return b, nil
}

func (b *Broker) SocketPath() string { return b.path }
func (b *Broker) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = b.server.Shutdown(ctx)
	_ = b.listener.Close()
}
func (b *Broker) Register(fn Handler) string {
	tok := rand.Text()
	b.mu.Lock()
	b.handlers[tok] = fn
	b.mu.Unlock()
	return tok
}
func (b *Broker) Revoke(tok string) {
	b.mu.Lock()
	delete(b.handlers, tok)
	b.mu.Unlock()
}
func (b *Broker) handle(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	b.mu.RLock()
	fn := b.handlers[tok]
	b.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	if !ok || fn == nil {
		w.WriteHeader(http.StatusForbidden)
		_ = enc.Encode(reply{Error: "invalid native session"})
		return
	}
	var call Call
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&call); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = enc.Encode(reply{Error: "invalid native call"})
		return
	}
	text, err := fn(r.Context(), call)
	if err != nil {
		_ = enc.Encode(reply{Error: err.Error()})
		return
	}
	_ = enc.Encode(reply{Text: text})
}
