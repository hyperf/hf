// Package websocket adapts RFC 6455 connections for HTTP handlers and consumers.
// A connection needs one reader; multiple writers can safely share it.
package websocket

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	ws "github.com/gorilla/websocket"
)

var (
	ErrClosed   = errors.New("websocket: connection closed")
	ErrTooLarge = ws.ErrReadLimit
	ErrText     = errors.New("websocket: invalid UTF-8 text")
)

// Options bounds each message (across fragments) and each I/O operation.
// Heartbeat defaults to 20s, a negative value disables outgoing pings.
// The peer must send messages, pings or pongs within the read timeout.
type Options struct {
	MaxBytes                             int64
	Heartbeat, ReadTimeout, WriteTimeout time.Duration
}

func (o Options) defaults() Options {
	if o.MaxBytes <= 0 {
		o.MaxBytes = 1 << 20
	}
	if o.Heartbeat == 0 {
		o.Heartbeat = 20 * time.Second
	}
	if o.ReadTimeout <= 0 {
		o.ReadTimeout = 60 * time.Second
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = 5 * time.Second
	}
	return o
}

type Message struct {
	Data   []byte
	Binary bool
}

type Conn struct {
	id    string
	raw   *ws.Conn
	opts  Options
	write sync.Mutex
	stop  sync.Once
	done  chan struct{}
}

func wrap(raw *ws.Conn, opts Options) *Conn {
	o := opts.defaults()
	c := &Conn{id: rand.Text(), raw: raw, opts: o, done: make(chan struct{})}
	raw.SetReadLimit(o.MaxBytes)
	raw.SetPongHandler(func(string) error { return c.renew() })
	pong := raw.PingHandler()
	raw.SetPingHandler(func(data string) error {
		if err := c.renew(); err != nil {
			return err
		}
		return pong(data)
	})
	if o.Heartbeat > 0 {
		go c.heartbeat()
	}
	return c
}

func (c *Conn) renew() error { return c.raw.SetReadDeadline(time.Now().Add(c.opts.ReadTimeout)) }
func (c *Conn) heartbeat() {
	timer := time.NewTicker(c.opts.Heartbeat)
	defer timer.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-timer.C:
			if err := c.raw.WriteControl(ws.PingMessage, nil, time.Now().Add(c.opts.WriteTimeout)); err != nil {
				c.Close()
				return
			}
		}
	}
}

// ID is local to this endpoint. Send the server's ID to a peer explicitly if needed.
func (c *Conn) ID() string { return c.id }

func (c *Conn) Read() (Message, error) {
	if err := c.renew(); err != nil {
		return Message{}, err
	}
	kind, data, err := c.raw.ReadMessage()
	if err != nil {
		return Message{}, err
	}
	if kind == ws.TextMessage && !utf8.Valid(data) {
		c.shutdown(ws.CloseInvalidFramePayloadData)
		return Message{}, ErrText
	}
	return Message{Data: data, Binary: kind == ws.BinaryMessage}, nil
}

func (c *Conn) Write(m Message) error {
	if int64(len(m.Data)) > c.opts.MaxBytes {
		return ErrTooLarge
	}
	kind := ws.TextMessage
	if m.Binary {
		kind = ws.BinaryMessage
	} else if !utf8.Valid(m.Data) {
		return ErrText
	}
	c.write.Lock()
	defer c.write.Unlock()
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	if err := c.raw.SetWriteDeadline(time.Now().Add(c.opts.WriteTimeout)); err != nil {
		return err
	}
	return c.raw.WriteMessage(kind, m.Data)
}

func (c *Conn) Close() error { return c.shutdown(ws.CloseNormalClosure) }
func (c *Conn) shutdown(code int) error {
	var err error
	c.stop.Do(func() {
		close(c.done)
		_ = c.raw.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(code, ""), time.Now().Add(c.opts.WriteTimeout))
		err = c.raw.Close()
	})
	return err
}

// Server registers connections for targeted pushes. Mount one per route.
// The handler owns the read loop and must return on read error.
type Server struct {
	opts     Options
	handle   func(*http.Request, *Conn) error
	mu       sync.Mutex
	peers    map[string]*Conn
	stopping bool
	active   sync.WaitGroup
	drained  chan struct{}
	// OnError optionally observes handler errors other than a normal close.
	// Set it before serving requests.
	OnError func(error)
}

func NewServer(o Options, handler func(*http.Request, *Conn) error) *Server {
	return &Server{opts: o.defaults(), handle: handler, peers: make(map[string]*Conn), drained: make(chan struct{})}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	// Track the handshake too. A racing upgrade must finish before drain returns.
	s.active.Add(1)
	s.mu.Unlock()
	defer s.active.Done()
	up := ws.Upgrader{HandshakeTimeout: s.opts.WriteTimeout} // default same-origin check
	raw, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := wrap(raw, s.opts)
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		c.shutdown(ws.CloseGoingAway)
		return
	}
	s.peers[c.id] = c
	s.mu.Unlock()
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.peers, c.id)
		s.mu.Unlock()
	}()
	if err = s.handle(r, c); err != nil && !ws.IsCloseError(err, ws.CloseNormalClosure, ws.CloseGoingAway) {
		c.shutdown(ws.CloseInternalServerErr)
		if s.OnError != nil {
			s.OnError(err)
		}
	}
}

// Push confirms a local write, not receipt by the remote application.
func (s *Server) Push(id string, m Message) error {
	s.mu.Lock()
	c := s.peers[id]
	stopping := s.stopping
	s.mu.Unlock()
	if c == nil || stopping {
		return ErrClosed
	}
	return c.Write(m)
}

// Shutdown stops admission, sends going-away, and waits for handlers.
// A deadline bounds the wait even if application code blocks.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if !s.stopping {
		s.stopping = true
		go func() { s.active.Wait(); close(s.drained) }()
		for _, c := range s.peers {
			go c.shutdown(ws.CloseGoingAway)
		}
	}
	s.mu.Unlock()
	select {
	case <-s.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Drain integrates a directly mounted server with httpserver.Serve.
func (s *Server) Drain(ctx context.Context) error { return s.Shutdown(ctx) }
