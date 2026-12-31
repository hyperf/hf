package rpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hyperf/hf/rpc/wire"
	"github.com/hyperf/hf/telemetry"
)

func TestTCPDrain(t *testing.T) {
	const trace = "00-1234567890abcdef1234567890abcdef-0123456789abcdef-01"
	call := []byte(`{"jsonrpc":"2.0","id":"rpc-id","method":"/echo","params":[42],"context":{"request_id":"trace-id","traceparent":"` + trace + `"}}`)
	check := func(t *testing.T, raw []byte, rejected bool) {
		t.Helper()
		reply, err := DecodeReplyFor(raw, "rpc-id", telemetry.Meta{RequestID: "trace-id", Traceparent: trace})
		if reply.Meta.RequestID != "trace-id" || reply.Meta.Traceparent == "" || !reply.Meta.Valid() {
			t.Fatalf("missing correlation: %s (%v)", raw, err)
		}
		if rejected {
			if reply.Failure == nil || reply.Failure.Code != -32002 || reply.Failure.Message != "Server draining" || transient(err) || dependencyFailure(err) {
				t.Fatalf("unexpected refusal: %s (%v)", raw, err)
			}
		} else if err != nil || string(reply.Result) != "[42]" {
			t.Fatalf("unexpected echo: %s (%v)", raw, err)
		}
	}

	for _, mode := range []string{"write", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := fixture(t)
				serve := func() net.Conn {
					server, client := net.Pipe()
					go func() { defer server.Close(); s.serveTCPConn(t.Context(), server, time.Minute) }()
					return client
				}
				a, b := serve(), serve()
				defer a.Close()
				defer b.Close()
				if err := wire.Write(a, call); err != nil {
					t.Fatal(err)
				}
				// A is blocked writing its response. B has only sent a length.
				if _, err := b.Write(binary.BigEndian.AppendUint32(nil, uint32(len(call)))); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				done := s.BeginTCPDrain()
				select {
				case <-done:
					t.Fatal("drained before writing the response")
				default:
				}
				if mode == "write" {
					raw, err := wire.Read(a)
					if err != nil {
						t.Fatal(err)
					}
					check(t, raw, false)
				} else {
					a.Close()
				}
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("idle connection or partial frame blocked drain")
				}
				if _, err := b.Write(call); err != nil {
					t.Fatal(err)
				}
				raw, err := wire.Read(b)
				if err != nil {
					t.Fatal(err)
				}
				check(t, raw, true)
				if s.BeginTCPDrain() != done {
					t.Fatal("drain signal changed")
				}
			})
		})
	}

	serve := func(t *testing.T, s *Server) (func() net.Conn, context.CancelFunc) {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		done := make(chan error, 1)
		go func() { done <- s.ServeTCP(ctx, ln, 2, 5*time.Second) }()
		t.Cleanup(func() {
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			case <-time.After(2 * time.Second):
				t.Error("TCP server did not stop")
			}
		})
		return func() net.Conn {
			t.Helper()
			conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { conn.Close() })
			return conn
		}, cancel
	}

	t.Run("cancel during drain", func(t *testing.T) {
		s, _ := NewServer(time.Minute, nil)
		started, stopped := make(chan struct{}), make(chan error, 1)
		if err := s.Handle("/echo", func(ctx context.Context, _ json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			stopped <- ctx.Err()
			return nil, ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		dial, cancel := serve(t, s)
		if err := wire.Write(dial(), call); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("handler not running")
		}
		done := s.BeginTCPDrain()
		raw, err := Exchange(t.Context(), dial(), call)
		if err != nil {
			t.Fatal(err)
		}
		check(t, raw, true)
		select {
		case <-done:
			t.Fatal("drain completed while handler was blocked")
		default:
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("canceled handler blocked drain")
		}
		select {
		case err := <-stopped:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		default:
			t.Fatal("drain completed before the handler returned")
		}
	})

	t.Run("validation and transport isolation", func(t *testing.T) {
		s := fixture(t)
		select {
		case <-s.BeginTCPDrain():
		default:
			t.Fatal("idle drain blocked")
		}
		dial, _ := serve(t, s)
		conn := dial()
		ctx := t.Context()
		for _, tc := range []struct {
			raw  string
			code int
		}{
			{`{`, ParseError},
			{`[]`, InvalidRequest},
			{`{"jsonrpc":"2.0","id":1,"method":"/unknown","params":[]}`, MethodNotFound},
			{`{"jsonrpc":"2.0","id":1,"method":"/echo","params":42}`, InvalidParams},
			{`{"jsonrpc":"2.0","id":1,"method":"/echo","params":[],"context":{"deadline_ms":1}}`, Timeout},
			{`{"jsonrpc":"2.0","id":1,"method":"/bad","params":[]}`, -32002},
		} {
			raw, err := Exchange(ctx, conn, []byte(tc.raw))
			var reply Reply
			if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Failure == nil || reply.Failure.Code != tc.code {
				t.Fatalf("%s: %s (%v)", tc.raw, raw, err)
			}
		}
		raw, err := Exchange(ctx, conn, call)
		if err != nil {
			t.Fatal(err)
		}
		check(t, raw, true)
		check(t, s.Respond(ctx, call), false)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(call)))
		check(t, rec.Body.Bytes(), false)
	})
}
