package wire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"
	"time"
)

type short struct{ bytes.Buffer }

func (w *short) Write(p []byte) (int, error) { return w.Buffer.Write(p[:1]) }
func TestLength(t *testing.T) {
	var w short
	if Write(&w, []byte("深圳")) != nil || Write(&w, []byte("next")) != nil {
		t.Fatal()
	}
	r := iotest.OneByteReader(&w)
	for _, expected := range []string{"深圳", "next"} {
		if b, e := Read(r); e != nil || string(b) != expected {
			t.Fatal(b, e)
		}
	}
	if _, e := Read(r); e != io.EOF {
		t.Fatal(e)
	}
	if _, e := Read(bytes.NewReader([]byte{0, 0, 0, 2, 1})); e != io.ErrUnexpectedEOF {
		t.Fatal(e)
	}
	if _, e := Read(bytes.NewReader([]byte{1, 0, 0, 0})); e != ErrFrame {
		t.Fatal(e)
	}
}
func TestMultiplex(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	m, _ := NewMux(a, 2)
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	result := make(chan string, 2)
	run := func(arg string) {
		out, e := m.Call(ctx, []byte(arg))
		if e != nil || string(out) != arg+"!" {
			result <- "mismatch"
			return
		}
		result <- arg
	}
	go run("a")
	id, _, _ := ReadPacket(b)
	go run("b")
	id2, _, _ := ReadPacket(b)
	if _, err := m.Call(ctx, []byte("busy")); err != ErrBusy {
		t.Fatal(err)
	}
	WritePacket(b, id2, []byte("b!"))
	if <-result != "b" {
		t.Fatal("out of order")
	}
	WritePacket(b, id, []byte("a!"))
	if <-result != "a" {
		t.Fatal("association")
	}
	go func() {
		i, p, _ := ReadPacket(b)
		if i == 0 && string(p) == "ping" {
			WritePacket(b, 0, []byte("pong"))
		}
	}()
	if err := m.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	expired, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { _, e := m.Call(expired, []byte("cancel")); done <- e }()
	late, _, _ := ReadPacket(b)
	stop()
	if !errors.Is(<-done, context.Canceled) {
		t.Fatal("cancel")
	}
	go run("c")
	current, _, _ := ReadPacket(b)
	WritePacket(b, late, []byte("late"))
	WritePacket(b, current, []byte("c!"))
	if <-result != "c" {
		t.Fatal("late reply reused")
	}
	go func() { _, e := m.Call(ctx, []byte("close")); done <- e }()
	ReadPacket(b)
	b.Close()
	if e := <-done; e == nil {
		t.Fatal("missing disconnect")
	}
}
func TestBlockedWrite(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	m, _ := NewMux(a, 1)
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, e := m.Call(ctx, []byte("hello")); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
