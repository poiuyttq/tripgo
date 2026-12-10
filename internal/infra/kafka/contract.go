package kafka

//go:generate go tool mockgen -source contract.go -destination mocks_test.go -package kafka

import (
	"context"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

type MessageWriter interface {
	WriteMessages(ctx context.Context, messages ...kafkago.Message) error
	Close() error
}

type EventObserver interface {
	MessagePublishFinished(ctx context.Context, destination string, duration time.Duration)
	EventPublished(ctx context.Context, eventType, result string)
}
