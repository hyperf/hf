package aoptest_test

import (
	"context"
	"fmt"

	"github.com/hyperf/hf/aop"
	"github.com/hyperf/hf/aop/aoptest"
)

func uppercase(_ context.Context, p aop.Point) error {
	if err := p.Proceed(); err != nil {
		return err
	}
	if v, ok := aop.Result[string](p); ok {
		aop.SetValue(p, "["+v+"]")
	}
	return nil
}

func ExampleRun() {
	name := "hf"
	var reply string
	err := aoptest.Run(context.Background(), aop.Func(uppercase),
		aoptest.WithMeta(aop.Meta{Method: "Greet", HasContext: true, HasError: true}),
		aoptest.WithArg("name", &name),
		aoptest.WithResult(0, &reply),
		aoptest.WithProceed(func(context.Context) error {
			reply = "hello " + name
			return nil
		}),
	)
	fmt.Println(reply, err)
	// Output: [hello hf] <nil>
}
