package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperf/hf/di"
	"github.com/hyperf/hf/event"
	"github.com/hyperf/hf/httpserver"
)

func TestM21InterruptedUpload(t *testing.T) {
	for _, mode := range []string{"disconnect", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			upload, err := Upload(UploadLimits{TempDir: dir, AllowedTypes: []string{"text/plain"}})
			if err != nil {
				t.Fatal(err)
			}
			var calls, released, ended, closed atomic.Int32
			release := make(chan struct{}, 1)
			resource := di.NewScoped(func(context.Context) (bool, func() error, error) {
				return true, func() error {
					if ended.Load() != 1 {
						t.Error("scope released before termination")
					}
					if released.Add(1) == 1 {
						release <- struct{}{}
					}
					return nil
				}, nil
			})
			d := event.New()
			if err := d.On(Received, 0, func(ctx context.Context, _ any) error {
				_, err := resource.Get(ctx)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := d.On(Terminated, 0, func(ctx context.Context, payload any) error {
				ended.Add(1)
				e := payload.(*RequestEvent)
				if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(e.Err, context.Canceled) || e.Response.Status != 408 {
					t.Errorf("termination ctx=%v err=%v status=%d", ctx.Err(), e.Err, e.Response.Status)
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Errorf("temporary upload survived: %v %v", entries, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			handle := func(*http.Request) (Response, error) {
				calls.Add(1)
				return Text(200, "unexpected"), nil
			}
			app := mustServer(t, Options{
				Events: d, MaxJSONBytes: 256, Exceptions: ExceptionChain{JSONExceptions(nil)},
				Routes: []Route{{"POST", "/file", handle, []Middleware{upload}}},
			})
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			// Only the stalled upload should exhaust the grace period. After
			// a disconnect net/http can still be closing the unread request
			// body even though our request scope has already been released.
			grace := 5 * time.Second
			if mode == "shutdown" {
				grace = 200 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() {
				done <- httpserver.Serve(ctx, ln, app, func() error {
					closed.Add(1)
					if released.Load() != 1 {
						return errors.New("server closed before scope release")
					}
					return nil
				}, grace)
			}()
			defer stop()
			conn, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			// Declare a larger body and leave the part open. Wait for a real
			// write to disk before disconnecting or draining the listener.
			_, err = fmt.Fprintf(conn, "POST /file HTTP/1.1\r\nHost: localhost\r\n"+
				"Content-Type: multipart/form-data; boundary=upload\r\nContent-Length: 2097152\r\n\r\n"+
				"--upload\r\nContent-Disposition: form-data; name=\"doc\"; filename=\"a.txt\"\r\n\r\n%s",
				strings.Repeat("a", 64<<10))
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				files, err := filepath.Glob(filepath.Join(dir, "hf-upload-*", "part-*"))
				if err != nil {
					t.Fatal(err)
				}
				if len(files) == 1 {
					if info, err := os.Stat(files[0]); err == nil && info.Size() > 0 {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("no partial file on disk")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if mode == "shutdown" {
				stop()
			} else if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-release:
				stop()
			case <-time.After(5 * time.Second):
				t.Fatal("scope not released")
			}
			select {
			case err := <-done:
				if mode == "shutdown" && !errors.Is(err, context.DeadlineExceeded) || mode == "disconnect" && err != nil {
					t.Fatalf("Serve returned %v", err)
				}
			case <-time.After(grace + 2*time.Second):
				t.Fatal("shutdown did not finish")
			}
			if calls.Load() != 0 || ended.Load() != 1 || released.Load() != 1 || closed.Load() != 1 {
				t.Fatalf("calls=%d ended=%d released=%d closed=%d", calls.Load(), ended.Load(), released.Load(), closed.Load())
			}
			if mode == "shutdown" {
				if data, err := io.ReadAll(conn); len(data) != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("connection was not closed cleanly: bytes=%d err=%v", len(data), err)
				}
			}
			t.Log("partial file removed, no endpoint call, termination -> scope release -> server close")
		})
	}
}
