package counter

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestLocal(t *testing.T) {
	var c Local
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				c.Add(t.Context(), 1)
			}
		})
	}
	wg.Wait()
	if n, e := c.Load(t.Context()); e != nil || n != 2000 {
		t.Fatal(n, e)
	}
}
func TestShared(t *testing.T) {
	if os.Getenv("M4B_LIVE") != "1" {
		t.Skip("Redis required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:16379", MaxRetries: -1})
	defer client.Close()
	if k := os.Getenv("HF_TEST_COUNTER"); k != "" {
		c, e := NewShared(client, k)
		if e != nil {
			t.Fatal(e)
		}
		for range 500 {
			if _, err := c.Add(ctx, 1); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	key := fmt.Sprint("hf:counter:test:", time.Now().UnixNano())
	defer client.Del(context.Background(), key)
	c, _ := NewShared(client, key)
	if n, e := c.Load(ctx); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestShared$")
			cmd.Env = append(os.Environ(), "HF_TEST_COUNTER="+key)
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Errorf("child %v %s", e, b)
			}
		})
	}
	wg.Wait()
	if n, e := c.Load(ctx); e != nil || n != 2000 {
		t.Fatal(n, e)
	}
	t.Log("4 child processes x 500 increments -> 2000")
}

type capture struct {
	redis.Cmdable
	key string
}

func (c *capture) IncrBy(_ context.Context, key string, n int64) *redis.IntCmd {
	c.key = key
	return redis.NewIntResult(n, nil)
}

func TestSharedBorrowsClient(t *testing.T) {
	client := new(capture)
	c, err := NewShared(client, "inventory")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.Add(t.Context(), -3); err != nil || client.key != "inventory" || n != -3 {
		t.Fatal(client.key, n, err)
	}
	if _, err := NewShared(client, ""); err == nil {
		t.Fatal("accepted empty key")
	}
}
