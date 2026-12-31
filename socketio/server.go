// Package socketio serves a Socket.IO 2.x subset over Engine.IO 3 WebSocket.
// It supports JSON events, client-requested acknowledgements and rooms.
package socketio

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"

	ws "github.com/hyperf/hf/websocket"
)

var ErrPacket = errors.New("socketio: unsupported or invalid packet")

// Handler is called serially per connection. Its return value becomes one ACK
// argument when the client requested an acknowledgement. An error ends the session.
type Handler func(*Socket, string, []json.RawMessage) (any, error)

type Server struct {
	transport *ws.Server
	handlers  map[string]Handler
	mu        sync.Mutex
	rooms     map[string]map[*Socket]bool
	// Publish optionally replaces local fanout. Set it before serving, and
	// subscribe every instance (including this one) with Deliver as receiver.
	Publish func(context.Context, string, ws.Message) error
}

type Socket struct {
	server    *Server
	request   *http.Request
	conn      *ws.Conn
	namespace string
	joined    map[string]bool
}

func New(opts ws.Options, handlers map[string]Handler) *Server {
	s := &Server{handlers: maps.Clone(handlers), rooms: map[string]map[*Socket]bool{}}
	s.transport = ws.NewServer(opts, s.serve)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("transport") != "websocket" || q.Get("EIO") != "3" || q.Has("sid") {
		http.Error(w, "requires Engine.IO 3 direct websocket", http.StatusBadRequest)
		return
	}
	s.transport.ServeHTTP(w, r)
}

func (s *Server) Shutdown(ctx context.Context) error { return s.transport.Shutdown(ctx) }
func (s *Socket) ID() string                         { return s.conn.ID() }
func (s *Socket) Namespace() string                  { return s.namespace }
func (s *Socket) Request() *http.Request             { return s.request }

func (s *Socket) Join(room string) error {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if s.joined == nil {
		return ws.ErrClosed
	}
	if room == "" || len(room) > 256 || (!s.joined[room] && len(s.joined) >= 256) {
		return ErrPacket
	}
	key := s.namespace + "," + room
	if s.server.rooms[key] == nil {
		s.server.rooms[key] = map[*Socket]bool{}
	}
	s.server.rooms[key][s] = true
	s.joined[room] = true
	return nil
}

func (s *Socket) Leave(room string) {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	s.leave(room)
}

func (s *Socket) leave(room string) {
	key := s.namespace + "," + room
	delete(s.server.rooms[key], s)
	if len(s.server.rooms[key]) == 0 {
		delete(s.server.rooms, key)
	}
	delete(s.joined, room)
}

func (s *Socket) detach() {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	for room := range s.joined {
		s.leave(room)
	}
	s.joined = nil
}

// Broadcast includes the sender if it belongs to the room.
func (s *Socket) Broadcast(room, event string, value any) error {
	return s.server.Broadcast(s.request.Context(), s.namespace, room, event, value)
}

func (s *Server) Broadcast(ctx context.Context, namespace, room, event string, value any) error {
	if s.handlers[namespace] == nil || strings.ContainsAny(namespace, ",?") || room == "" || event == "" {
		return ErrPacket
	}
	m, err := encode("42", namespace, "", event, value)
	if err != nil {
		return err
	}
	key := namespace + "," + room
	if s.Publish != nil {
		return s.Publish(ctx, key, m)
	}
	return s.Deliver(key, m)
}

// Deliver writes a trusted, already encoded room publication to local listeners.
func (s *Server) Deliver(key string, m ws.Message) error {
	s.mu.Lock()
	peers := maps.Clone(s.rooms[key])
	s.mu.Unlock()
	var errs []error
	for peer := range peers {
		if err := peer.conn.Write(m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func prefix(namespace string) string {
	if namespace == "/" {
		return ""
	}
	return namespace + ","
}

func encode(kind, ns, id string, args ...any) (ws.Message, error) {
	data, err := json.Marshal(args)
	if err != nil {
		return ws.Message{}, err
	}
	return ws.Message{Data: append([]byte(kind+prefix(ns)+id), data...)}, nil
}

func (s *Server) serve(r *http.Request, c *ws.Conn) error {
	send := func(msg string) error { return c.Write(ws.Message{Data: []byte(msg)}) }
	if err := send(`0{"sid":"` + c.ID() + `","upgrades":[],"pingInterval":25000,"pingTimeout":20000}`); err != nil {
		return err
	}
	peers := map[string]*Socket{}
	defer func() {
		for _, p := range peers {
			p.detach()
		}
	}()
	connect := func(ns string) error {
		if s.handlers[ns] == nil {
			return send("44" + prefix(ns) + `"Invalid namespace"`)
		}
		if peers[ns] == nil {
			peer := &Socket{s, r, c, ns, map[string]bool{}}
			peers[ns] = peer
			if err := peer.Join(peer.ID()); err != nil {
				return err
			}
		}
		return send("40" + prefix(ns))
	}
	if s.handlers["/"] != nil {
		if err := connect("/"); err != nil {
			return err
		}
	} else if err := send("40"); err != nil {
		return err
	}
	for {
		frame, err := c.Read()
		if err != nil {
			return err
		}
		data := string(frame.Data)
		if frame.Binary || len(data) == 0 {
			return ErrPacket
		}
		switch data[0] {
		case '1':
			return nil
		case '2':
			if err = send("3" + data[1:]); err != nil {
				return err
			}
			continue
		case '4':
			if len(data) < 2 {
				return ErrPacket
			}
		default:
			return ErrPacket
		}
		kind, body := data[1], data[2:]
		ns := "/"
		if strings.HasPrefix(body, "/") {
			ns, body, _ = strings.Cut(body, ",")
			if kind == '0' {
				ns, _, _ = strings.Cut(ns, "?")
			}
		}
		switch kind {
		case '0':
			if body != "" {
				return ErrPacket
			}
			if err = connect(ns); err != nil {
				return err
			}
		case '1':
			if p := peers[ns]; p != nil {
				p.detach()
				delete(peers, ns)
			}
		case '2':
			p := peers[ns]
			if p == nil {
				return ErrPacket
			}
			if err = p.dispatch(body); err != nil {
				return err
			}
		default:
			return ErrPacket
		}
	}
}

func (p *Socket) dispatch(body string) error {
	i := 0
	for i < len(body) && body[i] >= '0' && body[i] <= '9' {
		i++
	}
	var args []json.RawMessage
	var name string
	if i > 16 || json.Unmarshal([]byte(body[i:]), &args) != nil || len(args) == 0 || json.Unmarshal(args[0], &name) != nil || name == "" {
		return ErrPacket
	}
	response, err := p.server.handlers[p.namespace](p, name, args[1:])
	if err != nil || i == 0 {
		return err
	}
	ack, err := encode("43", p.namespace, body[:i], response)
	if err != nil {
		return err
	}
	return p.conn.Write(ack)
}

// Drain integrates a directly mounted server with httpserver.Serve.
func (s *Server) Drain(ctx context.Context) error { return s.Shutdown(ctx) }
