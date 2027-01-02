package probe

import (
	"context"
	"errors"

	"github.com/hyperf/hf/aop"
)

func ReplaceValue(_ context.Context, p aop.Point) error {
	if aop.Arg[string](p, "value") == "draft" {
		aop.SetArg(p, "value", "published")
	}
	return p.Proceed()
}

// Keep the measured read path free of trace recording.
func ReadHeader(_ context.Context, p aop.Point) error {
	if aop.Arg[string](p, "key") == "private" {
		aop.SetValue(p, "redacted")
		return nil
	}
	if err := p.Proceed(); err != nil {
		return err
	}
	if value, ok := aop.Result[string](p); ok && value == "draft" {
		aop.SetResult(p, 0, "published")
	}
	return nil
}

var ErrBlocked = errors.New("blocked table")

type CheckTable[T ~map[string]any] struct{ aop.RequireError }

func (CheckTable[T]) Process(_ context.Context, p aop.Point) error {
	Calls = append(Calls, p.Meta().Method)
	if aop.Receiver[T](p)["blocked"] == true {
		return ErrBlocked
	}
	return p.Proceed()
}
