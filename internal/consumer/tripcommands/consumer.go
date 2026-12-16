package tripcommands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/poiuyttq/tripgo/internal/model"
)

const commandPartitionCount = 3

type Resources struct {
	Reader MessageReader
	DLQ    MessageWriter
	Lag    LagReader
}

type ResourceFactory func() (Resources, error)

type Config struct {
	Topic          string
	DLQTopic       string
	RequestTimeout time.Duration
}

type Consumer struct {
	config       Config
	reader       MessageReader
	dlq          MessageWriter
	create       CommandCreator
	logger       *slog.Logger
	tracer       trace.Tracer
	propagator   propagation.TextMapPropagator
	observer     ConsumerObserver
	lagReader    LagReader
	newResources ResourceFactory

	startMu sync.Mutex
	started bool
	cancel  context.CancelFunc
	done    chan struct{}
	runErr  error
	failure chan error
}

type commandMessage struct {
	CommandID  *string             `json:"command_id"`
	UserID     *string             `json:"user_id"`
	DriverID   *string             `json:"driver_id"`
	StartPoint *commandCoordinates `json:"start_point"`
	EndPoint   *commandCoordinates `json:"end_point"`
	Price      *int64              `json:"price"`
	IssuedAt   *time.Time          `json:"issued_at"`
}

type commandCoordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func New(cfg Config, reader MessageReader, dlq MessageWriter, create CommandCreator, logger *slog.Logger, tracer trace.Tracer, propagator propagation.TextMapPropagator, observer ConsumerObserver, lagReader LagReader, newResources ...ResourceFactory) (*Consumer, error) {
	if cfg.Topic == "" || cfg.DLQTopic == "" || cfg.RequestTimeout <= 0 {
		return nil, errors.New("command topics and positive request timeout are required")
	}
	if len(newResources) > 1 {
		return nil, errors.New("only one command consumer resource factory can be configured")
	}
	if reader == nil || dlq == nil || create == nil || logger == nil || tracer == nil || propagator == nil || observer == nil || lagReader == nil {
		return nil, errors.New("command consumer dependencies are required")
	}
	consumer := &Consumer{
		config: cfg, reader: reader, dlq: dlq, create: create, logger: logger,
		tracer: tracer, propagator: propagator, observer: observer, lagReader: lagReader,
		failure: make(chan error, 1),
	}
	if len(newResources) == 1 {
		if newResources[0] == nil {
			return nil, errors.New("command consumer resource factory is required")
		}
		consumer.newResources = newResources[0]
	}
	return consumer, nil
}

func (c *Consumer) Start(ctx context.Context) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if c.started {
		return errors.New("command consumer already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	c.done = make(chan struct{})
	c.runErr = nil
	c.started = true
	c.logger.InfoContext(ctx, "command consumer started", "topic", c.config.Topic)
	go func() {
		err := c.run(runCtx)
		if err == nil && runCtx.Err() == nil {
			err = errors.New("command consumer stopped unexpectedly")
		}
		c.startMu.Lock()
		c.runErr = err
		c.startMu.Unlock()
		if err != nil && runCtx.Err() == nil {
			c.failure <- err
		}
		close(c.done)
	}()
	return nil
}

func (c *Consumer) Failure() <-chan error {
	return c.failure
}

func (c *Consumer) Stop(ctx context.Context) error {
	c.startMu.Lock()
	started := c.started
	cancel := c.cancel
	done := c.done
	c.startMu.Unlock()
	if !started {
		return nil
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
		select {
		case <-done:
		default:
			return fmt.Errorf("wait for command consumer shutdown: %w", ctx.Err())
		}
	}
	c.startMu.Lock()
	err := c.runErr
	c.startMu.Unlock()
	if err != nil {
		return fmt.Errorf("stop command consumer: %w", err)
	}
	c.logger.InfoContext(ctx, "command consumer stopped")
	return nil
}

func (c *Consumer) run(ctx context.Context) error {
	for {
		err := c.runOnce(ctx)
		if ctx.Err() != nil || err == nil || c.newResources == nil {
			return err
		}
		c.logger.WarnContext(ctx, "command consumer restarting after failure", "error", err, "retry_after", c.config.RequestTimeout)
		for {
			timer := time.NewTimer(c.config.RequestTimeout)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
			resources, recreateErr := c.newResources()
			if recreateErr != nil {
				c.logger.WarnContext(ctx, "recreate command consumer resources failed", "error", recreateErr, "retry_after", c.config.RequestTimeout)
				continue
			}
			if resources.Reader == nil || resources.DLQ == nil || resources.Lag == nil {
				resourceErr := errors.New("command consumer resource factory returned incomplete resources")
				if resources.Reader != nil {
					resourceErr = errors.Join(resourceErr, closeOnError("command reader", resources.Reader.Close()))
				}
				if resources.DLQ != nil {
					resourceErr = errors.Join(resourceErr, closeOnError("command DLQ writer", resources.DLQ.Close()))
				}
				if resources.Lag != nil {
					resources.Lag.Close()
				}
				c.logger.WarnContext(ctx, "recreate command consumer resources failed", "error", resourceErr, "retry_after", c.config.RequestTimeout)
				continue
			}
			c.reader = resources.Reader
			c.dlq = resources.DLQ
			c.lagReader = resources.Lag
			c.logger.InfoContext(ctx, "command consumer resources recreated", "topic", c.config.Topic)
			break
		}
	}
}

func (c *Consumer) runOnce(ctx context.Context) error {
	fetchCtx, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()
	partitionQueues := make([]chan kafkago.Message, commandPartitionCount)
	var workers sync.WaitGroup
	lagDone := make(chan struct{})
	go func() {
		defer close(lagDone)
		c.reportLag(fetchCtx)
	}()
	fatal := make(chan error, 1)
	processingContext := context.WithoutCancel(ctx)
	for partition := range commandPartitionCount {
		queue := make(chan kafkago.Message, 1)
		partitionQueues[partition] = queue
		workers.Add(1)
		go func(queue <-chan kafkago.Message) {
			defer workers.Done()
			for message := range queue {
				if err := c.processMessage(processingContext, message); err != nil {
					select {
					case fatal <- err:
					default:
					}
					cancelFetch()
					return
				}
			}
		}(queue)
	}

	var runErr error
fetch:
	for {
		select {
		case <-fetchCtx.Done():
			break fetch
		case err := <-fatal:
			runErr = err
			break fetch
		default:
		}

		message, err := c.reader.FetchMessage(fetchCtx)
		if err != nil {
			if fetchCtx.Err() != nil || errors.Is(err, io.EOF) {
				break
			}
			c.logger.WarnContext(fetchCtx, "fetch command message failed", "error", err)
			continue
		}
		if message.Partition < 0 || message.Partition >= commandPartitionCount {
			runErr = fmt.Errorf("command message has unexpected partition %d", message.Partition)
			break
		}
		select {
		case partitionQueues[message.Partition] <- message:
		case <-fetchCtx.Done():
			break fetch
		}
	}

	cancelFetch()
	for _, queue := range partitionQueues {
		close(queue)
	}
	workers.Wait()
	if runErr == nil {
		select {
		case runErr = <-fatal:
		default:
		}
	}
	<-lagDone
	c.lagReader.Close()
	if err := c.reader.Close(); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("close command reader: %w", err))
	}
	if err := c.dlq.Close(); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("close command DLQ writer: %w", err))
	}
	return runErr
}

func (c *Consumer) processMessage(baseCtx context.Context, message kafkago.Message) error {
	ctx := c.propagator.Extract(baseCtx, kafkaHeaderCarrier{headers: message.Headers})
	ctx, span := c.tracer.Start(ctx, "consume "+c.config.Topic, trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()
	span.SetAttributes(
		attribute.String("messaging.destination.name", c.config.Topic),
		attribute.Int("messaging.kafka.partition", message.Partition),
		attribute.Int64("messaging.kafka.offset", message.Offset),
	)

	handleCtx, cancel := context.WithTimeout(ctx, c.config.RequestTimeout)
	command, err := decodeCommand(message.Value)
	duplicate := false
	if err == nil {
		duplicate, err = c.create.CreateTripFromCommand(handleCtx, model.CreateTripCommand{
			CommandID: *command.CommandID,
			UserID:    *command.UserID,
			DriverID:  *command.DriverID,
			StartLat:  *command.StartPoint.Latitude,
			StartLng:  *command.StartPoint.Longitude,
			EndLat:    *command.EndPoint.Latitude,
			EndLng:    *command.EndPoint.Longitude,
			Price:     *command.Price,
			IssuedAt:  *command.IssuedAt,
		})
	}
	cancel()

	result := "ok"
	if duplicate {
		result = "duplicate"
	}
	if err != nil {
		dlqCtx, cancelDLQ := context.WithTimeout(context.WithoutCancel(ctx), c.config.RequestTimeout)
		dlqErr := c.writeToDLQ(dlqCtx, message, err)
		cancelDLQ()
		if dlqErr != nil {
			span.RecordError(dlqErr)
			span.SetStatus(codes.Error, "DLQ publish failed")
			return errors.Join(fmt.Errorf("send command to DLQ: %w", dlqErr), err)
		}
		result = "dlq"
		c.logger.ErrorContext(ctx, "command sent to DLQ", "topic", message.Topic, "partition", message.Partition, "offset", message.Offset, "error", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "command sent to DLQ")
	}
	c.observer.CommandConsumed(ctx, result)

	commitCtx, cancelCommit := context.WithTimeout(context.WithoutCancel(ctx), c.config.RequestTimeout)
	defer cancelCommit()
	if err := c.reader.CommitMessages(commitCtx, message); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "commit command offset failed")
		return fmt.Errorf("commit command offset: %w", err)
	}
	return nil
}

func (c *Consumer) reportLag(ctx context.Context) {
	ticker := time.NewTicker(c.config.RequestTimeout)
	defer ticker.Stop()
	for {
		readCtx, cancel := context.WithTimeout(ctx, c.config.RequestTimeout)
		lag, err := c.lagReader.ReadLag(readCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.logger.WarnContext(ctx, "read Kafka consumer group lag failed", "error", err)
		} else {
			c.observer.SetConsumerLag(lag)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func closeOnError(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("close %s: %w", name, err)
}

func decodeCommand(value []byte) (commandMessage, error) {
	var command commandMessage
	decoder := json.NewDecoder(bytes.NewReader(value))
	if err := decoder.Decode(&command); err != nil {
		return commandMessage{}, fmt.Errorf("decode command JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return commandMessage{}, errors.New("command must contain exactly one JSON value")
		}
		return commandMessage{}, fmt.Errorf("decode command JSON: %w", err)
	}
	if command.CommandID == nil {
		return commandMessage{}, errors.New("command_id is required")
	}
	if command.UserID == nil {
		return commandMessage{}, errors.New("user_id is required")
	}
	if command.DriverID == nil {
		return commandMessage{}, errors.New("driver_id is required")
	}
	if command.StartPoint == nil || command.StartPoint.Latitude == nil || command.StartPoint.Longitude == nil {
		return commandMessage{}, errors.New("start_point latitude and longitude are required")
	}
	if command.EndPoint == nil || command.EndPoint.Latitude == nil || command.EndPoint.Longitude == nil {
		return commandMessage{}, errors.New("end_point latitude and longitude are required")
	}
	if command.Price == nil {
		return commandMessage{}, errors.New("price is required")
	}
	if command.IssuedAt == nil || command.IssuedAt.IsZero() {
		return commandMessage{}, errors.New("issued_at is required")
	}
	return command, nil
}

func (c *Consumer) writeToDLQ(ctx context.Context, message kafkago.Message, processingErr error) error {
	headers := append([]kafkago.Header(nil), message.Headers...)
	headers = append(headers,
		kafkago.Header{Key: "dlq.reason", Value: []byte("processing_failed")},
		kafkago.Header{Key: "dlq.error", Value: []byte(processingErr.Error())},
		kafkago.Header{Key: "dlq.original_topic", Value: []byte(message.Topic)},
		kafkago.Header{Key: "dlq.original_partition", Value: []byte(fmt.Sprint(message.Partition))},
		kafkago.Header{Key: "dlq.original_offset", Value: []byte(fmt.Sprint(message.Offset))},
		kafkago.Header{Key: "dlq.occurred_at", Value: []byte(time.Now().UTC().Format(time.RFC3339))},
	)
	if err := c.dlq.WriteMessages(ctx, kafkago.Message{
		Topic: c.config.DLQTopic, Key: message.Key, Value: message.Value, Headers: headers,
	}); err != nil {
		return fmt.Errorf("write dead-letter message: %w", err)
	}
	return nil
}

type kafkaHeaderCarrier struct {
	headers []kafkago.Header
}

func (c kafkaHeaderCarrier) Get(key string) string {
	for _, header := range c.headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (c kafkaHeaderCarrier) Set(string, string) {
}

func (c kafkaHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(c.headers))
	for _, header := range c.headers {
		keys = append(keys, header.Key)
	}
	return keys
}

var _ interface {
	Start(context.Context) error
	Stop(context.Context) error
} = (*Consumer)(nil)
