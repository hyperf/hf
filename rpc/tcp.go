package rpc

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hyperf/hf/rpc/wire"
)

// BeginTCPDrain permanently stops admission on all of this server's
// length-prefixed TCP connections. HTTP, Dispatch and Respond are unaffected.
// Admission is decided after reading a complete frame. Subsequent valid
// calls receive -32002 without entering the handler.
//
// Repeated calls return the same channel. It closes when all admitted frames
// have finished writing their replies or abandoned them, without waiting for
// partial frames, rejection writes or peer acknowledgements. Wait with a
// deadline outside handlers, then cancel ServeTCP and wait for it to return.
func (s *Server) BeginTCPDrain() <-chan struct{} {
	return s.tcpDrain.begin()
}

// ServeTCP accepts Hyperf's length-prefixed JSON-RPC protocol. The listener
// belongs to the server. Requests are sequential within a connection.
func (s *Server) ServeTCP(parent context.Context, ln net.Listener, limit int, idle time.Duration) error {
	return serveTCP(parent, ln, limit, idle, func(ctx context.Context, conn net.Conn) {
		s.serveTCPConn(ctx, conn, idle)
	})
}

func (s *Server) serveTCPConn(ctx context.Context, conn net.Conn, idle time.Duration) {
	for ctx.Err() == nil {
		if conn.SetReadDeadline(time.Now().Add(idle)) != nil {
			return
		}
		body, err := wire.Read(conn)
		if err != nil || ctx.Err() != nil {
			return
		}
		if s.replyTCP(ctx, conn, body, idle) != nil {
			return
		}
	}
}

func (s *Server) replyTCP(ctx context.Context, conn net.Conn, body []byte, idle time.Duration) error {
	refusal := s.tcpDrain.admit(nil)
	if refusal == nil {
		defer s.tcpDrain.finish()
	}
	reply := encodeReply(s.dispatch(ctx, body, refusal))
	if err := conn.SetWriteDeadline(time.Now().Add(idle)); err != nil {
		return err
	}
	return wire.Write(conn, reply)
}

func serveTCP(parent context.Context, ln net.Listener, limit int, idle time.Duration, serve func(context.Context, net.Conn)) error {
	if ln == nil || limit < 1 || idle <= 0 {
		return errors.New("rpc: listener, capacity and idle timeout required")
	}
	ctx, cancel := context.WithCancel(parent)
	slots := make(chan struct{}, limit)
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer func() { stop(); cancel(); ln.Close(); wg.Wait() }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case slots <- struct{}{}:
		}
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		wg.Go(func() {
			defer func() { <-slots }()
			defer conn.Close()
			interrupt := context.AfterFunc(ctx, func() { conn.Close() })
			defer interrupt()
			serve(ctx, conn)
		})
	}
}

// Exchange performs one call over an exclusively borrowed connection.
// Close the connection after any error, since reads may have partially completed.
func Exchange(ctx context.Context, conn net.Conn, b []byte) ([]byte, error) {
	if conn == nil {
		return nil, io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()); close(done) })
	defer func() {
		if !stop() {
			<-done
		}
		_ = conn.SetDeadline(time.Time{})
	}()
	if err := wire.Write(conn, b); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	reply, err := wire.Read(conn)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return reply, err
}
