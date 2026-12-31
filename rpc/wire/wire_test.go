package wire_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hyperf/hf/rpc/wire"
)

func TestPacketBytes(t *testing.T) {
	var buf bytes.Buffer
	if err := wire.WritePacket(&buf, 0x1020304, []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 0, 5, 1, 2, 3, 4, 0xff}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("frame %x, want %x", buf.Bytes(), want)
	}
	id, body, err := wire.ReadPacket(bytes.NewReader(want))
	if err != nil || id != 0x1020304 || !bytes.Equal(body, []byte{0xff}) {
		t.Fatalf("packet %d %x, %v", id, body, err)
	}
}

func TestFrameBoundaries(t *testing.T) {
	data := make([]byte, wire.MaxFrame)
	if err := wire.Write(io.Discard, data); err != nil {
		t.Fatal(err)
	}
	if err := wire.WritePacket(io.Discard, 1, data[4:]); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		wire.Write(io.Discard, nil),
		wire.WritePacket(io.Discard, 1, data[3:]),
	} {
		if !errors.Is(err, wire.ErrFrame) {
			t.Fatalf("expected frame error, got %v", err)
		}
	}
}

func TestPingUsesMuxCapacity(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	mux, err := wire.NewMux(client, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	done := make(chan error, 1)
	go func() { done <- mux.Ping(ctx) }()
	id, body, err := wire.ReadPacket(peer)
	if err != nil || id != 0 || string(body) != "ping" {
		t.Fatalf("ping %d %q, %v", id, body, err)
	}
	if _, err := mux.Call(ctx, nil); !errors.Is(err, wire.ErrBusy) {
		t.Fatalf("expected busy error, got %v", err)
	}
	if err := wire.WritePacket(peer, id, []byte("pong")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
