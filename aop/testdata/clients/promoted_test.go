//go:build promoted

package clients_test

import (
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/redis/go-redis/v9"
)

// Get is promoted from cmdable. The working binding is in redis.go.
var _ = aop.Weave((*redis.Client).Get, aop.WithAspect(aop.Func(probe.Trace)))
