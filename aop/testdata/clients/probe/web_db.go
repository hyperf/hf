package probe

import (
	"context"

	"example.org/aopclients/model"
	"github.com/hyperf/hf/aop"
)

func BumpStatus(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	if aop.Arg[int](p, "code") == 200 {
		aop.SetArg(p, "code", 201)
	}
	return p.Proceed()
}

func RewriteURL(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	url := aop.Arg[string](p, "url")
	aop.SetArg(p, "url", url+"?woven=1")
	return p.Proceed()
}

func RewriteItem(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	if err := p.Proceed(); err != nil {
		return err
	}
	if item, ok := aop.Result[*model.Item](p); ok && item != nil {
		item.Name = "woven:" + item.Name
	}
	return nil
}
