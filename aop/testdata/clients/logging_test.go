package clients_test

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"
	"time"

	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/rs/zerolog"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var (
	_ = aop.Weave((*zap.Logger).Info,
		aop.WithAspect(aop.Func(probe.RecordFields[zap.Field])),
		aop.WithAnnotation(probe.Prefix{Text: "audit/"}),
	)
	_ = aop.Weave(zap.Stringers[time.Duration], aop.WithAspect(aop.Func(probe.TraceField)))
)

func TestZap(t *testing.T) {
	expectCalls(t, "Stringers/delays", "prefix", "Info")
	core, logs := observer.New(zap.InfoLevel)
	logger := zap.New(core)
	durations := zap.Stringers("delays", []time.Duration{time.Second})
	times := zap.Stringers("timestamps", []time.Time{time.Unix(0, 0)})
	logger.Info("sent", durations, times)
	wantMessage, wantFields := "sent", 2
	if *mode == "woven" {
		wantMessage, wantFields = "audit/sent", 1
	}
	entries := logs.All()
	if len(entries) != 1 || entries[0].Message != wantMessage || len(entries[0].Context) != wantFields ||
		entries[0].Context[0].Key != "delays" {
		t.Fatalf("unexpected log entries: %+v", entries)
	}
}

var _ = aop.Weave(
	aop.Match("Event.msg").In("github.com/rs/zerolog"),
	aop.WithAnnotation(func(m aop.Meta) probe.Prefix { return probe.Prefix{Text: m.Method + "/"} }),
)

func TestZerolog(t *testing.T) {
	expectCalls(t, "prefix", "prefix")
	var buf bytes.Buffer
	logger := zerolog.New(&buf)
	logger.Info().Int("id", 1).Msg("sent")
	logger.Info().Int("id", 2).Msgf("sent-%d", 2)
	decoder := json.NewDecoder(&buf)
	for i, want := range []string{"sent", "sent-2"} {
		var entry struct {
			ID      int
			Message string
		}
		if *mode == "woven" {
			want = "msg/" + want
		}
		if err := decoder.Decode(&entry); err != nil || entry.ID != i+1 || entry.Message != want {
			t.Fatalf("entry %d = %+v, %v, want %q", i, entry, err, want)
		}
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("unexpected trailing log data: %v", err)
	}
}
