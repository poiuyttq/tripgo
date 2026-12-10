package tripcommands

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/poiuyttq/tripgo/internal/model"
)

const commandTopic = "trip.commands.v1"

func TestProcessMessageCommitsSuccessAndDuplicate(t *testing.T) {
	tests := []struct {
		name      string
		duplicate bool
		result    string
	}{
		{name: "created", result: "ok"},
		{name: "duplicate", duplicate: true, result: "duplicate"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			reader := NewMockMessageReader(controller)
			writer := NewMockMessageWriter(controller)
			create := NewMockCommandCreator(controller)
			observer := NewMockConsumerObserver(controller)
			message := validCommandMessage(0, 7)
			message.Headers = append(message.Headers, kafkago.Header{
				Key: "traceparent", Value: []byte("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"),
			})

			var gotCommand model.CreateTripCommand
			var gotContext context.Context
			create.EXPECT().CreateTripFromCommand(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, command model.CreateTripCommand) (bool, error) {
					gotContext = ctx
					gotCommand = command
					return test.duplicate, nil
				},
			)
			reader.EXPECT().CommitMessages(gomock.Any(), message).Return(nil)
			observer.EXPECT().CommandConsumed(gomock.Any(), test.result)

			consumer := newTestConsumer(t, reader, writer, create, observer, NewMockLagReader(controller))
			if err := consumer.processMessage(context.Background(), message); err != nil {
				t.Fatalf("processMessage() error = %v", err)
			}
			if gotCommand.CommandID != "11111111-1111-4111-8111-111111111111" ||
				gotCommand.DriverID != "33333333-3333-4333-8333-333333333333" ||
				gotCommand.Price != 1450 {
				t.Fatalf("unexpected command passed to usecase: %+v", gotCommand)
			}
			if got := trace.SpanContextFromContext(gotContext).TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
				t.Fatalf("extracted trace ID = %q", got)
			}
		})
	}
}

func TestProcessMessageSendsUnprocessableCommandToDLQBeforeCommit(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	message := validCommandMessage(2, 19)
	message.Value = []byte("{")
	var deadLetter kafkago.Message

	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, messages ...kafkago.Message) error {
			deadLetter = messages[0]
			return nil
		},
	)
	reader.EXPECT().CommitMessages(gomock.Any(), message).Return(nil)
	observer.EXPECT().CommandConsumed(gomock.Any(), "dlq")

	consumer := newTestConsumer(t, reader, writer, create, observer, NewMockLagReader(controller))
	if err := consumer.processMessage(context.Background(), message); err != nil {
		t.Fatalf("processMessage() error = %v", err)
	}
	if deadLetter.Topic != "trip.commands.v1.dlq" || string(deadLetter.Key) != string(message.Key) || string(deadLetter.Value) != string(message.Value) {
		t.Fatalf("DLQ message did not preserve original topic/key/value: %+v", deadLetter)
	}
	headers := make(map[string]string, len(deadLetter.Headers))
	for _, header := range deadLetter.Headers {
		headers[header.Key] = string(header.Value)
	}
	for key, expected := range map[string]string{
		"dlq.reason":             "processing_failed",
		"dlq.error":              "decode command JSON: unexpected EOF",
		"dlq.original_topic":     commandTopic,
		"dlq.original_partition": "2",
		"dlq.original_offset":    "19",
	} {
		if headers[key] != expected {
			t.Errorf("DLQ header %s = %q, want %q", key, headers[key], expected)
		}
	}
	if _, err := time.Parse(time.RFC3339, headers["dlq.occurred_at"]); err != nil {
		t.Errorf("invalid DLQ occurred_at header %q: %v", headers["dlq.occurred_at"], err)
	}
}

func TestProcessMessageDoesNotCommitWhenDLQPublishFails(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	publishErr := errors.New("broker unavailable")
	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).Return(publishErr)
	consumer := newTestConsumer(t, reader, writer, create, observer, NewMockLagReader(controller))
	message := validCommandMessage(0, 1)
	message.Value = []byte("{")

	if err := consumer.processMessage(context.Background(), message); !errors.Is(err, publishErr) {
		t.Fatalf("processMessage() error = %v, want wrapped DLQ failure", err)
	}
}

func TestProcessMessageSendsInvalidCommandsToDLQ(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "missing start point", body: strings.Replace(validCommandJSON, `"start_point":{"latitude":59.9,"longitude":30.3},`, "", 1)},
		{name: "missing latitude", body: strings.Replace(validCommandJSON, `"latitude":59.9,`, "", 1)},
		{name: "missing price", body: strings.Replace(validCommandJSON, `"price":1450,`, "", 1)},
		{name: "null issued at", body: strings.Replace(validCommandJSON, `"issued_at":"2026-12-10T12:00:00Z"`, `"issued_at":null`, 1)},
		{name: "multiple values", body: validCommandJSON + ` {}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			reader := NewMockMessageReader(controller)
			writer := NewMockMessageWriter(controller)
			create := NewMockCommandCreator(controller)
			observer := NewMockConsumerObserver(controller)
			message := validCommandMessage(0, 3)
			message.Value = []byte(test.body)
			writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).Return(nil)
			reader.EXPECT().CommitMessages(gomock.Any(), message).Return(nil)
			observer.EXPECT().CommandConsumed(gomock.Any(), "dlq")

			consumer := newTestConsumer(t, reader, writer, create, observer, NewMockLagReader(controller))
			if err := consumer.processMessage(context.Background(), message); err != nil {
				t.Fatalf("processMessage() error = %v, want invalid command routed to DLQ", err)
			}
		})
	}
}

func TestProcessMessageIgnoresUnknownCommandFields(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	message := validCommandMessage(0, 4)
	body := strings.Replace(validCommandJSON, `"start_point":{"latitude":59.9,"longitude":30.3}`, `"start_point":{"latitude":59.9,"longitude":30.3,"altitude":12}`, 1)
	message.Value = []byte(strings.TrimSuffix(body, "}") + `,"future_field":true}`)

	create.EXPECT().CreateTripFromCommand(gomock.Any(), gomock.Any()).Return(false, nil)
	reader.EXPECT().CommitMessages(gomock.Any(), message).Return(nil)
	observer.EXPECT().CommandConsumed(gomock.Any(), "ok")
	consumer := newTestConsumer(t, reader, writer, create, observer, NewMockLagReader(controller))

	if err := consumer.processMessage(context.Background(), message); err != nil {
		t.Fatalf("processMessage() error = %v, want unknown fields ignored", err)
	}
}

func TestConsumerProcessesFollowingMessageAfterDLQ(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	lagReader := NewMockLagReader(controller)
	badMessage := validCommandMessage(0, 0)
	badMessage.Value = []byte("{")
	validMessage := validCommandMessage(0, 1)
	messages := []kafkago.Message{badMessage, validMessage}
	var fetched int
	blockedAfterMessages := make(chan struct{})
	reader.EXPECT().FetchMessage(gomock.Any()).DoAndReturn(func(ctx context.Context) (kafkago.Message, error) {
		if fetched < len(messages) {
			message := messages[fetched]
			fetched++
			return message, nil
		}
		select {
		case <-blockedAfterMessages:
		default:
			close(blockedAfterMessages)
		}
		<-ctx.Done()
		return kafkago.Message{}, ctx.Err()
	}).AnyTimes()
	reader.EXPECT().CommitMessages(gomock.Any(), badMessage).Return(nil)
	reader.EXPECT().CommitMessages(gomock.Any(), validMessage).Return(nil)
	reader.EXPECT().Close().Return(nil)
	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).Return(nil)
	writer.EXPECT().Close().Return(nil)
	create.EXPECT().CreateTripFromCommand(gomock.Any(), gomock.Any()).Return(false, nil)
	observer.EXPECT().CommandConsumed(gomock.Any(), "dlq")
	observer.EXPECT().CommandConsumed(gomock.Any(), "ok")
	observer.EXPECT().SetConsumerLag(gomock.Any()).AnyTimes()
	lagReader.EXPECT().ReadLag(gomock.Any()).Return(int64(0), nil).AnyTimes()
	lagReader.EXPECT().Close()
	consumer := newTestConsumer(t, reader, writer, create, observer, lagReader)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blockedAfterMessages:
	case <-time.After(time.Second):
		t.Fatal("consumer did not fetch both messages")
	}
	stopConsumer(t, consumer)
}

func TestConsumerRetriesResourceFactoryFailure(t *testing.T) {
	controller := gomock.NewController(t)
	firstReader := NewMockMessageReader(controller)
	firstWriter := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	firstLagReader := NewMockLagReader(controller)
	observer.EXPECT().SetConsumerLag(gomock.Any()).AnyTimes()
	firstMessage := validCommandMessage(0, 0)
	firstMessage.Value = []byte("{")
	setupFailedRun(t, firstReader, firstWriter, firstLagReader, firstMessage, errors.New("broker unavailable"))

	recreatedReader := newBlockingReader(controller)
	recreatedWriter := NewMockMessageWriter(controller)
	recreatedWriter.EXPECT().Close().Return(nil)
	recreatedLagReader := newBlockingLagReader(controller)
	recreateErr := errors.New("broker still unavailable")
	factoryCalls := make(chan error, 2)
	var factoryAttempts int
	factory := ResourceFactory(func() (Resources, error) {
		factoryAttempts++
		if factoryAttempts == 1 {
			factoryCalls <- recreateErr
			return Resources{}, recreateErr
		}
		factoryCalls <- nil
		return Resources{Reader: recreatedReader, DLQ: recreatedWriter, Lag: recreatedLagReader}, nil
	})
	consumer := newTestConsumer(t, firstReader, firstWriter, create, observer, firstLagReader, factory)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-factoryCalls:
		if !errors.Is(err, recreateErr) {
			t.Fatalf("first resource factory error = %v, want %v", err, recreateErr)
		}
	case <-time.After(time.Second):
		t.Fatal("consumer did not attempt resource recreation")
	}
	select {
	case err := <-factoryCalls:
		if err != nil {
			t.Fatalf("second resource factory error = %v, want success", err)
		}
	case <-time.After(time.Second):
		t.Fatal("consumer did not retry resource recreation")
	}
	stopConsumer(t, consumer)
	select {
	case err := <-consumer.Failure():
		t.Fatalf("consumer reported fatal failure after successful retry: %v", err)
	default:
	}
}

func TestConsumerStopsDuringResourceFactoryRetryDelay(t *testing.T) {
	controller := gomock.NewController(t)
	firstReader := NewMockMessageReader(controller)
	firstWriter := NewMockMessageWriter(controller)
	firstLagReader := NewMockLagReader(controller)
	observer := NewMockConsumerObserver(controller)
	observer.EXPECT().SetConsumerLag(gomock.Any()).AnyTimes()
	firstMessage := validCommandMessage(0, 0)
	firstMessage.Value = []byte("{")
	setupFailedRun(t, firstReader, firstWriter, firstLagReader, firstMessage, errors.New("broker unavailable"))

	recreateErr := errors.New("broker still unavailable")
	factoryCalled := make(chan struct{}, 1)
	factory := ResourceFactory(func() (Resources, error) {
		factoryCalled <- struct{}{}
		return Resources{}, recreateErr
	})
	consumer := newTestConsumer(
		t, firstReader, firstWriter, NewMockCommandCreator(controller), observer,
		firstLagReader, factory,
	)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-factoryCalled:
	case <-time.After(time.Second):
		t.Fatal("consumer did not attempt resource recreation")
	}
	stopConsumer(t, consumer)
	select {
	case <-factoryCalled:
		t.Fatal("consumer retried resource creation after shutdown")
	default:
	}
	select {
	case err := <-consumer.Failure():
		t.Fatalf("consumer reported fatal failure during shutdown: %v", err)
	default:
	}
}

func TestConsumerStopReturnsSameRunErrorAfterCompletion(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	lagReader := NewMockLagReader(controller)
	observer := NewMockConsumerObserver(controller)
	observer.EXPECT().SetConsumerLag(gomock.Any()).AnyTimes()
	reader.EXPECT().FetchMessage(gomock.Any()).Return(kafkago.Message{Partition: commandPartitionCount}, nil).Times(1)
	reader.EXPECT().Close().Return(nil)
	writer.EXPECT().Close().Return(nil)
	lagReader.EXPECT().ReadLag(gomock.Any()).Return(int64(0), nil).AnyTimes()
	lagReader.EXPECT().Close()
	consumer := newTestConsumer(
		t, reader, writer, NewMockCommandCreator(controller),
		observer, lagReader,
	)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-consumer.Failure():
		if err == nil || !strings.Contains(err.Error(), "unexpected partition") {
			t.Fatalf("consumer failure = %v, want unexpected partition error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("consumer did not report its run failure")
	}
	<-consumer.done

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 2 {
		if err := consumer.Stop(ctx); err == nil || !strings.Contains(err.Error(), "unexpected partition") {
			t.Fatalf("Stop() error = %v, want the completed consumer error", err)
		}
	}
}

func TestStopDrainsCurrentMessageAndPreservesPartitionOrder(t *testing.T) {
	controller := gomock.NewController(t)
	reader := NewMockMessageReader(controller)
	writer := NewMockMessageWriter(controller)
	create := NewMockCommandCreator(controller)
	observer := NewMockConsumerObserver(controller)
	lagReader := NewMockLagReader(controller)
	observer.EXPECT().SetConsumerLag(gomock.Any()).AnyTimes()
	first := validCommandMessage(0, 0)
	second := validCommandMessage(0, 1)
	messages := make(chan kafkago.Message, 2)
	fetched := make(chan int64, 2)
	waiting := make(chan struct{})
	var waitingOnce sync.Once
	messages <- first
	messages <- second
	reader.EXPECT().FetchMessage(gomock.Any()).DoAndReturn(func(ctx context.Context) (kafkago.Message, error) {
		if len(messages) == 0 {
			waitingOnce.Do(func() { close(waiting) })
		}
		select {
		case message := <-messages:
			fetched <- message.Offset
			return message, nil
		case <-ctx.Done():
			return kafkago.Message{}, ctx.Err()
		}
	}).AnyTimes()
	reader.EXPECT().Close().Return(nil)
	writer.EXPECT().Close().Return(nil)
	lagReader.EXPECT().ReadLag(gomock.Any()).Return(int64(0), nil).AnyTimes()
	lagReader.EXPECT().Close()

	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var committedOffsets []int64
	var committedMu sync.Mutex
	reader.EXPECT().CommitMessages(gomock.Any(), first).DoAndReturn(
		func(context.Context, ...kafkago.Message) error {
			committedMu.Lock()
			committedOffsets = append(committedOffsets, first.Offset)
			committedMu.Unlock()
			return nil
		},
	)
	reader.EXPECT().CommitMessages(gomock.Any(), second).DoAndReturn(
		func(context.Context, ...kafkago.Message) error {
			committedMu.Lock()
			committedOffsets = append(committedOffsets, second.Offset)
			committedMu.Unlock()
			return nil
		},
	)
	var calls int
	var callsMu sync.Mutex
	create.EXPECT().CreateTripFromCommand(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, model.CreateTripCommand) (bool, error) {
			callsMu.Lock()
			calls++
			call := calls
			callsMu.Unlock()
			switch call {
			case 1:
				close(firstStarted)
				<-releaseFirst
			case 2:
				close(secondStarted)
			}
			return false, nil
		},
	).Times(2)
	observer.EXPECT().CommandConsumed(gomock.Any(), "ok").Times(2)
	consumer := newTestConsumer(t, reader, writer, create, observer, lagReader)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	<-firstStarted
	<-fetched
	<-fetched
	<-waiting
	stopDone := make(chan error, 1)
	go func() {
		stopDone <- stopConsumerWithTimeout(consumer, time.Second)
	}()
	close(releaseFirst)
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("second message in partition was not processed during shutdown")
	}
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("consumer did not stop after draining queued messages")
	}
	committedMu.Lock()
	defer committedMu.Unlock()
	if !reflect.DeepEqual(committedOffsets, []int64{0, 1}) {
		t.Fatalf("committed offsets = %v, want [0 1]", committedOffsets)
	}
}

func setupFailedRun(t *testing.T, reader *MockMessageReader, writer *MockMessageWriter, lagReader *MockLagReader, message kafkago.Message, publishErr error) {
	t.Helper()
	fetchCalls := 0
	reader.EXPECT().FetchMessage(gomock.Any()).DoAndReturn(func(ctx context.Context) (kafkago.Message, error) {
		fetchCalls++
		if fetchCalls == 1 {
			return message, nil
		}
		<-ctx.Done()
		return kafkago.Message{}, ctx.Err()
	}).AnyTimes()
	writer.EXPECT().WriteMessages(gomock.Any(), gomock.Any()).Return(publishErr)
	reader.EXPECT().Close().Return(nil)
	writer.EXPECT().Close().Return(nil)
	lagReader.EXPECT().ReadLag(gomock.Any()).Return(int64(0), nil).AnyTimes()
	lagReader.EXPECT().Close()
}

func newBlockingReader(controller *gomock.Controller) *MockMessageReader {
	reader := NewMockMessageReader(controller)
	reader.EXPECT().FetchMessage(gomock.Any()).DoAndReturn(func(ctx context.Context) (kafkago.Message, error) {
		<-ctx.Done()
		return kafkago.Message{}, ctx.Err()
	}).AnyTimes()
	reader.EXPECT().Close().Return(nil)
	return reader
}

func newBlockingLagReader(controller *gomock.Controller) *MockLagReader {
	reader := NewMockLagReader(controller)
	reader.EXPECT().ReadLag(gomock.Any()).Return(int64(0), nil).AnyTimes()
	reader.EXPECT().Close()
	return reader
}

func newTestConsumer(
	t *testing.T,
	reader MessageReader,
	writer MessageWriter,
	create CommandCreator,
	observer ConsumerObserver,
	lagReader LagReader,
	newResources ...ResourceFactory,
) *Consumer {
	t.Helper()
	consumer, err := New(
		Config{Topic: commandTopic, DLQTopic: commandTopic + ".dlq", RequestTimeout: 20 * time.Millisecond},
		reader,
		writer,
		create,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		noop.NewTracerProvider().Tracer("test"),
		propagation.TraceContext{},
		observer,
		lagReader,
		newResources...,
	)
	if err != nil {
		t.Fatal(err)
	}
	return consumer
}

func stopConsumer(t *testing.T, consumer *Consumer) {
	t.Helper()
	if err := stopConsumerWithTimeout(consumer, time.Second); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}

func stopConsumerWithTimeout(consumer *Consumer, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return consumer.Stop(ctx)
}

func validCommandMessage(partition int, offset int64) kafkago.Message {
	return kafkago.Message{
		Topic: commandTopic, Partition: partition, Offset: offset,
		Key:   []byte("33333333-3333-4333-8333-333333333333"),
		Value: []byte(validCommandJSON),
	}
}

const validCommandJSON = `{
			"command_id":"11111111-1111-4111-8111-111111111111",
			"user_id":"22222222-2222-4222-8222-222222222222",
			"driver_id":"33333333-3333-4333-8333-333333333333",
			"start_point":{"latitude":59.9,"longitude":30.3},
			"end_point":{"latitude":59.8,"longitude":30.4},
			"price":1450,
			"issued_at":"2026-12-10T12:00:00Z"
		}`

var (
	_ MessageReader  = (*MockMessageReader)(nil)
	_ MessageWriter  = (*MockMessageWriter)(nil)
	_ CommandCreator = (*MockCommandCreator)(nil)
	_ LagReader      = (*MockLagReader)(nil)
)
