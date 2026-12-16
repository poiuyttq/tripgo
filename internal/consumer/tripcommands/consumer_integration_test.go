//go:build integration

package tripcommands_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/poiuyttq/tripgo/internal/consumer/tripcommands"
	"github.com/poiuyttq/tripgo/internal/infra/kafka"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/repository"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/create"
)

func TestCommandConsumerCreatesTripFromKafkaMessage(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	brokerList := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	if databaseURL == "" || brokerList[0] == "" {
		t.Skip("DATABASE_URL and BROKER_BROKERS are required for Kafka/PostgreSQL integration test")
	}
	for i := range brokerList {
		brokerList[i] = strings.TrimSpace(brokerList[i])
	}
	const requestTimeout = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("create PostgreSQL pool: %v", err)
	}
	t.Cleanup(pool.Close)
	pingCtx, pingCancel := context.WithTimeout(ctx, requestTimeout)
	err = pool.Ping(pingCtx)
	pingCancel()
	if err != nil {
		t.Fatalf("connect to PostgreSQL: %v", err)
	}
	commandID := ""
	t.Cleanup(func() {
		if commandID == "" {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM trips WHERE id = (SELECT trip_id FROM processed_commands WHERE command_id = $1)`, commandID); err != nil {
			t.Errorf("clean up created trip: %v", err)
		}
	})

	brokerAddr, err := net.ResolveTCPAddr("tcp", brokerList[0])
	if err != nil {
		t.Fatalf("resolve Kafka broker: %v", err)
	}
	adminTransport := &kafkago.Transport{}
	admin := &kafkago.Client{Addr: brokerAddr, Timeout: requestTimeout, Transport: adminTransport}
	t.Cleanup(adminTransport.CloseIdleConnections)
	suffix := uuid.NewString()
	topic := "trip.commands.integration." + suffix
	dlqTopic := topic + ".dlq"
	createTopics, err := admin.CreateTopics(ctx, &kafkago.CreateTopicsRequest{Topics: []kafkago.TopicConfig{
		{Topic: topic, NumPartitions: 3, ReplicationFactor: 1},
		{Topic: dlqTopic, NumPartitions: 3, ReplicationFactor: 1},
	}})
	if err != nil {
		t.Fatalf("create integration topics: %v", err)
	}
	for topicName, topicErr := range createTopics.Errors {
		if topicErr != nil {
			t.Fatalf("create topic %s: %v", topicName, topicErr)
		}
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cleanupCancel()
		if _, err := admin.DeleteTopics(cleanupCtx, &kafkago.DeleteTopicsRequest{Topics: []string{topic, dlqTopic}}); err != nil {
			t.Errorf("delete integration topics: %v", err)
		}
	})

	group := "trip-service-integration-" + suffix
	reader, err := kafka.NewCommandReader(brokerList, topic, group, requestTimeout)
	if err != nil {
		t.Fatalf("create command reader: %v", err)
	}
	writer, err := kafka.NewWriter(brokerList, requestTimeout)
	if err != nil {
		_ = reader.Close()
		t.Fatalf("create command writer: %v", err)
	}
	lagReader, err := kafka.NewGroupLagReader(brokerList, topic, group, requestTimeout)
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		t.Fatalf("create group lag reader: %v", err)
	}

	trips := repository.NewTripRepository(pool)
	history := repository.NewTripStatusHistoryRepository()
	commands := repository.NewProcessedCommandsRepository(pool)
	useCase := create.NewWithCommands(trips, history, transaction.New(pool), integrationObserver{}, commands)
	consumer, err := tripcommands.New(
		tripcommands.Config{Topic: topic, DLQTopic: dlqTopic, RequestTimeout: requestTimeout},
		reader,
		writer,
		useCase,
		slog.New(slog.NewTextHandler(os.Stderr, nil)),
		noop.NewTracerProvider().Tracer("integration"),
		propagation.TraceContext{},
		integrationObserver{},
		lagReader,
	)
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		t.Fatalf("create command consumer: %v", err)
	}
	if err := consumer.Start(ctx); err != nil {
		t.Fatalf("start command consumer: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), requestTimeout)
		defer stopCancel()
		if err := consumer.Stop(stopCtx); err != nil {
			t.Errorf("stop command consumer: %v", err)
		}
	})

	commandID = uuid.NewString()
	userID := uuid.NewString()
	driverID := uuid.NewString()
	messageBody, err := json.Marshal(map[string]any{
		"command_id": commandID,
		"user_id":    userID,
		"driver_id":  driverID,
		"start_point": map[string]float64{
			"latitude": 59.9398, "longitude": 30.3146,
		},
		"end_point": map[string]float64{
			"latitude": 59.9290, "longitude": 30.3626,
		},
		"price":     1450,
		"issued_at": time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("encode command: %v", err)
	}
	if err := writer.WriteMessages(ctx, kafkago.Message{
		Topic: topic,
		Key:   []byte(driverID),
		Value: messageBody,
		Headers: []kafkago.Header{
			{Key: "content-type", Value: []byte("application/json")},
		},
	}); err != nil {
		t.Fatalf("publish command to Kafka: %v", err)
	}

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, exists, err := trips.GetActiveByDriverID(ctx, driverID)
		if err != nil {
			t.Fatalf("query created trip: %v", err)
		}
		if exists {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("trip was not created from Kafka command before timeout: %v", ctx.Err())
		}
	}
	processed, err := commands.Exists(ctx, commandID)
	if err != nil {
		t.Fatalf("verify processed command: %v", err)
	}
	if !processed {
		t.Fatal("command was not recorded as processed")
	}
}

type integrationObserver struct{}

func (integrationObserver) TripCreated(context.Context, string)     {}
func (integrationObserver) CommandConsumed(context.Context, string) {}
func (integrationObserver) SetConsumerLag(int64)                    {}
