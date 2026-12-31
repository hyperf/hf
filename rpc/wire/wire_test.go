package wire_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hyperf/hf/protocol"
	"github.com/hyperf/hf/rpc/wire"
)

func TestFrameCompatibility(t *testing.T) {
	var buf bytes.Buffer
	if err := wire.WritePacket(&buf, 0x1020304, []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	frame, err := protocol.Read(&buf)
	if err != nil || !bytes.Equal(frame, []byte{1, 2, 3, 4, 0xff}) {
		t.Fatalf("frame %x, %v", frame, err)
	}
	if err := protocol.Write(&buf, frame); err != nil {
		t.Fatal(err)
	}
	id, body, err := wire.ReadPacket(&buf)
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
		protocol.Write(io.Discard, nil),
	} {
		if !errors.Is(err, protocol.ErrFrame) || !errors.Is(err, wire.ErrFrame) {
			t.Fatalf("expected shared frame error, got %v", err)
		}
	}
	if _, err := wire.Read(bytes.NewReader([]byte{0, 0, 0, 2, 1})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated frame: %v", err)
	}
}

func TestMuxWithProtocolPeer(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var mux *protocol.Mux
	mux, err := wire.NewMux(client, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	done := make(chan error, 1)
	go func() { done <- mux.Ping(ctx) }()
	id, body, err := protocol.ReadPacket(peer)
	if err != nil || id != 0 || string(body) != "ping" {
		t.Fatalf("ping %d %q, %v", id, body, err)
	}
	if _, err := mux.Call(ctx, nil); !errors.Is(err, protocol.ErrBusy) || !errors.Is(err, wire.ErrBusy) {
		t.Fatalf("expected shared busy error, got %v", err)
	}
	if err := protocol.WritePacket(peer, id, []byte("pong")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
