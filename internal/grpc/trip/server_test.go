package trip

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"

	tripv1 "github.com/poiuyttq/tripgo/internal/generated/trip/v1"
)

func TestGRPCServerHealthReflectionAndTracePropagation(t *testing.T) {
	now := time.Now().UTC()
	get := &getStub{result: sampleTrip(now)}
	observer := &serverObserverStub{}
	server := NewGRPCServer(
		NewService(&createStub{}, get, &finishStub{}, &positionCreateStub{}, &positionListStub{}),
		slog.New(slog.NewJSONHandler(io.Discard, nil)),
		noop.NewTracerProvider().Tracer("test"),
		propagation.TraceContext{},
		observer,
	)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	defer func() {
		server.Stop()
		_ = listener.Close()
		if err := <-serveDone; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("gRPC Serve() error = %v", err)
		}
	}()

	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := connection.Close(); err != nil {
			t.Errorf("close client connection: %v", err)
		}
	}()

	traceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	spanID := "00f067aa0ba902b7"
	ctx := metadata.AppendToOutgoingContext(context.Background(), "traceparent", "00-"+traceID+"-"+spanID+"-01")
	if _, err := tripv1.NewTripServiceClient(connection).GetTrip(ctx, &tripv1.GetTripRequest{TripId: sampleTripID}); err != nil {
		t.Fatalf("GetTrip() error = %v", err)
	}
	gotSpanContext := trace.SpanContextFromContext(get.ctx)
	if !gotSpanContext.IsValid() || gotSpanContext.TraceID().String() != traceID {
		t.Fatalf("server usecase trace ID = %v, want %s", gotSpanContext.TraceID(), traceID)
	}
	if observer.method != tripv1.TripService_GetTrip_FullMethodName || observer.code != codes.OK.String() {
		t.Fatalf("gRPC metric method/code = %q/%q", observer.method, observer.code)
	}

	healthClient := healthpb.NewHealthClient(connection)
	healthResponse, err := healthClient.Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	if healthResponse.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health status = %s, want SERVING", healthResponse.GetStatus())
	}

	reflectionClient := reflectionpb.NewServerReflectionClient(connection)
	stream, err := reflectionClient.ServerReflectionInfo(context.Background())
	if err != nil {
		t.Fatalf("open reflection stream: %v", err)
	}
	if err := stream.Send(&reflectionpb.ServerReflectionRequest{MessageRequest: &reflectionpb.ServerReflectionRequest_ListServices{ListServices: ""}}); err != nil {
		t.Fatalf("request reflected services: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("close reflection request stream: %v", err)
	}
	reflectionResponse, err := stream.Recv()
	if err != nil {
		t.Fatalf("receive reflected services: %v", err)
	}
	var foundTripService bool
	for _, service := range reflectionResponse.GetListServicesResponse().GetService() {
		if strings.Contains(service.GetName(), "tripgo.trip.v1.TripService") {
			foundTripService = true
			break
		}
	}
	if !foundTripService {
		t.Fatal("reflection response did not include TripService")
	}
}

func TestGRPCServerRecoversPanicsAsInternalErrors(t *testing.T) {
	service := NewService(&createStub{}, &getStub{panicValue: "failure"}, &finishStub{}, &positionCreateStub{}, &positionListStub{})
	server := NewGRPCServer(
		service,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		noop.NewTracerProvider().Tracer("test"),
		propagation.TraceContext{},
		&serverObserverStub{},
	)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		server.Stop()
		_ = listener.Close()
	}()

	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	_, err = tripv1.NewTripServiceClient(connection).GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: sampleTripID})
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal server error" {
		t.Fatalf("GetTrip() error = %v, want sanitized Internal status", err)
	}
}

type serverObserverStub struct {
	method string
	code   string
}

func (o *serverObserverStub) RPCServerFinished(_ context.Context, method, code string, _ time.Duration) {
	o.method = method
	o.code = code
}
