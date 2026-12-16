package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/poiuyttq/tripgo/internal/model"
)

const TripCompletedEventType = "trip.completed"

type TripEventPublisher struct {
	writer   MessageWriter
	topic    string
	timeout  time.Duration
	logger   *slog.Logger
	tracer   trace.Tracer
	observer EventObserver
}

type tripCompletedEvent struct {
	EventID    string    `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     string    `json:"trip_id"`
	UserID     string    `json:"user_id"`
	DriverID   string    `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func NewTripEventPublisher(writer MessageWriter, topic string, timeout time.Duration, logger *slog.Logger, tracer trace.Tracer, observer EventObserver) (*TripEventPublisher, error) {
	if writer == nil || logger == nil || tracer == nil || observer == nil {
		return nil, errors.New("trip event publisher dependencies are required")
	}
	if topic == "" || timeout <= 0 {
		return nil, errors.New("trip event topic and positive timeout are required")
	}
	return &TripEventPublisher{writer: writer, topic: topic, timeout: timeout, logger: logger, tracer: tracer, observer: observer}, nil
}

func (p *TripEventPublisher) PublishTripCompleted(ctx context.Context, trip model.Trip) error {
	ctx, span := p.tracer.Start(ctx, "publish "+TripCompletedEventType, trace.WithSpanKind(trace.SpanKindProducer))
	defer span.End()
	span.SetAttributes(attribute.String("messaging.destination.name", p.topic))

	if trip.FinishedAt == nil {
		err := errors.New("completed trip has no finish time")
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid completed trip")
		p.observer.EventPublished(ctx, TripCompletedEventType, "error")
		p.logger.ErrorContext(ctx, "failed to publish trip completion event", "trip_id", trip.ID, "error", err)
		return err
	}

	event := tripCompletedEvent{
		EventID:    uuid.NewString(),
		EventType:  TripCompletedEventType,
		TripID:     trip.ID,
		UserID:     trip.UserID,
		DriverID:   trip.DriverID,
		Price:      trip.Price,
		StartedAt:  trip.StartedAt.UTC(),
		FinishedAt: trip.FinishedAt.UTC(),
		OccurredAt: time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		err = fmt.Errorf("marshal trip completion event: %w", err)
		p.recordFailure(ctx, span, trip.ID, err)
		return err
	}

	headers := []kafkago.Header{
		{Key: "event_type", Value: []byte(event.EventType)},
		{Key: "event_id", Value: []byte(event.EventID)},
		{Key: "content-type", Value: []byte("application/json")},
	}
	propagation.TraceContext{}.Inject(ctx, kafkaHeaderCarrier{headers: &headers})
	message := kafkago.Message{
		Topic:   p.topic,
		Key:     []byte(trip.ID),
		Value:   body,
		Headers: headers,
	}

	publishCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	startedAt := time.Now()
	err = p.writer.WriteMessages(publishCtx, message)
	p.observer.MessagePublishFinished(ctx, p.topic, time.Since(startedAt))
	if err != nil {
		err = fmt.Errorf("write trip completion event: %w", err)
		p.recordFailure(ctx, span, trip.ID, err)
		return err
	}
	p.observer.EventPublished(ctx, TripCompletedEventType, "ok")
	return nil
}

func (p *TripEventPublisher) recordFailure(ctx context.Context, span trace.Span, tripID string, err error) {
	span.RecordError(err)
	span.SetStatus(codes.Error, "publish failed")
	p.observer.EventPublished(ctx, TripCompletedEventType, "error")
	p.logger.ErrorContext(ctx, "failed to publish trip completion event", "trip_id", tripID, "error", err)
}

func (p *TripEventPublisher) Close() error {
	if err := p.writer.Close(); err != nil {
		return fmt.Errorf("close Kafka event writer: %w", err)
	}
	return nil
}

type kafkaHeaderCarrier struct {
	headers *[]kafkago.Header
}

func (c kafkaHeaderCarrier) Get(key string) string {
	for _, header := range *c.headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (c kafkaHeaderCarrier) Set(key, value string) {
	for i := range *c.headers {
		if (*c.headers)[i].Key == key {
			(*c.headers)[i].Value = []byte(value)
			return
		}
	}
	*c.headers = append(*c.headers, kafkago.Header{Key: key, Value: []byte(value)})
}

func (c kafkaHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(*c.headers))
	for _, header := range *c.headers {
		keys = append(keys, header.Key)
	}
	return keys
}

var _ interface {
	PublishTripCompleted(context.Context, model.Trip) error
	Close() error
} = (*TripEventPublisher)(nil)
