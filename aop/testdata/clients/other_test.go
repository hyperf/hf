package clients_test

import (
	"testing"
	"time"

	"example.org/aopclients/probe"
	"github.com/gorilla/websocket"
	"github.com/hyperf/hf/aop"
	"github.com/robfig/cron/v3"
)

var (
	_ = aop.Weave(websocket.NewPreparedMessage, aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*websocket.Conn).WriteMessage, aop.WithAspect(aop.Func(probe.Trace)))
)

func TestWebSocket(t *testing.T) {
	expectCalls(t, "NewPreparedMessage", "WriteMessage", "NewPreparedMessage", "WriteMessage")
	if msg, err := websocket.NewPreparedMessage(websocket.TextMessage, []byte("hello")); err != nil || msg == nil {
		t.Fatal(msg, err)
	}
	if msg, err := websocket.NewPreparedMessage(42, nil); err == nil || msg != nil {
		t.Fatalf("invalid message type: %v, %v", msg, err)
	}
}

var _ = aop.Weave(
	aop.Match("ParseStandard", "Parser.*", "parseDescriptor").Exclude("Parser.Parse").In("github.com/robfig/cron/v3"),
	aop.WithAspect(aop.Func(probe.Trace)),
)

func TestCron(t *testing.T) {
	expectCalls(t, "ParseStandard", "parseDescriptor", "ParseStandard", "parseDescriptor")
	schedule, err := cron.ParseStandard("@every 5s")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(0, 0).UTC()
	if next := schedule.Next(now); !next.Equal(now.Add(5 * time.Second)) {
		t.Fatalf("next = %v", next)
	}
	if _, err := cron.ParseStandard("@invalid"); err == nil {
		t.Fatal("accepted invalid descriptor")
	}
}
