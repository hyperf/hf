package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperf/hf/data"
	hfgrpc "github.com/hyperf/hf/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	firstOrder   = "9007199254741313"
	secondOrder  = "9007199254741314"
	missingOrder = "9007199254741315"
)

func orderFixture(id string) *data.Record {
	note := "双向流"
	r := &data.Record{ID: id, Tenant: "grpc", Amount: "1234567890123456.7890", PlacedAt: "2024-02-29 23:59:59.123456", Version: 1, Payload: json.RawMessage(`{"ref":9007199254741319}`)}
	if id == firstOrder {
		r.Note = &note
	}
	return r
}

func grpcOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkReply(t *testing.T, msg *structpb.Struct, id string) {
	t.Helper()
	fields := msg.AsMap()
	payload, ok := fields["payload_json"].(string)
	_, hasNote := fields["note"]
	delete(fields, "payload_json")
	fields["payload"] = json.RawMessage(payload)
	raw, err := json.Marshal(fields)
	grpcOK(t, err)
	var row data.Record
	grpcOK(t, json.Unmarshal(raw, &row))
	if !ok || !hasNote || len(fields) != 7 || !orderFixture(id).Same(row) {
		t.Fatalf("order lost precision or shape: %s", raw)
	}
}

func checkCheckout(t *testing.T, host string) {
	t.Helper()
	c, err := hfgrpc.NewClient("passthrough:///"+host, hfgrpc.ClientConfig{Credentials: insecure.NewCredentials()}, grpc.WithChainStreamInterceptor(hfgrpc.StreamClient))
	grpcOK(t, err)
	defer c.Close()
	ctx, cancel := context.WithTimeout(hfgrpc.WithRequestID(t.Context(), "checkout-13"), 8*time.Second)
	defer cancel()
	find := func(id string, want codes.Code) {
		t.Helper()
		var header metadata.MD
		out := new(structpb.Struct)
		err := c.Invoke(ctx, "/grpc.Checkout/Find", wrapperspb.String(id), out, grpc.Header(&header))
		if status.Code(err) != want || !slices.Equal(header.Get("x-request-id"), []string{"checkout-13"}) {
			t.Fatal(id, header, err)
		}
		if want == codes.OK {
			checkReply(t, out, id)
		}
	}
	find(firstOrder, codes.OK)
	find("01", codes.InvalidArgument)
	find(missingOrder, codes.NotFound)
	open := func(ctx context.Context) *grpc.GenericClientStream[wrapperspb.StringValue, structpb.Struct] {
		t.Helper()
		stream, err := c.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/grpc.Checkout/Exchange")
		grpcOK(t, err)
		return &grpc.GenericClientStream[wrapperspb.StringValue, structpb.Struct]{ClientStream: stream}
	}
	stream := open(ctx)
	for _, id := range []string{firstOrder, secondOrder, firstOrder} {
		grpcOK(t, stream.Send(wrapperspb.String(id)))
		row, err := stream.Recv()
		grpcOK(t, err)
		checkReply(t, row, id)
	}
	header, err := stream.Header()
	grpcOK(t, err)
	if !slices.Equal(header.Get("x-request-id"), []string{"checkout-13"}) {
		t.Fatal(header)
	}
	grpcOK(t, stream.CloseSend())
	if _, err = stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatal("expected EOF", err)
	}
	other, stop := context.WithCancel(ctx)
	defer stop()
	idle := open(other)
	grpcOK(t, idle.Send(wrapperspb.String(firstOrder)))
	_, err = idle.Recv()
	grpcOK(t, err)
	stop()
	if _, err = idle.Recv(); status.Code(err) != codes.Canceled {
		t.Fatal(err)
	}
	invalid := open(ctx)
	grpcOK(t, invalid.Send(wrapperspb.String(missingOrder)))
	if _, err = invalid.Recv(); status.Code(err) != codes.NotFound {
		t.Fatal(err)
	}
	find(secondOrder, codes.OK)
	t.Log("Checkout: Find status 0/3/5, Exchange 3 ordered replies, BIGINT/DECIMAL/nested JSON exact, EOF, cancellation isolated, connection reused")
	if php := os.Getenv("M13_CHECKOUT_PHP"); php != "" {
		cmd := exec.CommandContext(ctx, php, "../../grpc/testdata/checkout.php", host, firstOrder, secondOrder)
		cmd.Stderr = os.Stderr
		raw, err := cmd.Output()
		grpcOK(t, err)
		want := `[[0,"php-orders","9007199254741313","1234567890123456.7890"],[3,"php-orders",null,null],[5,"php-orders",null,null],["9007199254741313","9007199254741314","9007199254741313"]]`
		if strings.TrimSpace(string(raw)) != want {
			t.Fatalf("PHP response %s", raw)
		}
		t.Logf("Hyperf BaseClient -> Checkout: unary status, request ID, exact amount and bidirectional IDs %s", strings.TrimSpace(string(raw)))
	}
}

func TestM13Checkout(t *testing.T) {
	if _, err := GRPC(t.Context(), []string{"0.0.0.0:0"}, nil); err == nil {
		t.Fatal("non-local plaintext listener accepted")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	grpcOK(t, err)
	s, err := hfgrpc.NewServer(hfgrpc.ServerConfig{Plaintext: true}, grpc.ChainStreamInterceptor(hfgrpc.StreamServer(30*time.Second)))
	grpcOK(t, err)
	registerCheckout(s, func(ctx context.Context, id string) (*data.Record, error) {
		if id == missingOrder {
			return nil, nil
		}
		return orderFixture(id), nil
	})
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- hfgrpc.Serve(ctx, s, ln, time.Second) }()
	defer func() { stop(); grpcOK(t, <-done) }()
	checkCheckout(t, ln.Addr().String())
}

func TestLiveCheckoutGRPC(t *testing.T) {
	bin := os.Getenv("M13_GRPC_SHOP")
	if bin == "" {
		t.Skip("use .github/checks/services/services-grpc.sh with isolated MySQL and Redis")
	}
	httpHost, stopHTTP := shopListener(t, bin, "serve")
	c := http.Client{Timeout: 5 * time.Second}
	defer c.CloseIdleConnections()
	for _, id := range []string{firstOrder, secondOrder} {
		order, err := json.Marshal(orderFixture(id))
		grpcOK(t, err)
		res, err := c.Post("http://"+httpHost+"/orders", "application/json", bytes.NewReader(order))
		grpcOK(t, err)
		var result Result
		err = json.NewDecoder(res.Body).Decode(&result)
		res.Body.Close()
		grpcOK(t, err)
		if result.ID != id || !(res.StatusCode == 201 && result.State == "committed" || res.StatusCode == 200 && result.State == "replayed") {
			t.Fatal(res.StatusCode, result)
		}
	}
	stopHTTP()
	host, stop := shopListener(t, bin, "grpc")
	checkCheckout(t, host)
	stop()
	t.Log("shop: HTTP order writes read by standalone gRPC through shared SQL repository, SIGTERM clean")
}
