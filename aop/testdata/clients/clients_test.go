package clients_test

import (
	"context"
	"errors"
	"flag"
	"net"
	"slices"
	"testing"
	"time"

	"example.org/aopclients/probe"
	"github.com/alicebob/miniredis/v2"
	"github.com/hyperf/hf/aop"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	pb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

var mode = flag.String("mode", "", "expected client build (native or woven)")

var (
	_ = aop.Weave(
		aop.Match("DB.Where", "DB.Find", "DB.Exec", "DB.Transaction").In("gorm.io/gorm"),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave(
		(*grpc.ClientConn).Invoke,
		aop.WithRequireContext(), aop.WithRequireError(),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
	_ = aop.Weave(
		(*grpc.ClientConn).NewStream,
		aop.WithRequireContext(), aop.WithRequireError(),
		aop.WithAspect(aop.Func(probe.Trace)),
	)
)

func expectCalls(t *testing.T, want ...string) {
	t.Helper()
	switch *mode {
	case "native":
		want = nil
	case "woven":
	default:
		t.Fatalf("expected -mode=native or -mode=woven, got %q", *mode)
	}
	t.Cleanup(func() {
		t.Logf("%s advice calls: %v", *mode, probe.Calls)
		if !slices.Equal(probe.Calls, want) {
			t.Errorf("advice calls %v, want %v", probe.Calls, want)
		}
		probe.Calls = nil
		probe.LastGetValue = ""
	})
}

func TestRedis(t *testing.T) {
	expectCalls(t, "Pipelined", "Get", "MGet", "Get", "Get")
	server := miniredis.NewMiniRedis()
	defer server.Close()
	client := redis.NewClient(&redis.Options{
		Dialer: func(context.Context, string, string) (net.Conn, error) { return server.Dial() },
	})
	defer client.Close()
	ctx := t.Context()
	var get *redis.StringCmd
	_, err := client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Set(ctx, "key", "value", 0)
		get = pipe.Get(ctx, "key")
		return nil
	})
	if err != nil || get == nil || get.Val() != "value" {
		t.Fatal(get, err)
	}
	values, err := client.MGet(ctx, "key", "missing").Result()
	if err != nil || !slices.Equal(values, []any{"value", nil}) {
		t.Fatal(values, err)
	}
	// This promoted method expression calls the bound cmdable.Get declaration.
	aliasVal, err := (*redis.Client).Get(client, ctx, "alias").Result()
	switch *mode {
	case "native":
		if err != redis.Nil || aliasVal != "" || probe.LastGetValue != "" {
			t.Fatalf("native alias get: val=%q err=%v probe=%q", aliasVal, err, probe.LastGetValue)
		}
	case "woven":
		if err != nil || aliasVal != "value" || probe.LastGetValue != "value" {
			t.Fatalf("woven alias get: val=%q err=%v probe=%q", aliasVal, err, probe.LastGetValue)
		}
	}
	if err := client.Get(ctx, "missing").Err(); err != redis.Nil {
		t.Fatalf("missing key: %v", err)
	}
}

func TestGORM(t *testing.T) {
	expectCalls(t, "Exec", "Exec", "Transaction", "Exec", "Where", "Find")
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1) // Each SQLite :memory: connection owns its database.
	if err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO items VALUES (?, ?)", 1, "original").Error; err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		update := tx.Exec("UPDATE items SET name = ?", "temporary")
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errors.New("expected to update one row before rollback")
		}
		return rollback
	})
	if err != rollback {
		t.Fatal(err)
	}
	var names []string
	err = db.Table("items").Select("name").Where("id = ?", 1).Find(&names, "name <> ?", "").Error
	if err != nil || !slices.Equal(names, []string{"original"}) {
		t.Fatal(names, err)
	}
}

func TestGRPC(t *testing.T) {
	expectCalls(t, "Invoke", "Invoke", "NewStream")
	listener := bufconn.Listen(1 << 20)
	defer listener.Close()
	server := grpc.NewServer()
	pb.RegisterHealthServer(server, health.NewServer())
	go server.Serve(listener)
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///health",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := pb.NewHealthClient(conn)
	req := &pb.HealthCheckRequest{}
	reply, err := client.Check(ctx, req)
	if err != nil || reply.GetStatus() != pb.HealthCheckResponse_SERVING {
		t.Fatal(reply, err)
	}
	if _, err := client.Check(ctx, req, grpc.MaxCallRecvMsgSize(1)); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("receive limit ignored: %v", err)
	}
	stream, err := client.Watch(ctx, req, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	reply, err = stream.Recv()
	if err != nil || reply.GetStatus() != pb.HealthCheckResponse_SERVING {
		t.Fatal(reply, err)
	}
	cancel()
	if _, err := stream.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("stream cancellation: %v", err)
	}
}
