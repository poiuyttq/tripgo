package kafka

import (
	"errors"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

func NewWriter(brokers []string, timeout time.Duration) (*kafkago.Writer, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka broker list is required")
	}
	if timeout <= 0 {
		return nil, errors.New("kafka request timeout must be positive")
	}
	return kafkago.NewWriter(kafkago.WriterConfig{
		Brokers:      brokers,
		Dialer:       &kafkago.Dialer{Timeout: timeout},
		Balancer:     &kafkago.Hash{},
		RequiredAcks: int(kafkago.RequireAll),
		Async:        false,
		ReadTimeout:  timeout,
		WriteTimeout: timeout,
	}), nil
}

func NewCommandReader(brokers []string, topic, group string, timeout time.Duration) (*kafkago.Reader, error) {
	if len(brokers) == 0 || topic == "" || group == "" {
		return nil, errors.New("kafka brokers, topic, and consumer group are required")
	}
	if timeout <= 0 {
		return nil, errors.New("kafka request timeout must be positive")
	}
	reader := kafkago.NewReader(kafkago.ReaderConfig{
		Brokers:         brokers,
		Topic:           topic,
		GroupID:         group,
		Dialer:          &kafkago.Dialer{Timeout: timeout},
		QueueCapacity:   3,
		MinBytes:        1,
		MaxBytes:        10 << 20,
		MaxWait:         timeout,
		ReadLagInterval: timeout,
		CommitInterval:  0,
		StartOffset:     kafkago.FirstOffset,
	})
	return reader, nil
}
