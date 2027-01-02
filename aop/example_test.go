package aop_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyperf/hf/aop"
	"github.com/hyperf/hf/aop/aoptest"
)

type TrimKey struct{}

func (TrimKey) Process(_ context.Context, p aop.Point) error {
	aop.SetArg(p, "key", strings.TrimSpace(aop.Arg[string](p, "key")))
	return p.Proceed()
}

func tagResult(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if val, ok := aop.Result[string](p); ok {
		aop.SetValue(p, p.Meta().Method+":"+val)
	}
	return nil
}

type CacheTag struct{ TTL int }

type CacheAspect struct{}

func (CacheAspect) Process(_ context.Context, p aop.Point) error {
	tag, _ := aop.Annotation[CacheTag](p)
	if err := p.Proceed(); err != nil {
		return err
	}
	if val, ok := aop.Result[string](p); ok {
		aop.SetValue(p, fmt.Sprintf("%s (ttl=%d)", val, tag.TTL))
	}
	return nil
}

func ExampleAspect() {
	key := "  user:42  "
	var out string
	err := aoptest.Run(context.Background(), TrimKey{},
		aoptest.WithArg("key", &key),
		aoptest.WithResult(0, &out),
		aoptest.WithProceed(func(context.Context) error {
			out = "loaded:" + key
			return nil
		}),
	)
	fmt.Println(out, err)
	// Output: loaded:user:42 <nil>
}

func ExampleFunc() {
	var out string
	err := aoptest.Run(context.Background(), aop.Func(tagResult),
		aoptest.WithMeta(aop.Meta{Method: "Load", HasContext: true, HasError: true}),
		aoptest.WithResult(0, &out),
		aoptest.WithProceed(func(context.Context) error {
			out = "ok"
			return nil
		}),
	)
	fmt.Println(out, err)
	// Output: Load:ok <nil>
}

func ExampleAnnotation() {
	var out string
	err := aoptest.Run(context.Background(), CacheAspect{},
		aoptest.WithAnnotation(CacheTag{TTL: 60}),
		aoptest.WithResult(0, &out),
		aoptest.WithProceed(func(context.Context) error {
			out = "profile"
			return nil
		}),
	)
	fmt.Println(out, err)
	// Output: profile (ttl=60) <nil>
}
