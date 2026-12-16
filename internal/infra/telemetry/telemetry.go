package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/poiuyttq/tripgo/internal/config"
)

const (
	defaultServiceName = "trip-service"
	serviceNamespace   = "tripgo"
	defaultEnvironment = "local"
	metricScope        = "github.com/poiuyttq/tripgo/internal/infra/telemetry"
)

type Telemetry struct {
	logger                  *slog.Logger
	traceProvider           *sdktrace.TracerProvider
	metricProvider          *sdkmetric.MeterProvider
	propagator              propagation.TextMapPropagator
	requestDuration         metric.Float64Histogram
	activeRequests          metric.Int64UpDownCounter
	dbDuration              metric.Float64Histogram
	tripsCreated            metric.Int64Counter
	tripsCompleted          metric.Int64Counter
	positionsSaved          metric.Int64Counter
	staleChecks             metric.Int64Counter
	positionRequests        metric.Int64Counter
	positionRequestDuration metric.Float64Histogram
	rpcServerDuration       metric.Float64Histogram
	rpcClientDuration       metric.Float64Histogram
	messagePublishDuration  metric.Float64Histogram
	eventsPublished         metric.Int64Counter
	commandsConsumed        metric.Int64Counter
	queueSizeValue          atomic.Int64
	workersActiveValue      atomic.Int64
	activeTripsValue        atomic.Int64
	consumerLagValue        atomic.Int64
}

func New(ctx context.Context, cfg config.Config, version string) (*Telemetry, error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return nil, errors.New("OTEL_EXPORTER_OTLP_ENDPOINT is required")
	}
	if protocol := os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"); protocol != "" && protocol != "http/protobuf" {
		return nil, fmt.Errorf("unsupported OTEL_EXPORTER_OTLP_PROTOCOL %q: this service uses http/protobuf", protocol)
	}

	serviceName := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	if serviceName == "" {
		serviceName = defaultServiceName
	}
	logger, err := newLogger(serviceName, cfg.LogLevel)
	if err != nil {
		return nil, err
	}

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName(defaultServiceName),
			semconv.ServiceNamespace(serviceNamespace),
			semconv.ServiceVersion(version),
			attribute.String("deployment.environment", defaultEnvironment),
		),
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
	)
	if err != nil {
		return nil, fmt.Errorf("create telemetry resource: %w", err)
	}

	sampler, err := samplerFromEnvironment()
	if err != nil {
		return nil, err
	}
	traceExporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}
	traceProvider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
		sdktrace.WithBatcher(traceExporter, sdktrace.WithBatchTimeout(time.Second)),
	)

	metricExporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, errors.Join(fmt.Errorf("create OTLP metric exporter: %w", err), traceProvider.Shutdown(cleanupCtx))
	}
	metricProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)),
	)

	meter := metricProvider.Meter(metricScope)
	requestDuration, err := meter.Float64Histogram(
		"http.server.request.duration",
		metric.WithDescription("Duration of incoming HTTP requests"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create HTTP duration metric: %w", err))
	}
	activeRequests, err := meter.Int64UpDownCounter(
		"http.server.active_requests",
		metric.WithDescription("Number of HTTP requests currently being served"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create active HTTP requests metric: %w", err))
	}
	dbDuration, err := meter.Float64Histogram(
		"db.client.operation.duration",
		metric.WithDescription("Duration of PostgreSQL client operations"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create database duration metric: %w", err))
	}
	tripsCreated, err := meter.Int64Counter("tripgo.trips.created", metric.WithDescription("Number of created trips"), metric.WithUnit("{trip}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create trips created metric: %w", err))
	}
	tripsCompleted, err := meter.Int64Counter("tripgo.trips.completed", metric.WithDescription("Number of completed trips"), metric.WithUnit("{trip}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create trips completed metric: %w", err))
	}
	activeTrips, err := meter.Int64ObservableGauge("tripgo.trips.active", metric.WithDescription("Number of active trips"), metric.WithUnit("{trip}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create active trips metric: %w", err))
	}
	positionsSaved, err := meter.Int64Counter("tripgo.positions.saved", metric.WithDescription("Number of saved trip positions"), metric.WithUnit("{position}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create saved positions metric: %w", err))
	}
	staleChecks, err := meter.Int64Counter("tripgo.stale_checks", metric.WithDescription("Outcomes of stale trip scan checks"), metric.WithUnit("{trip}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create stale checks metric: %w", err))
	}
	queueSize, err := meter.Int64ObservableGauge(
		"tripgo.position_requests.queue.size",
		metric.WithDescription("Number of position requests waiting in the queue"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create position request queue size metric: %w", err))
	}
	workersActive, err := meter.Int64ObservableGauge(
		"tripgo.position_requests.workers.active",
		metric.WithDescription("Number of position request workers currently active"),
		metric.WithUnit("{worker}"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create active position workers metric: %w", err))
	}
	positionRequests, err := meter.Int64Counter(
		"tripgo.position_requests",
		metric.WithDescription("Outcomes of requests to the Push Service"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create position requests metric: %w", err))
	}
	positionRequestDuration, err := meter.Float64Histogram(
		"tripgo.position_requests.duration",
		metric.WithDescription("Duration of requests to the Push Service"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create position request duration metric: %w", err))
	}
	rpcServerDuration, err := meter.Float64Histogram(
		"rpc.server.duration",
		metric.WithDescription("Duration of incoming gRPC calls"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create gRPC server duration metric: %w", err))
	}
	rpcClientDuration, err := meter.Float64Histogram(
		"rpc.client.duration",
		metric.WithDescription("Duration of outgoing gRPC calls"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create gRPC client duration metric: %w", err))
	}
	messagePublishDuration, err := meter.Float64Histogram(
		"messaging.publish.duration",
		metric.WithDescription("Duration of Kafka message publishes"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create messaging publish duration metric: %w", err))
	}
	eventsPublished, err := meter.Int64Counter("tripgo.events.published", metric.WithDescription("Published trip events"), metric.WithUnit("{event}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create published events metric: %w", err))
	}
	commandsConsumed, err := meter.Int64Counter("tripgo.commands.consumed", metric.WithDescription("Consumed trip commands"), metric.WithUnit("{command}"))
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create consumed commands metric: %w", err))
	}
	consumerLag, err := meter.Int64ObservableGauge(
		"tripgo.consumer.lag",
		metric.WithDescription("Number of messages remaining in the command topic"),
		metric.WithUnit("{message}"),
	)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("create consumer lag metric: %w", err))
	}

	instrumentation := &Telemetry{
		logger:                  logger,
		traceProvider:           traceProvider,
		metricProvider:          metricProvider,
		propagator:              propagation.TraceContext{},
		requestDuration:         requestDuration,
		activeRequests:          activeRequests,
		dbDuration:              dbDuration,
		tripsCreated:            tripsCreated,
		tripsCompleted:          tripsCompleted,
		positionsSaved:          positionsSaved,
		staleChecks:             staleChecks,
		positionRequests:        positionRequests,
		positionRequestDuration: positionRequestDuration,
		rpcServerDuration:       rpcServerDuration,
		rpcClientDuration:       rpcClientDuration,
		messagePublishDuration:  messagePublishDuration,
		eventsPublished:         eventsPublished,
		commandsConsumed:        commandsConsumed,
	}
	_, err = meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		observer.ObserveInt64(queueSize, instrumentation.queueSizeValue.Load())
		observer.ObserveInt64(workersActive, instrumentation.workersActiveValue.Load())
		observer.ObserveInt64(activeTrips, instrumentation.activeTripsValue.Load())
		observer.ObserveInt64(consumerLag, instrumentation.consumerLagValue.Load())
		return nil
	}, queueSize, workersActive, activeTrips, consumerLag)
	if err != nil {
		return nil, shutdownOnSetupError(ctx, metricProvider, traceProvider, fmt.Errorf("register position metrics callback: %w", err))
	}
	return instrumentation, nil
}

func shutdownOnSetupError(ctx context.Context, metrics *sdkmetric.MeterProvider, traces *sdktrace.TracerProvider, setupErr error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(setupErr, metrics.Shutdown(cleanupCtx), traces.Shutdown(cleanupCtx))
}

func (t *Telemetry) Logger() *slog.Logger {
	return t.logger
}

func (t *Telemetry) TraceProvider() trace.TracerProvider {
	return t.traceProvider
}

func (t *Telemetry) Propagator() propagation.TextMapPropagator {
	return t.propagator
}

func (t *Telemetry) Shutdown(ctx context.Context) error {
	return errors.Join(t.metricProvider.Shutdown(ctx), t.traceProvider.Shutdown(ctx))
}

func (t *Telemetry) RequestStarted(ctx context.Context, method, route string) {
	t.activeRequests.Add(ctx, 1, metric.WithAttributes(
		attribute.String("http.request.method", method),
		attribute.String("http.route", route),
	))
}

func (t *Telemetry) RequestFinished(ctx context.Context, method, route string, status int, duration time.Duration) {
	attrs := []attribute.KeyValue{
		attribute.String("http.request.method", method),
		attribute.String("http.route", route),
		attribute.Int("http.response.status_code", status),
	}
	t.activeRequests.Add(ctx, -1, metric.WithAttributes(attrs[:2]...))
	t.requestDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
}

func (t *Telemetry) TripCreated(ctx context.Context, tripID string) {
	t.tripsCreated.Add(ctx, 1)
	t.activeTripsValue.Add(1)
	t.logger.InfoContext(ctx, "trip created", "trip_id", tripID)
}

func (t *Telemetry) TripCompleted(ctx context.Context, tripID string) {
	t.tripsCompleted.Add(ctx, 1)
	t.activeTripsValue.Add(-1)
	t.logger.InfoContext(ctx, "trip completed", "trip_id", tripID)
}

func (t *Telemetry) SetActiveTripsCount(count int64) {
	t.activeTripsValue.Store(count)
}

func (t *Telemetry) PositionSaved(ctx context.Context) {
	t.positionsSaved.Add(ctx, 1)
}

func (t *Telemetry) StaleCheck(ctx context.Context, result string) {
	t.staleChecks.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (t *Telemetry) PositionQueueChanged(_ context.Context, delta int) {
	t.queueSizeValue.Add(int64(delta))
}

func (t *Telemetry) PositionWorkersChanged(_ context.Context, delta int) {
	t.workersActiveValue.Add(int64(delta))
}

func (t *Telemetry) PositionRequest(ctx context.Context, result string, duration time.Duration) {
	t.positionRequests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	if result != "dropped" {
		t.positionRequestDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("result", result)))
	}
}

func (t *Telemetry) RPCServerFinished(ctx context.Context, method, statusCode string, duration time.Duration) {
	t.rpcServerDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", method),
		attribute.String("rpc.grpc.status_code", statusCode),
	))
}

func (t *Telemetry) RPCClientFinished(ctx context.Context, method, statusCode string, duration time.Duration) {
	t.rpcClientDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", method),
		attribute.String("rpc.grpc.status_code", statusCode),
	))
}

func (t *Telemetry) MessagePublishFinished(ctx context.Context, destination string, duration time.Duration) {
	t.messagePublishDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("messaging.destination.name", destination),
	))
}

func (t *Telemetry) EventPublished(ctx context.Context, eventType, result string) {
	t.eventsPublished.Add(ctx, 1, metric.WithAttributes(
		attribute.String("event_type", eventType),
		attribute.String("result", result),
	))
}

func (t *Telemetry) CommandConsumed(ctx context.Context, result string) {
	t.commandsConsumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (t *Telemetry) SetConsumerLag(lag int64) {
	t.consumerLagValue.Store(lag)
}

func samplerFromEnvironment() (sdktrace.Sampler, error) {
	samplerName := strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_TRACES_SAMPLER")))
	if samplerName == "" {
		samplerName = "parentbased_always_on"
	}
	if samplerName == "always_on" {
		return sdktrace.AlwaysSample(), nil
	}
	if samplerName == "always_off" {
		return sdktrace.NeverSample(), nil
	}

	ratio := 1.0
	if samplerName == "traceidratio" || samplerName == "parentbased_traceidratio" {
		configuredRatio := os.Getenv("OTEL_TRACES_SAMPLER_ARG")
		if configuredRatio != "" {
			parsedRatio, err := strconv.ParseFloat(configuredRatio, 64)
			if err != nil || parsedRatio < 0 || parsedRatio > 1 {
				return nil, fmt.Errorf("OTEL_TRACES_SAMPLER_ARG must be between 0 and 1")
			}
			ratio = parsedRatio
		}
	}
	switch samplerName {
	case "parentbased_always_on":
		return sdktrace.ParentBased(sdktrace.AlwaysSample()), nil
	case "parentbased_always_off":
		return sdktrace.ParentBased(sdktrace.NeverSample()), nil
	case "traceidratio":
		return sdktrace.TraceIDRatioBased(ratio), nil
	case "parentbased_traceidratio":
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio)), nil
	default:
		return nil, fmt.Errorf("unsupported OTEL_TRACES_SAMPLER %q", samplerName)
	}
}
