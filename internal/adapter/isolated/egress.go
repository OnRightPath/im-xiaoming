package isolated

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

func serveEgress(ctx context.Context, mux *yamux.Session, p Profile, gateway *modelGateway) {
	slots := make(chan struct{}, 16)
	for {
		c, err := mux.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); connect(ctx, c, p, gateway) }()
		default:
			c.Close()
		}
	}
}

// Only the trusted host chooses the upstream. Passing the DNS name verbatim to
// SOCKS avoids a local DNS lookup. No direct dial or environment proxy fallback.
func connect(ctx context.Context, c net.Conn, p Profile, gateway *modelGateway) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	limit := &io.LimitedReader{R: c, N: 8192}
	reader := bufio.NewReader(limit)
	request, err := http.ReadRequest(reader)
	if err == nil && gateway != nil {
		// A model-only session must never open a second, uninspected TLS tunnel.
		limit.N = maxModelBody
		gateway.forward(ctx, c, request)
		return
	}
	if err != nil || request.Method != "CONNECT" || request.ContentLength != 0 || len(request.TransferEncoding) > 0 || p.SOCKS == "" {
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	name, port, err := net.SplitHostPort(request.RequestURI)
	if err != nil || port != "443" || !slices.Contains(p.Hosts, strings.ToLower(name)) {
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	d, err := socksDialer(p.SOCKS)
	if err != nil {
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	upstream, err := d.DialContext(dialCtx, "tcp", request.RequestURI)
	cancel()
	if err != nil {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()
	c.SetDeadline(time.Time{})
	if _, err = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	limit.N = 1 << 62
	go func() { io.Copy(upstream, reader); upstream.Close() }()
	io.Copy(c, upstream)
}
