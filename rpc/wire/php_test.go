package wire

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"
)

// TestHyperfMultiplex exercises the PHP codecs with the scripted peer in php/m5.php.
// TestHyperfMultiplexServer covers upstream TcpServer dispatch.
func TestHyperfMultiplex(t *testing.T) {
	addr := os.Getenv("M5_MULTIPLEX_ADDR")
	if addr == "" {
		t.Skip("real PHP fixture only")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var dial net.Dialer
	c, e := dial.DialContext(ctx, "tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	m, _ := NewMux(c, 2)
	defer m.Close()
	if e = m.Ping(ctx); e != nil {
		t.Fatal(e)
	}
	done := make(chan bool, 2)
	for _, id := range []string{"9007199254740993", "404"} {
		go func() {
			b, _ := json.Marshal(map[string]any{"id": "msg-" + id, "path": "/order/find", "data": map[string]string{"id": id}, "extra": map[string]int{"version": 1}, "context": map[string]string{"key": id}})
			reply, e := m.Call(ctx, b)
			var r struct {
				ID      string
				Result  struct{ ID string }
				Context struct{ Key string }
				Error   struct {
					Code int
					Data struct{ Reason string }
				}
			}
			ok := e == nil && json.Unmarshal(reply, &r) == nil && r.ID == "msg-"+id && r.Context.Key == id
			if id == "404" {
				ok = ok && r.Error.Code == 404 && r.Error.Data.Reason == "absent"
			} else {
				ok = ok && r.Result.ID == id
			}
			done <- ok
		}()
	}
	for range 2 {
		if !<-done {
			t.Fatal("lost channel, context, result or error")
		}
	}
	t.Log("Hyperf multiplex PHP codec fixture: ping/pong, extra, 2 reversed replies, error.data and context matched")
}
