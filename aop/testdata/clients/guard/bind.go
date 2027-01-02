package guard

import (
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/nats-io/nats.go"
)

var _ = aop.Require(aop.Weave(nats.Header.Get, aop.WithAspect(aop.Func(probe.ReadHeader))))
