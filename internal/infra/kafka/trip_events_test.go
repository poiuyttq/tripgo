package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"

	"github.com/poiuyttq/tripgo/internal/model"
)

const testTripID = "trip-1"

func TestTripEventPublisherCreatesContractMessage(t *testing.T) {
	controller := gomock.NewController(t)
	writer := NewMockMessageWriter(controller)
	observer := NewMockEventObserver(controller)
	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, parent := provider.Tracer("test").Start(context.Background(), "finish")
	parentContext := trace.SpanContextFromContext(ctx)
	finishedAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var publishedMessage kafkago.Message
	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, messages ...kafkago.Message) error {
			publishedMessage = messages[0]
			return nil
		},
	)
	observer.EXPECT().MessagePublishFinished(gomock.Any(), "trip.events.v1", gomock.Any())
	observer.EXPECT().EventPublished(gomock.Any(), TripCompletedEventType, "ok")
	publisher, err := NewTripEventPublisher(writer, "trip.events.v1", time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)), provider.Tracer("producer"), observer)
	if err != nil {
		t.Fatal(err)
	}

	err = publisher.PublishTripCompleted(ctx, model.Trip{
		ID: testTripID, UserID: "user-1", DriverID: "driver-1", Price: 1450,
		StartedAt: finishedAt.Add(-time.Minute), FinishedAt: &finishedAt,
	})
	parent.End()
	if err != nil {
		t.Fatalf("PublishTripCompleted() error = %v", err)
	}
	message := publishedMessage
	if message.Topic != "trip.events.v1" || string(message.Key) != testTripID {
		t.Fatalf("published topic/key = %q/%q", message.Topic, message.Key)
	}
	headers := make(map[string]string, len(message.Headers))
	for _, header := range message.Headers {
		headers[header.Key] = string(header.Value)
	}
	if headers["event_type"] != TripCompletedEventType || headers["event_id"] == "" || headers["content-type"] != "application/json" {
		t.Fatalf("unexpected event headers: %v", headers)
	}
	if headers["traceparent"] == "" {
		t.Fatal("traceparent header was not propagated")
	}
	traceContext := trace.SpanContextFromContext(
		propagation.TraceContext{}.Extract(context.Background(), kafkaHeaderCarrier{headers: &message.Headers}),
	)
	if !traceContext.IsValid() || traceContext.TraceID() != parentContext.TraceID() {
		t.Fatalf("propagated trace ID = %v, want %v", traceContext.TraceID(), parentContext.TraceID())
	}
	var event tripCompletedEvent
	if err := json.Unmarshal(message.Value, &event); err != nil {
		t.Fatalf("decode event JSON: %v", err)
	}
	if event.EventID != headers["event_id"] ||
		event.EventType != TripCompletedEventType ||
		event.TripID != testTripID ||
		event.UserID != "user-1" ||
		event.DriverID != "driver-1" ||
		event.Price != 1450 ||
		!event.StartedAt.Equal(finishedAt.Add(-time.Minute)) ||
		!event.FinishedAt.Equal(finishedAt) ||
		event.OccurredAt.IsZero() {
		t.Fatalf("unexpected event body: %+v", event)
	}
}

func TestTripEventPublisherReportsPublishFailure(t *testing.T) {
	controller := gomock.NewController(t)
	publishErr := errors.New("broker unavailable")
	writer := NewMockMessageWriter(controller)
	observer := NewMockEventObserver(controller)
	finishedAt := time.Now().UTC()
	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).Return(publishErr)
	observer.EXPECT().MessagePublishFinished(gomock.Any(), "trip.events.v1", gomock.Any())
	observer.EXPECT().EventPublished(gomock.Any(), TripCompletedEventType, "error")
	publisher, err := NewTripEventPublisher(writer, "trip.events.v1", time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)), sdktrace.NewTracerProvider().Tracer("test"), observer)
	if err != nil {
		t.Fatal(err)
	}

	err = publisher.PublishTripCompleted(context.Background(), model.Trip{ID: testTripID, FinishedAt: &finishedAt})
	if !errors.Is(err, publishErr) {
		t.Fatalf("PublishTripCompleted() error = %v, want wrapped publish error", err)
	}
}
