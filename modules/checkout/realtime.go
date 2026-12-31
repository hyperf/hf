package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hyperf/hf/httpserver"
	"github.com/hyperf/hf/socketio"
	ws "github.com/hyperf/hf/websocket"
)

// Realtime uses the same tenant-bound lookup as GraphQL. Upgrade routes need
// the original ResponseWriter and cannot run through buffered middleware.
//
//hyperf:command realtime
func Realtime(ctx context.Context, args []string, p *Portal) (string, error) {
	if len(args) != 1 || !strings.HasPrefix(args[0], "127.0.0.1:") || p.tenant == "" {
		return "", errors.New("set HF_PORTAL_TENANT and use shop realtime 127.0.0.1:PORT")
	}
	ln, err := net.Listen("tcp4", args[0])
	if err != nil {
		return "", err
	}
	fmt.Println("LISTEN", ln.Addr())
	return "stopped", serveOrders(ctx, ln, p)
}

func serveOrders(ctx context.Context, ln net.Listener, p *Portal) error {
	lookup := func(raw []byte) (any, error) {
		var id string
		if json.Unmarshal(raw, &id) != nil || !canonicalID(id) {
			return nil, errors.New("expected order ID as a JSON string")
		}
		timeout, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		rows, err := p.load(timeout, []string{id})
		if err != nil {
			return nil, err
		}
		return rows[id], nil
	}
	opts := ws.Options{MaxBytes: 4096, WriteTimeout: time.Second}
	stream := ws.NewServer(opts, func(_ *http.Request, c *ws.Conn) error {
		for {
			m, err := c.Read()
			if err != nil {
				return err
			}
			row, err := lookup(m.Data)
			if err != nil {
				return err
			}
			b, err := json.Marshal(row)
			if err != nil {
				return err
			}
			if err = c.Write(ws.Message{Data: b}); err != nil {
				return err
			}
		}
	})
	rooms := socketio.New(opts, map[string]socketio.Handler{"/orders": func(_ *socketio.Socket, event string, args []json.RawMessage) (any, error) {
		if event != "find" || len(args) != 1 {
			return nil, socketio.ErrPacket
		}
		return lookup(args[0])
	}})
	mux := http.NewServeMux()
	mux.Handle("/ws", stream)
	mux.Handle("/socket.io/", rooms)
	return httpserver.Serve(ctx, ln, upgradeRoutes{mux, stream, rooms}, nil, 3*time.Second)
}

type upgradeRoutes struct {
	*http.ServeMux
	stream *ws.Server
	rooms  *socketio.Server
}

func (u upgradeRoutes) Drain(ctx context.Context) error {
	return errors.Join(u.stream.Shutdown(ctx), u.rooms.Shutdown(ctx))
}
