package wire

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

type response struct {
	body []byte
	err  error
}

// Mux owns one net.Conn. IDs are never reused, so late replies cannot satisfy a
// different caller. A transport failure fails all outstanding calls. Redial
// explicitly to avoid silently replaying writes.
type Mux struct {
	conn    net.Conn
	mu      sync.Mutex
	last    uint32
	limit   int
	pending map[uint32]chan response
	writing chan struct{}
	closed  error
}

// NewMux takes ownership of conn on success and allows up to limit pending
// calls, including pings. The caller must close the mux when done.
func NewMux(conn net.Conn, limit int) (*Mux, error) {
	if conn == nil || limit <= 0 {
		return nil, ErrFrame
	}
	m := &Mux{conn: conn, limit: limit, pending: map[uint32]chan response{}, writing: make(chan struct{}, 1)}
	go m.readLoop()
	return m, nil
}
func (m *Mux) shutdown(err error) {
	m.mu.Lock()
	if m.closed != nil {
		m.mu.Unlock()
		return
	}
	m.closed = err
	for id, ch := range m.pending {
		ch <- response{err: err}
		delete(m.pending, id)
	}
	m.mu.Unlock()
	_ = m.conn.Close()
}
func (m *Mux) Close() error { m.shutdown(net.ErrClosed); return nil }
func (m *Mux) readLoop() {
	for {
		id, b, err := ReadPacket(m.conn)
		if err != nil {
			m.shutdown(err)
			return
		}
		if id == 0 && string(b) != "pong" {
			m.shutdown(ErrFrame)
			return
		}
		m.mu.Lock()
		if id > m.last {
			m.mu.Unlock()
			m.shutdown(ErrFrame)
			return
		}
		if ch := m.pending[id]; ch != nil {
			delete(m.pending, id)
			ch <- response{body: b}
		}
		m.mu.Unlock()
	}
}

// ErrBusy signals a full mux or a second concurrent ping.
var ErrBusy = errors.New("wire: too many in-flight calls")

func (m *Mux) Ping(ctx context.Context) error {
	_, err := m.exchange(ctx, []byte("ping"), true)
	return err
}
func (m *Mux) Call(ctx context.Context, body []byte) ([]byte, error) {
	return m.exchange(ctx, body, false)
}
func (m *Mux) exchange(ctx context.Context, b []byte, ping bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(b) > MaxFrame-4 {
		return nil, ErrFrame
	}
	ch := make(chan response, 1)
	m.mu.Lock()
	if m.closed != nil {
		err := m.closed
		m.mu.Unlock()
		return nil, err
	}
	if len(m.pending) >= m.limit || ping && m.pending[0] != nil {
		m.mu.Unlock()
		return nil, ErrBusy
	}
	var id uint32
	if !ping {
		if m.last == ^uint32(0) {
			m.mu.Unlock()
			return nil, errors.New("wire: reconnect before channel ID wrap")
		}
		m.last++
		id = m.last
	}
	m.pending[id] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.pending[id] == ch {
			delete(m.pending, id)
		}
		m.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp := <-ch:
		return resp.body, resp.err
	case m.writing <- struct{}{}:
	}
	if ctx.Err() != nil {
		<-m.writing
		return nil, ctx.Err()
	}
	// Interrupt a blocked writer on cancellation. A partial frame makes the
	// whole stream unusable. Reset deadlines before allowing the next writer.
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = m.conn.SetWriteDeadline(time.Now()); close(done) })
	err := WritePacket(m.conn, id, b)
	if !stop() {
		<-done
	}
	if e := m.conn.SetWriteDeadline(time.Time{}); err == nil {
		err = e
	}
	if err != nil {
		m.shutdown(err)
	}
	<-m.writing
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	select {
	case resp := <-ch:
		return resp.body, resp.err
	case <-ctx.Done():
		if ping {
			m.shutdown(ctx.Err())
		}
		return nil, ctx.Err()
	}
}
