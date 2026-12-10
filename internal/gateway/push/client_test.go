package push

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/poiuyttq/tripgo/internal/generated/push/v1"
)

func TestRequestPositionSendsContractAndTraceContext(t *testing.T) {
	server := &pushServiceStub{response: &pushv1.SendPushResponse{MessageId: "accepted"}}
	target, stopServer := startPushServer(t, server)
	defer stopServer()

	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
	})
	parentCtx, parentSpan := provider.Tracer("test").Start(context.Background(), "parent")
	parentSpanContext := trace.SpanContextFromContext(parentCtx)
	observer := &rpcObserverStub{}
	client, err := NewClient(target, time.Second, provider.Tracer("client"), observer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
	})

	if err := client.RequestPosition(parentCtx, "driver-123", "trip-456"); err != nil {
		t.Fatalf("RequestPosition() error = %v", err)
	}
	parentSpan.End()

	if got := server.request.GetRequestId(); got == "" {
		t.Error("request ID is empty")
	}
	if got := server.request.GetRecipientId(); got != "driver-123" {
		t.Errorf("recipient ID = %q, want driver-123", got)
	}
	if got := server.request.GetKind(); got != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION {
		t.Errorf("kind = %v, want REQUEST_POSITION", got)
	}
	if got := server.request.GetData()["trip_id"]; got != "trip-456" {
		t.Errorf("trip_id = %q, want trip-456", got)
	}
	if got := server.traceparent; got == "" || server.traceID != parentSpanContext.TraceID().String() {
		t.Errorf("traceparent = %q, trace ID = %q, want parent trace ID %q", got, server.traceID, parentSpanContext.TraceID())
	}
	if observer.code != codes.OK.String() {
		t.Errorf("recorded RPC status = %q, want %q", observer.code, codes.OK)
	}
}

func TestRequestPositionPreservesDistinctGRPCErrors(t *testing.T) {
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			server := &pushServiceStub{err: status.Error(code, "controlled failure")}
			target, stopServer := startPushServer(t, server)
			defer stopServer()
			observer := &rpcObserverStub{}
			client, err := NewClient(target, time.Second, sdktrace.NewTracerProvider().Tracer("test"), observer)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })

			err = client.RequestPosition(context.Background(), "driver-123", "trip-456")
			if status.Code(err) != code {
				t.Fatalf("RequestPosition() status = %s, want %s (error: %v)", status.Code(err), code, err)
			}
			if observer.code != code.String() {
				t.Errorf("recorded RPC status = %q, want %q", observer.code, code)
			}
		})
	}
}

func TestRequestPositionAppliesTimeout(t *testing.T) {
	server := &pushServiceStub{waitForContext: true}
	target, stopServer := startPushServer(t, server)
	defer stopServer()
	observer := &rpcObserverStub{}
	client, err := NewClient(target, 20*time.Millisecond, sdktrace.NewTracerProvider().Tracer("test"), observer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	err = client.RequestPosition(context.Background(), "driver-123", "trip-456")
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("RequestPosition() status = %s, want deadline exceeded (error: %v)", status.Code(err), err)
	}
	if observer.code != codes.DeadlineExceeded.String() {
		t.Errorf("recorded RPC status = %q, want %q", observer.code, codes.DeadlineExceeded)
	}
}

type pushServiceStub struct {
	pushv1.UnimplementedPushServiceServer
	request        *pushv1.SendPushRequest
	traceparent    string
	traceID        string
	response       *pushv1.SendPushResponse
	err            error
	waitForContext bool
}

func (s *pushServiceStub) SendPush(ctx context.Context, request *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	s.request = request
	incoming, _ := metadata.FromIncomingContext(ctx)
	traceparent := incoming.Get("traceparent")
	if len(traceparent) > 0 {
		s.traceparent = traceparent[0]
	}
	traceContext := trace.SpanContextFromContext(
		propagation.TraceContext{}.Extract(ctx, metadataCarrier{incoming}),
	)
	if traceContext.IsValid() {
		s.traceID = traceContext.TraceID().String()
	}
	if s.waitForContext {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.response, s.err
}

type rpcObserverStub struct {
	code string
}

func (o *rpcObserverStub) RPCClientFinished(_ context.Context, _, code string, _ time.Duration) {
	o.code = code
}

func startPushServer(t *testing.T, service *pushServiceStub) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	pushv1.RegisterPushServiceServer(server, service)
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve gRPC: %v", err)
		}
	}()
	return listener.Addr().String(), func() {
		server.Stop()
		_ = listener.Close()
	}
}
