package clients_test

import (
	"slices"
	"strings"
	"testing"

	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/nats-io/nats.go"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/twmb/franz-go/pkg/kgo"
)

type record = kgo.Record

var (
	_ = aop.Weave(kgo.KeyStringRecord, aop.WithAspect(aop.Func(probe.Trace), aop.Func(probe.ReplaceValue)))
	_ = aop.Weave((*record).AppendFormat, aop.WithRequireError(), aop.WithAspect(aop.Func(probe.Trace)))
)

func TestFranzGo(t *testing.T) {
	expectCalls(t, "KeyStringRecord", "AppendFormat", "AppendFormat")
	r := kgo.KeyStringRecord("order", "draft")
	want := "order=draft"
	if *mode == "woven" {
		want = "order=published"
	}
	if b, err := r.AppendFormat(nil, "%k=%v"); err != nil || string(b) != want {
		t.Fatalf("record = %q, %v, want %q", b, err, want)
	}
	if b, err := r.AppendFormat([]byte("prefix"), "%?"); err == nil || string(b) != "prefix" {
		t.Fatalf("invalid format = %q, %v", b, err)
	}
}

const natsPath = "github.com/nats-io/" + "nats.go"

var (
	_ = aop.Weave(
		aop.Match("Header.*").In(natsPath).Exclude("Header.Get", "Header.Values", "Header.Del"),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave[func(nats.Header, string) string](nats.Header.Get, aop.WithAspect(aop.Func(probe.ReadHeader)))
)

func TestNATS(t *testing.T) {
	expectCalls(t, "Set", "Add", "Set")
	h := nats.NewMsg("orders").Header
	h.Set("state", "draft")
	h.Add("state", "pending")
	h.Set("private", "secret")
	wantState, wantPrivate := "draft", "secret"
	if *mode == "woven" {
		wantState, wantPrivate = "published", "redacted"
	}
	var state, private string
	allocs := testing.AllocsPerRun(1000, func() {
		state, private = h.Get("state"), h.Get("private")
	})
	if state != wantState || private != wantPrivate || allocs != 0 {
		t.Fatalf("reads = %q, %q, %g allocs, want %q, %q, 0 allocs", state, private, allocs, wantState, wantPrivate)
	}
	t.Logf("%s Header.Get result rewrite and short circuit: %g allocs per pair", *mode, allocs)
	if got := h.Values("state"); !slices.Equal(got, []string{"draft", "pending"}) {
		t.Fatalf("stored values changed: %v", got)
	}
	h.Del("state")
	if got := h.Get("state"); got != "" {
		t.Fatalf("deleted header = %q", got)
	}
}

var (
	_ = aop.Weave(amqp.Table.Validate, aop.WithAspect(probe.CheckTable[amqp.Table]{}))
	_ = aop.Weave(aop.Match("validateField").In("github.com/rabbitmq/amqp091-go"), aop.WithAspect(aop.Func(probe.Trace)))
)

func TestAMQP(t *testing.T) {
	// The table and its single field are both validated unless the aspect vetoes it.
	expectCalls(t, "Validate", "validateField", "validateField", "Validate", "validateField", "validateField", "Validate")
	if err := (amqp.Table{"id": int32(7)}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (amqp.Table{"bad": struct{}{}}).Validate(); err == nil || !strings.Contains(err.Error(), `table field "bad"`) {
		t.Fatalf("invalid table: %v", err)
	}
	var want error
	if *mode == "woven" {
		want = probe.ErrBlocked
	}
	if err := (amqp.Table{"blocked": true}).Validate(); err != want {
		t.Fatalf("blocked table: %v, want %v", err, want)
	}
}
