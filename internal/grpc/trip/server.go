package trip

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	grpccodes "google.golang.org/grpc/codes"
	health "google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	tripv1 "github.com/poiuyttq/tripgo/internal/generated/trip/v1"
)

type rpcObserver interface {
	RPCServerFinished(ctx context.Context, method, statusCode string, duration time.Duration)
}

type panicState struct {
	recovered bool
}

type panicStateKey struct{}

func NewGRPCServer(service *Service, logger *slog.Logger, tracer trace.Tracer, propagator propagation.TextMapPropagator, observer rpcObserver) *grpc.Server {
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(
		panicTrackerInterceptor(),
		tracingInterceptor(tracer, propagator),
		metricsInterceptor(observer),
		loggingInterceptor(logger),
		recoveryInterceptor(logger),
	))
	tripv1.RegisterTripServiceServer(server, service)

	healthServer := health.NewServer()
	healthpb.RegisterHealthServer(server, healthServer)
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("tripgo.trip.v1.TripService", healthpb.HealthCheckResponse_SERVING)
	reflection.Register(server)
	return server
}

func panicTrackerInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(context.WithValue(ctx, panicStateKey{}, &panicState{}), request)
	}
}

func tracingInterceptor(tracer trace.Tracer, propagator propagation.TextMapPropagator) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		incoming, _ := metadata.FromIncomingContext(ctx)
		ctx = propagator.Extract(ctx, grpcMetadataCarrier{incoming})
		ctx, span := tracer.Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
		span.SetAttributes(attribute.String("rpc.method", info.FullMethod))
		defer span.End()
		response, err := handler(ctx, request)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, status.Code(err).String())
		}
		return response, err
	}
}

func metricsInterceptor(observer rpcObserver) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		startedAt := time.Now()
		response, err := handler(ctx, request)
		observer.RPCServerFinished(ctx, info.FullMethod, status.Code(err).String(), time.Since(startedAt))
		return response, err
	}
}

func loggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		startedAt := time.Now()
		response, err := handler(ctx, request)
		if state, ok := ctx.Value(panicStateKey{}).(*panicState); ok && state.recovered {
			return response, err
		}
		code := status.Code(err)
		attrs := []any{"rpc.method", info.FullMethod, "rpc.grpc.status_code", code.String(), "duration", time.Since(startedAt)}
		switch {
		case err == nil:
			logger.InfoContext(ctx, "gRPC request completed", attrs...)
		case code == grpccodes.Internal:
			logger.ErrorContext(ctx, "gRPC request failed", append(attrs, "error", err)...)
		default:
			logger.WarnContext(ctx, "gRPC request rejected", append(attrs, "error", err)...)
		}
		return response, err
	}
}

func recoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (response any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				if state, ok := ctx.Value(panicStateKey{}).(*panicState); ok {
					state.recovered = true
				}
				logger.ErrorContext(ctx, "panic recovered in gRPC handler",
					"rpc.method", info.FullMethod,
					"panic", fmt.Sprint(recovered),
					"stack", string(debug.Stack()),
				)
				response = nil
				err = status.Error(grpccodes.Internal, "internal server error")
			}
		}()
		return handler(ctx, request)
	}
}

type grpcMetadataCarrier struct {
	metadata.MD
}

func (c grpcMetadataCarrier) Get(key string) string {
	values := c.MD.Get(key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (c grpcMetadataCarrier) Set(key, value string) {
	c.MD.Set(key, value)
}

func (c grpcMetadataCarrier) Keys() []string {
	keys := make([]string, 0, len(c.MD))
	for key := range c.MD {
		keys = append(keys, key)
	}
	return keys
}

var _ propagation.TextMapCarrier = grpcMetadataCarrier{}
