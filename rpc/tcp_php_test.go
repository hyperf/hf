package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/hyperf/hf/rpc/wire"
	"github.com/hyperf/hf/telemetry"
)

// Capture the stream at the provider. Socket reads need not align with frames.
type phpTCPListener struct {
	net.Listener
	conns []*phpTCPConn
}

func (l *phpTCPListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	conn := &phpTCPConn{Conn: c}
	l.conns = append(l.conns, conn)
	return conn, nil
}

type phpTCPConn struct {
	net.Conn
	requests, replies bytes.Buffer
}

func (c *phpTCPConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.requests.Write(p[:n])
	return n, err
}

func (c *phpTCPConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.replies.Write(p[:n])
	return n, err
}

func TestHyperfTCPDrain(t *testing.T) {
	if os.Getenv("M13_PHP") != "1" {
		t.Skip("requires isolated Hyperf runtime")
	}
	home := os.Getenv("HYPERF_PHP_HOME")
	if !filepath.IsAbs(home) {
		t.Fatal("HYPERF_PHP_HOME must be absolute")
	}
	s, err := NewServer(3*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	const method = "/example/echo"
	// ServeTCP runs one connection at a time. Inspect captures only after it returns.
	var calls []string
	if err := s.Handle(method, func(ctx context.Context, params json.RawMessage) (any, error) {
		calls = append(calls, telemetry.Current(ctx).RequestID)
		s.BeginTCPDrain()
		var args []string
		if json.Unmarshal(params, &args) != nil || len(args) != 1 {
			return nil, &Error{Code: InvalidParams, Message: "Expected one string"}
		}
		return args[0], nil
	}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := &phpTCPListener{Listener: ln}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.ServeTCP(ctx, listener, 1, 5*time.Second) }()
	cmd := exec.CommandContext(ctx, filepath.Join(home, "bin", "php"), "-d", "swoole.use_shortname=Off", "testdata/tcp.php", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	cancel()
	select {
	case serveErr := <-done:
		if !errors.Is(serveErr, context.Canceled) {
			t.Error(serveErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TCP server did not stop")
	}
	if err != nil || string(out) != "TCP drain OK\n" {
		t.Fatalf("PHP client: %v\n%s", err, out)
	}
	if len(listener.conns) != 1 || len(calls) != 1 || calls[0] != "first" {
		t.Fatalf("connections=%d handler receipts=%v", len(listener.conns), calls)
	}
	conn := listener.conns[0]
	seen := make(map[string]bool)
	for _, id := range []string{"first", "late-1", "late-2"} {
		var request struct {
			ID, Method string
			Context    telemetry.Meta
		}
		body, err := wire.Read(&conn.requests)
		if err != nil || json.Unmarshal(body, &request) != nil || request.Method != method || request.ID == "" || seen[request.ID] || request.Context.RequestID != id {
			t.Fatalf("request %s: %s (%v)", id, body, err)
		}
		seen[request.ID] = true
		body, err = wire.Read(&conn.replies)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := DecodeReplyFor(body, request.ID, request.Context)
		if reply.Meta.RequestID != id {
			t.Fatalf("lost correlation for %s: %s (%v)", id, body, err)
		}
		if id == "first" {
			if err != nil || string(reply.Result) != `"first"` {
				t.Fatalf("in-flight reply: %s (%v)", body, err)
			}
		} else if reply.Failure == nil || reply.Failure.Code != -32002 || reply.Failure.Message != "Server draining" {
			t.Fatalf("expected refusal for %s: %s (%v)", id, body, err)
		}
	}
	if conn.requests.Len() != 0 || conn.replies.Len() != 0 {
		t.Fatal("extra TCP frames")
	}
	t.Logf("jsonrpc-tcp-length-check: 1 connection, 3 distinct RPC IDs, 2 RequestException -32002, handler receipts=%v", calls)
}
