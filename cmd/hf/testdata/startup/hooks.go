package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/hyperf/hf/kernel"
)

type First struct{}
type Second struct{}

//hyperf:provide
func OpenFirst() (*First, func() error, error) {
	fmt.Println("open1")
	return new(First), func() error { fmt.Println("close1"); return nil }, nil
}

//hyperf:provide
func OpenSecond(lc *kernel.Lifecycle, _ *First) (*Second, func() error, error) {
	fmt.Println("open2")
	mode := os.Getenv("SIGNAL_AT")
	for _, name := range []string{"1", "2", "3"} {
		err := lc.Append(kernel.Hook{
			Name: name,
			Start: func(ctx context.Context) error {
				fmt.Println("start" + name)
				if name == "2" {
					switch mode {
					case "fail":
						return errors.New("failed")
					case "start", "timeout", "twice", "stuck":
						// The legacy entry uses context.Background. Keep a timer
						// past the parent's 15s deadline so the runtime cannot
						// report a deadlock before the parent sends SIGTERM.
						select {
						case <-ctx.Done():
						case <-time.After(30 * time.Second):
							return errors.New("timed out waiting for shutdown")
						}
						fmt.Println("canceled")
						if mode == "twice" || mode == "stuck" {
							select {}
						}
						return ctx.Err()
					}
				}
				return nil
			},
			Stop: func(ctx context.Context) error {
				fmt.Println("stop" + name)
				if name == "2" && mode == "timeout" {
					<-ctx.Done()
					fmt.Println("expired")
					return ctx.Err()
				}
				if name == "3" && mode == "running" {
					select {}
				}
				return nil
			},
		})
		if err != nil {
			return nil, nil, err
		}
	}
	return new(Second), func() error { fmt.Println("close2"); return nil }, nil
}
