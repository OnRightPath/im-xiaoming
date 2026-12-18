package isolated

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"im-xiaoming/internal/pkg/runner"
)

func TestPausedOptionsAreInertAndValidated(t *testing.T) {
	p := Profile{
		ID: "isolated-test", Name: "Test", Image: "local/test", Command: []string{"agent"},
		Paused: PausedOptions{
			SSH: "worker", Credential: "SERVICE_API_KEY",
			SOCKS: "127.0.0.1:1080", Hosts: []string{"model.example"},
		},
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if cmd := p.command(t.Context()); cmd.Args[0] != "docker" {
		t.Fatal("paused SSH alias must not route the container to a remote machine")
	}
	client, server := net.Pipe()
	defer client.Close()
	go connect(t.Context(), server, p, nil)
	client.SetDeadline(time.Now().Add(time.Second))
	io.WriteString(client, "CONNECT model.example:443 HTTP/1.1\r\nHost: model.example\r\n\r\n")
	if data, err := io.ReadAll(client); err != nil || !strings.Contains(string(data), "403") {
		t.Fatalf("paused proxy should refuse connections: %s %v", data, err)
	}
	for _, paused := range []PausedOptions{
		{SSH: "-option"}, {Credential: "invalid-key"}, {SOCKS: "127.0.0.1:9000"},
		{SOCKS: "10.0.0.1:1080", Hosts: []string{"model.example"}},
		{SOCKS: "127.0.0.1:1080", Hosts: []string{"*.example"}},
	} {
		p.Paused = paused
		if p.Validate() == nil {
			t.Fatalf("accepted invalid paused settings: %+v", paused)
		}
	}
}

func TestEgressDenied(t *testing.T) {
	for _, host := range []string{"example.org:443", "api.anthropic.com:22", "api.anthropic.com.evil:443", "127.0.0.1:443", "api.anthropic.com:443"} {
		c, s := net.Pipe()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		go connect(t.Context(), s, Profile{Hosts: []string{"api.anthropic.com"}, SOCKS: addr}, nil)
		c.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(c, "CONNECT "+host+" HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n")
		data, err := io.ReadAll(c)
		c.Close()
		want := "403"
		if host == "api.anthropic.com:443" {
			want = "502"
		}
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("host %q %s %v", host, data, err)
		}
	}
}

func testSOCKSProxy(t *testing.T) string {
	t.Helper()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(target.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var greeting [2]byte
				if _, err := io.ReadFull(conn, greeting[:]); err != nil {
					return
				}
				methods := make([]byte, greeting[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				if _, err := conn.Write([]byte{5, 0}); err != nil {
					return
				}
				var request [4]byte
				if _, err := io.ReadFull(conn, request[:]); err != nil {
					return
				}
				var host string
				switch request[3] {
				case 1:
					address := make([]byte, 4)
					if _, err := io.ReadFull(conn, address); err != nil {
						return
					}
					host = net.IP(address).String()
				case 3:
					var size [1]byte
					if _, err := io.ReadFull(conn, size[:]); err != nil {
						return
					}
					address := make([]byte, size[0])
					if _, err := io.ReadFull(conn, address); err != nil {
						return
					}
					host = string(address)
				default:
					return
				}
				var port [2]byte
				if _, err := io.ReadFull(conn, port[:]); err != nil {
					return
				}
				if host != "api.anthropic.com" || binary.BigEndian.Uint16(port[:]) != 443 {
					t.Errorf("unexpected SOCKS destination %s:%d", host, binary.BigEndian.Uint16(port[:]))
					_, _ = conn.Write([]byte{5, 2, 0, 1, 127, 0, 0, 1, 0, 0})
					return
				}
				upstream, err := net.Dial("tcp", target.Listener.Addr().String())
				if err != nil {
					t.Errorf("connect local TLS fixture: %v", err)
					return
				}
				defer upstream.Close()
				if _, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
					return
				}
				go func() { _, _ = io.Copy(upstream, conn) }()
				_, _ = io.Copy(conn, upstream)
			}()
		}
	}()
	return listener.Addr().String()
}

func TestDockerSession(t *testing.T) {
	config := os.Getenv("IM_TEST_ISOLATED")
	if config == "" {
		t.Skip("set IM_TEST_ISOLATED to an installed profile list")
	}
	profiles, err := Load(config)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := profiles["isolated-claude"]
	if !ok {
		t.Fatal("isolated-claude profile is missing from IM_TEST_ISOLATED")
	}
	p.SOCKS = testSOCKSProxy(t)
	p.Command = []string{"sh", "-ec", `test "$(id -u)" = 1000
 test ! -e /var/run/docker.sock
 test ! -e /workspace/.git
 test "$(cat a)" = 'test'
 echo 'changed' > a
 echo 'added' > b
 if curl --noproxy '*' -s -m 4 -I https://1.1.1.1 >/dev/null ; then exit 10; fi
 curl -kfsS -m 10 -I https://api.anthropic.com >/dev/null
 if curl -kfsS -m 5 -I https://example.org >/dev/null ; then exit 11; fi
 echo ok
 cat`}
	if err := p.validate(); err != nil {
		t.Fatalf("invalid isolated test profile: %+v: %v", p, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, p, map[string]runner.File{"a": {Text: "test", Mode: 0644}}, "", os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := make([]byte, 3)
	if _, err = io.ReadFull(s, b); err != nil || string(b) != "ok\n" {
		t.Fatalf("egress and isolation checks failed: %s %v", b, err)
	}
	changes, err := s.Collect()
	if err != nil || len(changes) != 2 || changes["a"].Text != "changed\n" || changes["b"].Text != "added\n" {
		t.Fatalf("changes=%v err=%v", changes, err)
	}
}
