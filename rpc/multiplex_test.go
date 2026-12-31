package rpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hyperf/hf/invocation"
	"github.com/hyperf/hf/rpc/wire"
)

func multiplexConn(t *testing.T, s *MultiplexServer, limit int) (net.Conn, context.CancelFunc) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.ServeTCP(ctx, ln, 2, limit, 5*time.Second) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("multiplex server did not stop")
		}
	})
	conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn, cancel
}

func sendPacket(t *testing.T, conn net.Conn, channel uint32, body string) {
	t.Helper()
	if err := wire.WritePacket(conn, channel, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

func wantPacket(t *testing.T, conn net.Conn, channel uint32, want string) {
	t.Helper()
	id, got, err := wire.ReadPacket(conn)
	if err != nil || id != channel || string(got) != want {
		t.Fatalf("channel %d body %.512s err %v, want channel %d body %s", id, got, err, channel, want)
	}
}

func TestMultiplexConfiguration(t *testing.T) {
	if _, err := NewMultiplexServer(0); err == nil {
		t.Fatal("missing timeout accepted")
	}
	s, _ := NewMultiplexServer(time.Second)
	h := func(context.Context, MultiplexRequest) (MultiplexResult, error) { return MultiplexResult{}, nil }
	if s.Handle("", h) == nil || s.Handle("/test", nil) == nil || s.Handle("/test", h) != nil || s.Handle("/test", h) == nil {
		t.Fatal("invalid or duplicate route accepted")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, limits := range [][2]int{{0, 1}, {1, 0}} {
		if err := s.ServeTCP(ctx, ln, limits[0], limits[1], time.Second); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("invalid limits accepted", limits)
		}
	}
}

func TestMultiplexServer(t *testing.T) {
	s, err := NewMultiplexServer(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	if err := s.Handle("/slow", func(ctx context.Context, req MultiplexRequest) (MultiplexResult, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return MultiplexResult{Value: req.Data}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Handle("/example/echo", func(ctx context.Context, req MultiplexRequest) (MultiplexResult, error) {
		info, ok := invocation.Current(ctx)
		if !ok || info.Kind != invocation.RPC || info.Name != req.Path || string(req.ID) != `"req-1"` || string(req.Extra) != "[]" {
			t.Error("missing invocation or changed request", info, req)
		}
		var args []string
		if json.Unmarshal(req.Data, &args) != nil || len(args) != 1 {
			return MultiplexResult{}, &Error{Code: InvalidParams, Message: "Bad arguments"}
		}
		return MultiplexResult{Value: args[0], Context: req.Context}, nil
	}); err != nil {
		t.Fatal(err)
	}
	conn, _ := multiplexConn(t, s, 2)
	sendPacket(t, conn, 0, "ping")
	wantPacket(t, conn, 0, "pong")
	sendPacket(t, conn, 42, `{"id":9007199254740993,"path":"/slow","data":{"a":1}}`)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("slow call not started")
	}
	var frame bytes.Buffer
	if err := wire.WritePacket(&frame, 7, []byte(`{"id":"req-1","path":"/example/echo","data":["hello"],"extra":[],"context":{"key":"value"}}`)); err != nil {
		t.Fatal(err)
	}
	for _, b := range frame.Bytes() {
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	wantPacket(t, conn, 7, `{"id":"req-1","result":"hello","context":{"key":"value"}}`)
	close(release)
	wantPacket(t, conn, 42, `{"id":9007199254740993,"result":{"a":1},"context":[]}`)
}

func TestErrorResponseContext(t *testing.T) {
	s, err := NewMultiplexServer(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Handle("/example/create", func(context.Context, MultiplexRequest) (MultiplexResult, error) {
		out := MultiplexResult{Context: json.RawMessage(`{"trace":"demo-1"}`)}
		return out, &Error{Code: 400, Message: "Invalid input"}
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := multiplexConn(t, s, 1)
	sendPacket(t, conn, 7, `{"id":"r1","path":"/example/create","data":[],"context":{"trace":"demo-1","extra":"omit"}}`)
	wantPacket(t, conn, 7, `{"id":"r1","error":{"code":400,"message":"Invalid input","data":[]},"context":{"trace":"demo-1"}}`)
}

func TestMultiplexOptions(t *testing.T) {
	handler := func(_ context.Context, req MultiplexRequest) (MultiplexResult, error) {
		out := MultiplexResult{Value: req.Path, Context: req.Context}
		switch string(req.Data) {
		case "[1]":
			return out, errors.New("private")
		case "[2]":
			return out, &Error{Code: InternalError, Message: "Public"}
		case "[3]":
			panic("private")
		}
		return out, nil
	}
	strict, _ := NewMultiplexServer(time.Second)
	if err := strict.Handle("/test", handler); err != nil {
		t.Fatal(err)
	}
	conn, _ := multiplexConn(t, strict, 2)
	sendPacket(t, conn, 1, `{"path":"/test","data":[]}`)
	wantPacket(t, conn, 1, `{"id":null,"error":{"code":-32600,"message":"Invalid request","data":[]},"context":[]}`)
	sendPacket(t, conn, 2, `{"id":2,"path":"/test","data":[],"context":null}`)
	wantPacket(t, conn, 2, `{"id":2,"error":{"code":-32602,"message":"Invalid params","data":[]},"context":[]}`)
	sendPacket(t, conn, 3, `{"id":3,"path":"test","data":[]}`)
	wantPacket(t, conn, 3, `{"id":3,"error":{"code":-32601,"message":"Method not found","data":[]},"context":[]}`)

	data := json.RawMessage(`{"class":"NotFound"}`)
	opts := MultiplexOptions{
		AllowMissingID: true, AllowNullContext: true, AddLeadingSlash: true,
		ProtocolErrors: map[int]Error{
			InvalidRequest: {Code: 400, Message: "Bad request"},
			MethodNotFound: {Code: 404, Message: "Missing", Data: data},
			InternalError:  {Code: 500, Message: "Failed"},
		},
	}
	s, err := NewMultiplexServerWithOptions(time.Second, opts)
	if err != nil {
		t.Fatal(err)
	}
	clear(opts.ProtocolErrors)
	data[2] = 'x'
	if err := s.Handle("/test", handler); err != nil {
		t.Fatal(err)
	}
	conn, _ = multiplexConn(t, s, 2)
	sendPacket(t, conn, 4, `{"path":"test","data":[],"context":null}`)
	wantPacket(t, conn, 4, `{"id":null,"result":"/test","context":[]}`)
	sendPacket(t, conn, 5, `{"id":"bad","id":5,"path":"test","data":[]}`)
	wantPacket(t, conn, 5, `{"id":null,"error":{"code":400,"message":"Bad request","data":[]},"context":[]}`)
	sendPacket(t, conn, 6, `{"id":6,"path":"test","data":[],"context":false}`)
	wantPacket(t, conn, 6, `{"id":6,"error":{"code":-32602,"message":"Invalid params","data":[]},"context":[]}`)
	sendPacket(t, conn, 7, `{"id":7,"path":"missing","data":[],"context":{"private":1}}`)
	wantPacket(t, conn, 7, `{"id":7,"error":{"code":404,"message":"Missing","data":{"class":"NotFound"}},"context":[]}`)
	for _, arg := range []int{1, 3} {
		sendPacket(t, conn, 8, fmt.Sprintf(`{"id":8,"path":"/test","data":[%d],"context":{"private":1}}`, arg))
		wantPacket(t, conn, 8, `{"id":8,"error":{"code":500,"message":"Failed","data":[]},"context":[]}`)
	}
	// A public error remains a business error even when its code coincides
	// with a mapped protocol failure.
	sendPacket(t, conn, 9, `{"id":9,"path":"/test","data":[2],"context":{"trace":"ok"}}`)
	wantPacket(t, conn, 9, `{"id":9,"error":{"code":-32603,"message":"Public","data":[]},"context":{"trace":"ok"}}`)
	sendPacket(t, conn, 10, `{"id":10,"path":"/test","data":[2],"context":["\ud800"]}`)
	wantPacket(t, conn, 10, `{"id":10,"error":{"code":500,"message":"Failed","data":[]},"context":[]}`)
}

func TestMultiplexInvalidMappings(t *testing.T) {
	for _, mapping := range []map[int]Error{
		{123: {Code: 400, Message: "Unknown source"}},
		{InvalidParams: {Message: "Zero code"}},
		{InvalidParams: {Code: 400}},
		{InvalidParams: {Code: 400, Message: "\xff"}},
		{InvalidParams: {Code: 400, Message: "Bad", Data: json.RawMessage(`1`)}},
		{InvalidParams: {Code: 400, Message: "Bad", Data: json.RawMessage(`{`)}},
		{InvalidParams: {Code: 400, Message: "Bad", Data: json.RawMessage(`["\ud800"]`)}},
		{InvalidParams: {Code: 400, Message: strings.Repeat("x", MaxBytes)}},
	} {
		if _, err := NewMultiplexServerWithOptions(time.Second, MultiplexOptions{ProtocolErrors: mapping}); err == nil {
			t.Fatal("accepted invalid mapping")
		}
	}

	// A mapping that fits with a null ID may exceed the response limit
	// with a long ID. Preserve the ID and the original safe error.
	s, err := NewMultiplexServerWithOptions(time.Second, MultiplexOptions{
		ProtocolErrors: map[int]Error{InvalidParams: {Code: 400, Message: strings.Repeat("x", MaxBytes-128)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := multiplexConn(t, s, 1)
	id := strings.Repeat("i", 256)
	sendPacket(t, conn, 1, fmt.Sprintf(`{"id":"%s","path":"/test","data":false}`, id))
	wantPacket(t, conn, 1, fmt.Sprintf(`{"id":"%s","error":{"code":-32602,"message":"Invalid params","data":[]},"context":[]}`, id))
}

func TestMultiplexConcurrentWrites(t *testing.T) {
	const count = 12
	payload := strings.Repeat("x", 32<<10)
	ready := make(chan struct{}, count)
	release := make(chan struct{})
	s, _ := NewMultiplexServer(5 * time.Second)
	s.Handle("/echo", func(ctx context.Context, req MultiplexRequest) (MultiplexResult, error) {
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		out := MultiplexResult{Value: payload, Context: req.Context}
		if string(req.Data) == "[false]" {
			return out, fmt.Errorf("private wrapper: %w", &Error{Code: 422, Message: "Invalid", Data: json.RawMessage(`{"field":"name"}`)})
		}
		return out, nil
	})
	conn, _ := multiplexConn(t, s, count)
	want := make(map[uint32]string)
	for i := range count {
		channel := uint32(i + 11)
		sendPacket(t, conn, channel, fmt.Sprintf(`{"id":%d,"path":"/echo","data":[%t],"context":{"trace":"t-%d"}}`, i, i%2 == 0, i))
		if i%2 == 0 {
			want[channel] = fmt.Sprintf(`{"id":%d,"result":"%s","context":{"trace":"t-%d"}}`, i, payload, i)
		} else {
			want[channel] = fmt.Sprintf(`{"id":%d,"error":{"code":422,"message":"Invalid","data":{"field":"name"}},"context":{"trace":"t-%d"}}`, i, i)
		}
	}
	for range count {
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Fatal("handlers not running concurrently")
		}
	}
	sendPacket(t, conn, 99, `{"id":"busy","path":"/echo","data":[]}`)
	wantPacket(t, conn, 99, `{"id":"busy","error":{"code":-32000,"message":"Server busy","data":[]},"context":[]}`)
	sendPacket(t, conn, 0, "ping")
	wantPacket(t, conn, 0, "pong")
	close(release)
	for range count {
		channel, body, err := wire.ReadPacket(conn)
		if err != nil || want[channel] == "" || string(body) != want[channel] {
			t.Fatalf("mixed or repeated reply on %d: %.128s %v", channel, body, err)
		}
		delete(want, channel)
	}
}

func TestMultiplexDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := NewMultiplexServer(time.Second)
		s.Handle("/wait", func(ctx context.Context, _ MultiplexRequest) (MultiplexResult, error) {
			<-ctx.Done()
			return MultiplexResult{Context: json.RawMessage(`{"trace":"private"}`)}, &Error{Code: 404, Message: "Late"}
		})
		server, client := net.Pipe()
		defer client.Close()
		go s.serveConn(t.Context(), server, 1, 5*time.Second)
		sendPacket(t, client, 6, `{"id":1,"path":"/wait","data":[]}`)
		wantPacket(t, client, 6, `{"id":1,"error":{"code":-32001,"message":"Deadline exceeded","data":[]},"context":[]}`)
	})
}

func TestMultiplexErrors(t *testing.T) {
	s, _ := NewMultiplexServer(5 * time.Second)
	s.Handle("/test", func(ctx context.Context, req MultiplexRequest) (MultiplexResult, error) {
		private := MultiplexResult{Context: json.RawMessage(`{"trace":"private"}`)}
		switch string(req.Data) {
		case "[1]":
			panic("private")
		case "[2]":
			return private, errors.New("private")
		case "[3]":
			return MultiplexResult{}, &Error{Code: 404, Message: "Missing", Data: json.RawMessage(`{"reason":"absent"}`)}
		case "[4]":
			return MultiplexResult{Value: strings.Repeat("x", MaxBytes)}, nil
		case "[5]":
			return MultiplexResult{Context: json.RawMessage(`"invalid"`)}, nil
		case "[6]":
			return private, &Error{Code: 1, Message: "private", Data: json.RawMessage(`1`)}
		case "[7]":
			return MultiplexResult{}, &Error{Code: 1, Message: "private", Data: json.RawMessage(strings.Repeat("[", 510) + strings.Repeat("]", 510))}
		case "[8]":
			return MultiplexResult{Context: json.RawMessage(`["\ud800"]`)}, nil
		case "[9]":
			return MultiplexResult{Value: json.RawMessage(`"\udc00"`)}, nil
		case "[10]":
			return MultiplexResult{Context: json.RawMessage(`["\ud800"]`)}, &Error{Code: 400, Message: "private"}
		case "[11]":
			return private, &Error{Code: 0, Message: "private"}
		case "[12]":
			return MultiplexResult{Value: make(chan int), Context: private.Context}, nil
		case "[13]":
			return MultiplexResult{Context: json.RawMessage(`{"trace":"` + strings.Repeat("x", MaxBytes) + `"}`)}, &Error{Code: 400, Message: "private"}
		}
		return MultiplexResult{}, nil
	})
	conn, _ := multiplexConn(t, s, 4)
	for i, tc := range []struct {
		input, id string
		code      int
	}{
		{`{`, "null", ParseError},
		{`{"id":1,"id":2,"path":"/test","data":[]}`, "null", InvalidRequest},
		{`{"id":1,"path":"/missing","data":[]}`, "1", MethodNotFound},
		{`{"id":2,"path":"/test","data":"oops"}`, "2", InvalidParams},
		{`{"id":3,"path":"/test","data":[],"context":false}`, "3", InvalidParams},
		{`{"id":4,"path":"/test","data":[],"extra":0}`, "4", InvalidParams},
		{`{"id":"a","path":"/test","data":[1]}`, `"a"`, InternalError},
		{`{"id":"b","path":"/test","data":[2]}`, `"b"`, InternalError},
		{`{"id":4,"path":"/test","data":[4]}`, "4", InternalError},
		{`{"id":5,"path":"/test","data":[5]}`, "5", InternalError},
		{`{"id":6,"path":"/test","data":[6]}`, "6", InternalError},
		{`{"id":7,"path":"/test","data":[7]}`, "7", InternalError},
		{`{"id":8,"path":"/test","data":[8]}`, "8", InternalError},
		{`{"id":9,"path":"/test","data":[9]}`, "9", InternalError},
		{`{"id":10,"path":"/test","data":[10]}`, "10", InternalError},
		{`{"id":11,"path":"/test","data":[11]}`, "11", InternalError},
		{`{"id":12,"path":"/test","data":[12]}`, "12", InternalError},
		{`{"id":13,"path":"/test","data":[13]}`, "13", InternalError},
		{`{"id":"\udc00","path":"/test","data":[]}`, "null", InvalidRequest},
	} {
		sendPacket(t, conn, uint32(i+1), tc.input)
		channel, body, err := wire.ReadPacket(conn)
		var r struct {
			ID, Result, Context json.RawMessage
			Error               Error
		}
		if err != nil || channel != uint32(i+1) || json.Unmarshal(body, &r) != nil ||
			string(r.ID) != tc.id || r.Result != nil || string(r.Context) != "[]" ||
			r.Error.Code != tc.code || r.Error.Message == "" || string(r.Error.Data) != "[]" ||
			bytes.Contains(body, []byte("private")) {
			t.Fatalf("%s: channel %d %.512s %v", tc.input, channel, body, err)
		}
	}
	sendPacket(t, conn, 20, `{"id":1,"path":"/test","data":[3]}`)
	wantPacket(t, conn, 20, `{"id":1,"error":{"code":404,"message":"Missing","data":{"reason":"absent"}},"context":[]}`)
	sendPacket(t, conn, 21, `{"id":null,"path":"/test","data":[],"extra":null,"context":{"key":"private"}}`)
	wantPacket(t, conn, 21, `{"id":null,"result":null,"context":[]}`)

	// Two enclosing objects count toward PHP's depth limit. Brackets in
	// strings, literal backslashes and valid UTF-16 pairs must round-trip.
	data := strings.Repeat("[", 509) + `"\"[[\\ud800\uD83D\ude00"` + strings.Repeat("]", 509)
	reply := multiplexReply{Failure: &Error{Code: 404, Message: "Missing", Data: json.RawMessage(data)}}
	if !bytes.Contains(reply.encode(), []byte(data)) {
		t.Fatal("lost valid error data at PHP's depth boundary")
	}
}

func TestMultiplexCancellation(t *testing.T) {
	for _, mode := range []string{"disconnect", "shutdown", "drain-shutdown", "oversize", "invalid-heartbeat"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := NewMultiplexServer(time.Minute)
			started, stopped := make(chan struct{}), make(chan error, 1)
			s.Handle("/wait", func(ctx context.Context, _ MultiplexRequest) (MultiplexResult, error) {
				close(started)
				<-ctx.Done()
				stopped <- ctx.Err()
				return MultiplexResult{}, ctx.Err()
			})
			conn, cancel := multiplexConn(t, s, 1)
			sendPacket(t, conn, 1, `{"id":1,"path":"/wait","data":[]}`)
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("handler not started")
			}
			var drained <-chan struct{}
			switch mode {
			case "disconnect":
				conn.Close()
			case "shutdown":
				cancel()
			case "drain-shutdown":
				drained = s.BeginDrain()
				cancel()
			case "oversize":
				if _, err := conn.Write(binary.BigEndian.AppendUint32(nil, wire.MaxFrame+1)); err != nil {
					t.Fatal(err)
				}
			case "invalid-heartbeat":
				sendPacket(t, conn, 0, "echo")
			}
			select {
			case err := <-stopped:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("handler not canceled")
			}
			if mode == "drain-shutdown" {
				select {
				case <-drained:
				case <-time.After(time.Second):
					t.Fatal("canceled call blocked drain")
				}
			}
			if mode != "disconnect" {
				if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
					t.Fatalf("expected closed connection: %v", err)
				}
			}
		})
	}
}

// A client may issue its next call immediately after consuming a reply,
// before the server goroutine that wrote the frame runs again.
func TestMultiplexSequentialAtLimit(t *testing.T) {
	s, _ := NewMultiplexServer(time.Second)
	s.Handle("/ok", func(context.Context, MultiplexRequest) (MultiplexResult, error) {
		return MultiplexResult{Value: true}, nil
	})
	server, client := net.Pipe()
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go s.serveConn(t.Context(), server, 1, 5*time.Second)
	for channel := uint32(1); channel <= 100; channel++ {
		sendPacket(t, client, channel, `{"id":1,"path":"/ok","data":[]}`)
		wantPacket(t, client, channel, `{"id":1,"result":true,"context":[]}`)
	}
}
