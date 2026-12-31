package checkout

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/hyperf/hf/data"
	hfgrpc "github.com/hyperf/hf/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Contract: grpc/testdata/checkout.proto. Both methods use the same
// identifier validation and SQL reader as POST /rpc's /order/find.
type orderLookup func(context.Context, string) (*data.Record, error)

func (lookup orderLookup) find(ctx context.Context, req *wrapperspb.StringValue) (*structpb.Struct, error) {
	id, err := validateOrderID(req.GetValue())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid order id")
	}
	row, err := lookup(ctx, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	// Struct numeric fields are doubles. Keep the JSON document as text
	// so nested business identifiers survive a round trip.
	var out structpb.Struct
	err = hfgrpc.MapResource(map[string]any{
		"id": row.ID, "tenant": row.Tenant, "note": row.Note, "amount": row.Amount,
		"placed_at": row.PlacedAt, "payload_json": string(row.Payload), "version": row.Version,
	}, &out)
	return &out, err
}

func (lookup orderLookup) exchange(stream grpc.BidiStreamingServer[wrapperspb.StringValue, structpb.Struct]) error {
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		out, err := lookup.find(stream.Context(), req)
		if err != nil {
			return err
		}
		if err := stream.Send(out); err != nil {
			return err
		}
	}
}

type checkoutRPC interface {
	find(context.Context, *wrapperspb.StringValue) (*structpb.Struct, error)
	exchange(grpc.BidiStreamingServer[wrapperspb.StringValue, structpb.Struct]) error
}

func registerCheckout(s *grpc.Server, lookup orderLookup) {
	s.RegisterService(&grpc.ServiceDesc{
		ServiceName: "grpc.Checkout",
		HandlerType: (*checkoutRPC)(nil),
		Methods: []grpc.MethodDesc{{MethodName: "Find", Handler: func(srv any, ctx context.Context, decode func(any) error, intercept grpc.UnaryServerInterceptor) (any, error) {
			req := new(wrapperspb.StringValue)
			if err := decode(req); err != nil {
				return nil, err
			}
			fn := srv.(checkoutRPC).find
			if intercept == nil {
				return fn(ctx, req)
			}
			return intercept(ctx, req, &grpc.UnaryServerInfo{Server: srv, FullMethod: "/grpc.Checkout/Find"}, func(ctx context.Context, raw any) (any, error) {
				return fn(ctx, raw.(*wrapperspb.StringValue))
			})
		}}},
		Streams: []grpc.StreamDesc{{StreamName: "Exchange", ServerStreams: true, ClientStreams: true, Handler: func(srv any, stream grpc.ServerStream) error {
			return srv.(checkoutRPC).exchange(&grpc.GenericServerStream[wrapperspb.StringValue, structpb.Struct]{ServerStream: stream})
		}}},
	}, lookup)
}

//hyperf:command grpc
func GRPC(ctx context.Context, args []string, db *sql.DB) (string, error) {
	if len(args) != 1 || !strings.HasPrefix(args[0], "127.0.0.1:") {
		return "", errors.New("usage: shop grpc 127.0.0.1:PORT")
	}
	server, err := hfgrpc.NewServer(hfgrpc.ServerConfig{Plaintext: true}, grpc.ChainStreamInterceptor(hfgrpc.StreamServer(30*time.Second)), grpc.MaxConcurrentStreams(32))
	if err != nil {
		return "", err
	}
	registerCheckout(server, func(ctx context.Context, id string) (*data.Record, error) {
		return data.Read(ctx, db, id)
	})
	ln, err := net.Listen("tcp4", args[0])
	if err != nil {
		return "", err
	}
	fmt.Println("LISTEN", ln.Addr())
	return "stopped", hfgrpc.Serve(ctx, server, ln, 2*time.Second)
}
