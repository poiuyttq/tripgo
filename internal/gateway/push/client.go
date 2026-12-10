package push

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/poiuyttq/tripgo/internal/generated/push/v1"
)

const requestPositionMethod = pushv1.PushService_SendPush_FullMethodName

type rpcObserver interface {
	RPCClientFinished(ctx context.Context, method, statusCode string, duration time.Duration)
}

type Client struct {
	connection *grpc.ClientConn
	client     pushv1.PushServiceClient
	timeout    time.Duration
	tracer     trace.Tracer
	observer   rpcObserver
}

func NewClient(target string, timeout time.Duration, tracer trace.Tracer, observer rpcObserver) (*Client, error) {
	if target == "" {
		return nil, errors.New("push service gRPC target is required")
	}
	if timeout <= 0 {
		return nil, errors.New("push service timeout must be positive")
	}
	if tracer == nil || observer == nil {
		return nil, errors.New("push service tracer and observer are required")
	}
	connection, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create Push Service gRPC client: %w", err)
	}

	return &Client{
		connection: connection,
		client:     pushv1.NewPushServiceClient(connection),
		timeout:    timeout,
		tracer:     tracer,
		observer:   observer,
	}, nil
}

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	ctx, span := c.tracer.Start(ctx, requestPositionMethod, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	metadataValues, _ := metadata.FromOutgoingContext(ctx)
	metadataValues = metadataValues.Copy()
	propagation.TraceContext{}.Inject(ctx, metadataCarrier{metadataValues})
	ctx = metadata.NewOutgoingContext(ctx, metadataValues)

	request := &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID,
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID},
	}
	startedAt := time.Now()
	_, err := c.client.SendPush(ctx, request)
	duration := time.Since(startedAt)
	code := status.Code(err)
	c.observer.RPCClientFinished(ctx, requestPositionMethod, code.String(), duration)
	if err != nil {
		return fmt.Errorf("send position request through Push Service gRPC: %w", err)
	}
	return nil
}

func (c *Client) Close() error {
	if err := c.connection.Close(); err != nil {
		return fmt.Errorf("close Push Service gRPC connection: %w", err)
	}
	return nil
}

type metadataCarrier struct {
	metadata.MD
}

func (c metadataCarrier) Get(key string) string {
	values := c.MD.Get(key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (c metadataCarrier) Set(key, value string) {
	c.MD.Set(key, value)
}

func (c metadataCarrier) Keys() []string {
	keys := make([]string, 0, len(c.MD))
	for key := range c.MD {
		keys = append(keys, key)
	}
	return keys
}

var _ interface {
	RequestPosition(context.Context, string, string) error
	Close() error
} = (*Client)(nil)
