package tripcommands

//go:generate go tool mockgen -source contract.go -destination mocks_test.go -package tripcommands

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/poiuyttq/tripgo/internal/model"
)

type CommandCreator interface {
	CreateTripFromCommand(ctx context.Context, command model.CreateTripCommand) (bool, error)
}

type MessageReader interface {
	FetchMessage(ctx context.Context) (kafkago.Message, error)
	CommitMessages(ctx context.Context, messages ...kafkago.Message) error
	Close() error
}

type MessageWriter interface {
	WriteMessages(ctx context.Context, messages ...kafkago.Message) error
	Close() error
}

type ConsumerObserver interface {
	CommandConsumed(ctx context.Context, result string)
	SetConsumerLag(lag int64)
}

type LagReader interface {
	ReadLag(ctx context.Context) (int64, error)
	Close()
}
