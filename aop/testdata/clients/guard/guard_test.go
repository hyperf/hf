package guard

import (
	"testing"

	"github.com/nats-io/nats.go"
)

func TestRequire(t *testing.T) {
	h := nats.Header{"private": {"secret"}}
	if got := h.Get("private"); got != "redacted" {
		t.Fatalf("required rule failed: got %q", got)
	}
}
