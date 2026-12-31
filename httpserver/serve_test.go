package httpserver_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/hyperf/hf/application"
	"github.com/hyperf/hf/httpserver"
)

type listener struct {
	err    error
	closes int
}

func (l *listener) Accept() (net.Conn, error) { return nil, l.err }
func (l *listener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l *listener) Close() error              { l.closes++; return nil }

type handler struct {
	http.Handler
	drainErr error
}

func (h handler) Drain(context.Context) error { return h.drainErr }

func TestMixedServerShutdown(t *testing.T) {
	if reflect.TypeFor[httpserver.Drainer]() != reflect.TypeFor[application.Drainer]() {
		t.Fatal("drainer interface identity changed")
	}
	ln := &listener{err: errors.New("accept failed")}
	h := handler{http.NotFoundHandler(), errors.New("drain failed")}
	closeErr := errors.New("cleanup failed")
	err := httpserver.Serve(t.Context(), ln, h, func() error { return closeErr }, time.Second)
	if ln.closes != 1 || !errors.Is(err, ln.err) || !errors.Is(err, h.drainErr) || !errors.Is(err, closeErr) {
		t.Fatalf("listener closes=%d, serve error=%v", ln.closes, err)
	}
}

func TestMixedTimeouts(t *testing.T) {
	ln := &listener{err: errors.New("unexpected accept")}
	var limits application.HTTPTimeouts = httpserver.HTTPTimeouts{Idle: -1}
	err := httpserver.ServeWithTimeouts(t.Context(), ln, http.NotFoundHandler(), nil, time.Second, limits)
	if err == nil || errors.Is(err, ln.err) || ln.closes != 1 {
		t.Fatalf("invalid limits: listener closes=%d, serve error=%v", ln.closes, err)
	}
}
