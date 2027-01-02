package clients

import (
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"github.com/redis/go-redis/v9"
)

var (
	_ = aop.Weave(
		(*redis.Client).Pipelined,
		aop.WithRequireContext(), aop.WithRequireError(),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave(
		aop.Match("cmdable.MGet", "cmdable.Get").In("github.com/redis/go-redis/v9"),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave(
		aop.Match("cmdable.Get").In("github.com/redis/go-redis/v9"),
		aop.WithAspect(aop.Func(probe.RewriteGet[*redis.StringCmd])),
	)
)
