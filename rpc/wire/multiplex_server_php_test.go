package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Record the wire before Mux discards replies to abandoned calls.
type multiplexTrace struct {
	net.Conn
	mu   sync.Mutex
	wire bytes.Buffer
}

func (c *multiplexTrace) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	c.wire.Write(b[:n])
	c.mu.Unlock()
	return n, err
}

func TestHyperfMultiplexServer(t *testing.T) {
	if os.Getenv("M5_MULTIPLEX_SOCKET_SRC") == "" {
		t.Skip("requires the isolated Hyperf + multiplex/socket fixture")
	}
	for _, key := range []string{"HYPERF_PHP_HOME", "M5_MULTIPLEX_SRC", "M5_MULTIPLEX_SOCKET_SRC"} {
		if !filepath.IsAbs(os.Getenv(key)) {
			t.Fatalf("%s must be absolute", key)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	php := filepath.Join(os.Getenv("HYPERF_PHP_HOME"), "bin", "php")
	cmd := exec.CommandContext(ctx, php, "-d", "swoole.use_shortname=Off", "-d", "display_errors=stderr", "testdata/multiplex_server.php")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil || stderr.Len() != 0 {
			t.Errorf("PHP server: %v\n%s", err, &stderr)
		}
	}()
	events := bufio.NewScanner(stdout)
	if !events.Scan() {
		t.Fatalf("missing PHP listener: %v", events.Err())
	}
	addr, ok := strings.CutPrefix(events.Text(), "LISTEN ")
	endpoint, err := netip.ParseAddrPort(addr)
	if !ok || err != nil || endpoint.Addr().String() != "127.0.0.1" || endpoint.Port() == 0 {
		t.Fatalf("invalid PHP listener %q", events.Text())
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	trace := &multiplexTrace{Conn: conn}
	mux, err := NewMux(trace, 2)
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	defer mux.Close()

	decode := func(body []byte) any {
		t.Helper()
		d := json.NewDecoder(bytes.NewReader(body))
		d.UseNumber()
		var v any
		if !json.Valid(body) || d.Decode(&v) != nil {
			t.Fatalf("invalid JSON %q", body)
		}
		return v
	}
	check := func(got []byte, want string) {
		t.Helper()
		if !reflect.DeepEqual(decode(got), decode([]byte(want))) {
			t.Fatalf("response %s, want %s", got, want)
		}
	}
	call := func(req, want string) {
		t.Helper()
		got, err := mux.Call(ctx, []byte(req))
		if err != nil {
			t.Fatalf("call %s: %v", req, err)
		}
		check(got, want)
	}
	block := func(callCtx context.Context, req, event string) <-chan response {
		t.Helper()
		done := make(chan response, 1)
		go func() {
			body, err := mux.Call(callCtx, []byte(req))
			done <- response{body, err}
		}()
		if !events.Scan() || events.Text() != event {
			t.Fatalf("expected %s from handler, got %q: %v", event, events.Text(), events.Err())
		}
		return done
	}

	// The real PHP handler has entered channel 1 and cannot leave until
	// release is called. The two JSON IDs differ only by their JSON type.
	slow := block(ctx, `{"id":"9007199254740993","path":"/example/hold","data":{"message":"慢请求"},"extra":{"X-Trace":"one"},"context":{"key":"slow"}}`, "WAIT 1")
	if err := mux.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	call(`{"id":9007199254740993,"path":"/example/echo","data":["你好"],"context":{"key":"fast"}}`,
		`{"id":9007199254740993,"result":"你好","context":{"key":"fast"}}`)
	call(`{"id":"release","path":"/example/release"}`, `{"id":"release","result":true,"context":[]}`)
	reply := <-slow
	if reply.err != nil {
		t.Fatal(reply.err)
	}
	check(reply.body, `{"id":"9007199254740993","result":["慢请求","one"],"context":{"key":"slow","server":"php"}}`)

	call(`{"id":"missing","path":"/example/missing","context":{"key":"missing"}}`,
		`{"id":"missing","error":{"code":404,"message":"Not Found.","data":null},"context":{"key":"missing"}}`)
	call(`{"id":"invalid","path":"/example/echo","data":[]}`,
		`{"id":"invalid","error":{"code":400,"message":"The params is invalid.","data":{"class":"Hyperf\\RpcMultiplex\\Exception\\InvalidArgumentException","code":0,"message":"The params is invalid."}},"context":[]}`)
	call(`{"id":"failure","path":"/example/fail","context":{"key":"error"}}`,
		`{"id":"failure","error":{"code":500,"message":"业务拒绝","data":{"class":"RuntimeException","code":409,"message":"业务拒绝"}},"context":{"key":"error"}}`)
	call(`{"path":"/example/echo","data":{"message":"恢复"}}`, `{"id":null,"result":"恢复","context":[]}`)

	// Cancel only after the handler starts. The next call reuses the JSON ID
	// and releases the abandoned request, whose reply must arrive first.
	abandoned, stop := context.WithCancel(ctx)
	defer stop()
	late := block(abandoned, `{"id":"same","path":"/example/hold","data":["迟到"]}`, "WAIT 8")
	stop()
	if got := <-late; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("expected cancellation, got %s %v", got.body, got.err)
	}
	call(`{"id":"same","path":"/example/release"}`, `{"id":"same","result":true,"context":[]}`)

	trace.mu.Lock()
	defer trace.mu.Unlock()
	for _, want := range []uint32{0, 2, 1, 3, 4, 5, 6, 7, 8, 9} {
		id, body, err := ReadPacket(&trace.wire)
		if err != nil || id != want {
			t.Fatalf("expected frame %d, got %d: %v", want, id, err)
		}
		if id == 0 && string(body) != "pong" {
			t.Fatalf("unexpected heartbeat %q", body)
		}
		if id == 8 {
			check(body, `{"id":"same","result":["迟到",""],"context":{"server":"php"}}`)
		}
	}
	t.Log("Go -> Hyperf TcpServer: in-flight ping, replies 2 before 1, exact IDs, context, extra, 404/400/500, recovery, late reply 8 after cancellation isolated from 9")
}
