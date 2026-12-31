package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hyperf/hf/invocation"
	"github.com/hyperf/hf/rpc/wire"
)

// MultiplexRequest keeps Hyperf's positional or named arguments and metadata
// as JSON. ID is a string, integer or null and is independent of the channel.
type MultiplexRequest struct {
	ID      json.RawMessage
	Path    string
	Data    json.RawMessage
	Extra   json.RawMessage
	Context json.RawMessage
}

// MultiplexResult encodes nil Value as a successful null. Context is sent on
// success and on explicit public *Error responses. It defaults to an empty
// PHP array. Only include fields that are safe to propagate.
type MultiplexResult struct {
	Value   any
	Context json.RawMessage
}

// MultiplexHandler must honor cancellation. Return *Error to expose a public
// code, message and optional JSON object or array as data.
type MultiplexHandler func(context.Context, MultiplexRequest) (MultiplexResult, error)

const multiplexBusy = -32000

// MultiplexOptions enables individual compatibility rules for older clients.
// The zero value preserves strict request validation and protocol error codes.
type MultiplexOptions struct {
	// AllowMissingID treats an omitted id as JSON null.
	AllowMissingID bool
	// AllowNullContext turns an explicit null context into an empty PHP array.
	AllowNullContext bool
	// AddLeadingSlash prefixes nonempty request paths that lack a slash.
	AddLeadingSlash bool
	// ProtocolErrors replaces framework failures by code. Supported keys are
	// ParseError, InvalidRequest, InvalidParams, MethodNotFound, InternalError,
	// Timeout, -32000 (busy) and -32002 (draining). Public handler errors
	// are never remapped.
	ProtocolErrors map[int]Error
}

// MultiplexServer serves the JSON profile of Hyperf multiplex.default.
type MultiplexServer struct {
	mu      sync.RWMutex
	routes  map[string]MultiplexHandler
	drain   callDrain
	timeout time.Duration
	options MultiplexOptions
}

// NewMultiplexServer sets the deadline for each handler.
func NewMultiplexServer(timeout time.Duration) (*MultiplexServer, error) {
	return NewMultiplexServerWithOptions(timeout, MultiplexOptions{})
}

// NewMultiplexServerWithOptions validates and copies the compatibility rules.
// Mapped errors require a nonzero code, a message and optional PHP array data.
func NewMultiplexServerWithOptions(timeout time.Duration, opts MultiplexOptions) (*MultiplexServer, error) {
	if timeout <= 0 {
		return nil, errors.New("rpc: positive timeout required")
	}
	mappings := opts.ProtocolErrors
	opts.ProtocolErrors = make(map[int]Error, len(mappings))
	for code, failure := range mappings {
		switch code {
		case ParseError, InvalidRequest, InvalidParams, MethodNotFound, InternalError, Timeout, multiplexBusy, serverDraining:
		default:
			return nil, fmt.Errorf("rpc: unknown multiplex protocol error %d", code)
		}
		if (multiplexReply{Failure: &failure}).encode() == nil {
			return nil, fmt.Errorf("rpc: invalid multiplex error mapping for %d", code)
		}
		failure.Data = bytes.Clone(failure.Data)
		opts.ProtocolErrors[code] = failure
	}
	return &MultiplexServer{routes: make(map[string]MultiplexHandler), timeout: timeout, options: opts}, nil
}

// Handle registers an exact path. Handlers may run concurrently.
func (s *MultiplexServer) Handle(path string, h MultiplexHandler) error {
	if path == "" || h == nil {
		return errors.New("rpc: path and handler required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routes[path] != nil {
		return errors.New("rpc: duplicate path")
	}
	s.routes[path] = h
	return nil
}

// BeginDrain permanently rejects new valid calls on all connections with
// -32002 by default. Heartbeats and request validation continue. Repeated
// calls return the same channel, closed when all previously admitted calls
// have finished writing their replies or abandoned them. This does not
// acknowledge delivery, wait for rejections, or close the listener.
//
// Wait with a deadline outside handlers, then cancel ServeTCP's context
// and wait for it to return. A handler must not wait for its own reply.
func (s *MultiplexServer) BeginDrain() <-chan struct{} {
	return s.drain.begin()
}

// ServeTCP owns ln and at most maxConns connections. Each permits maxInFlight
// handlers. Excess calls fail with -32000 by default so heartbeats still work.
// idle bounds each frame read and write. Disconnects cancel active calls.
// On shutdown ServeTCP waits for all handlers to return.
func (s *MultiplexServer) ServeTCP(ctx context.Context, ln net.Listener, maxConns, maxInFlight int, idle time.Duration) error {
	if maxInFlight < 1 {
		return errors.New("rpc: positive in-flight limit required")
	}
	return serveTCP(ctx, ln, maxConns, idle, func(parent context.Context, conn net.Conn) {
		s.serveConn(parent, conn, maxInFlight, idle)
	})
}

func (s *MultiplexServer) serveConn(parent context.Context, conn net.Conn, limit int, idle time.Duration) {
	ctx, cancel := context.WithCancel(parent)
	var calls sync.WaitGroup
	defer func() {
		cancel()
		conn.Close()
		calls.Wait()
	}()
	slots := make(chan struct{}, limit)
	var writing sync.Mutex
	write := func(channel uint32, data []byte, releaseSlot bool) {
		writing.Lock()
		defer writing.Unlock()
		// Release capacity before the peer can see the response. Holding the
		// write lock first keeps queued responses bounded by the same limit.
		if releaseSlot {
			<-slots
		}
		if ctx.Err() != nil {
			return
		}
		if conn.SetWriteDeadline(time.Now().Add(idle)) != nil || wire.WritePacket(conn, channel, data) != nil {
			// A partial frame makes the stream unusable. Wake the reader too.
			cancel()
			conn.Close()
		}
	}
	for ctx.Err() == nil {
		if conn.SetReadDeadline(time.Now().Add(idle)) != nil {
			return
		}
		channel, body, err := wire.ReadPacket(conn)
		if err != nil || ctx.Err() != nil {
			return
		}
		if channel == 0 {
			if string(body) != "ping" {
				return
			}
			write(0, []byte("pong"), false)
			continue
		}
		req, failure := decodeMultiplex(body, s.options)
		if failure == nil {
			failure = s.drain.admit(slots)
		}
		if failure != nil {
			write(channel, s.protocolFailure(req.ID, failure), false)
			continue
		}
		calls.Go(func() {
			defer s.drain.finish()
			write(channel, s.respondMultiplex(ctx, req), true)
		})
	}
}

// Hyperf decodes both JSON lists and objects into PHP arrays.
func phpArray(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) > 0 && (b[0] == '[' || b[0] == '{')
}

func decodeMultiplex(body []byte, opts MultiplexOptions) (req MultiplexRequest, failure *Error) {
	obj, err := Object(body)
	if err == nil && opts.AllowMissingID && obj["id"] == nil {
		obj["id"] = json.RawMessage("null")
	}
	if err != nil || (!validID(obj["id"]) && string(obj["id"]) != "null") || !phpDecodable(obj["id"]) {
		if len(body) <= MaxBytes && (!utf8.Valid(body) || !json.Valid(body)) {
			return req, &Error{Code: ParseError, Message: "Parse error"}
		}
		return req, &Error{Code: InvalidRequest, Message: "Invalid request"}
	}
	req.ID = obj["id"]
	if json.Unmarshal(obj["path"], &req.Path) != nil || req.Path == "" {
		return req, &Error{Code: InvalidRequest, Message: "Invalid request"}
	}
	if opts.AddLeadingSlash && req.Path[0] != '/' {
		req.Path = "/" + req.Path
	}
	req.Data, req.Extra, req.Context = obj["data"], obj["extra"], obj["context"]
	if opts.AllowNullContext && string(req.Context) == "null" {
		req.Context = json.RawMessage("[]")
	}
	if !phpArray(req.Data) ||
		req.Extra != nil && string(req.Extra) != "null" && !phpArray(req.Extra) ||
		req.Context != nil && !phpArray(req.Context) {
		return req, &Error{Code: InvalidParams, Message: "Invalid params"}
	}
	return req, nil
}

// Framework failures never inherit handler context or raw error details.
func (s *MultiplexServer) protocolFailure(id json.RawMessage, failure *Error) []byte {
	if mapped, ok := s.options.ProtocolErrors[failure.Code]; ok {
		// Even a validated mapping can exceed MaxBytes with a long ID.
		if b := (multiplexReply{ID: id, Failure: &mapped}).encode(); b != nil {
			return b
		}
	}
	return multiplexReply{ID: id, Failure: failure}.encode()
}

func (s *MultiplexServer) respondMultiplex(parent context.Context, req MultiplexRequest) []byte {
	s.mu.RLock()
	h := s.routes[req.Path]
	s.mu.RUnlock()
	if h == nil {
		return s.protocolFailure(req.ID, &Error{Code: MethodNotFound, Message: "Method not found"})
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	reply := multiplexReply{ID: bytes.Clone(req.ID)}
	body, err := invocation.Run(ctx, invocation.RPC, req.Path, func(ctx context.Context) ([]byte, error) {
		var public bool
		reply.Result, reply.Failure, public = invoke(ctx, func() (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			out, err := h(ctx, req)
			reply.Context = out.Context
			return out.Value, err
		})
		if reply.Failure != nil && !public {
			return s.protocolFailure(reply.ID, reply.Failure), nil
		}
		if b := reply.encode(); b != nil {
			return b, nil
		}
		return s.protocolFailure(reply.ID, &Error{Code: InternalError, Message: "Invalid response"}), nil
	})
	if err != nil {
		return s.protocolFailure(reply.ID, &Error{Code: InternalError, Message: "Internal error"})
	}
	return body
}

type multiplexReply struct {
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Failure *Error          `json:"error,omitempty"`
	Context json.RawMessage `json:"context"`
}

// encode returns nil when the complete frame payload is unsafe to send.
func (r multiplexReply) encode() []byte {
	if r.Failure != nil {
		// Do not mutate handler-owned errors, which may be shared across calls.
		failure := *r.Failure
		if failure.Code == 0 || failure.Message == "" || !utf8.ValidString(failure.Message) {
			return nil
		}
		if len(failure.Data) == 0 {
			failure.Data = json.RawMessage("[]")
		}
		r.Failure = &failure
	}
	if len(r.Context) == 0 {
		r.Context = json.RawMessage("[]")
	}
	if phpArray(r.Context) && (r.Failure == nil || phpArray(r.Failure.Data)) {
		if b, err := json.Marshal(r); err == nil && len(b) <= MaxBytes && phpDecodable(b) {
			return b
		}
	}
	return nil
}

// phpDecodable checks already valid Go JSON. Hyperf uses json_decode with
// depth 512 and rejects unpaired UTF-16 escapes preserved by RawMessage.
func phpDecodable(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	depth, quoted := 0, false
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"':
			quoted = !quoted
		case '\\':
			i++
			if b[i] != 'u' {
				continue
			}
			unit, _ := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
			i += 4
			if unit < 0xd800 || unit > 0xdfff {
				continue
			}
			if unit >= 0xdc00 || !bytes.HasPrefix(b[i+1:], []byte("\\u")) {
				return false
			}
			low, _ := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
			if low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		case '[', '{':
			if !quoted {
				depth++
				if depth >= 512 {
					return false
				}
			}
		case ']', '}':
			if !quoted {
				depth--
			}
		}
	}
	return true
}
