package config_test

import (
	"testing"
	"time"

	"github.com/poiuyttq/tripgo/internal/config"
)

const (
	positionCheckInterval = "POSITION_CHECK_INTERVAL"
	positionStaleAfter    = "POSITION_STALE_AFTER"
	positionWorkers       = "POSITION_WORKERS"
	positionQueueSize     = "POSITION_QUEUE_SIZE"
	pushGRPCAddr          = "PUSH_GRPC_ADDR"
	pushRequestTimeout    = "PUSH_REQUEST_TIMEOUT"
	brokerBrokers         = "BROKER_BROKERS"
	brokerRequestTimeout  = "BROKER_REQUEST_TIMEOUT"
	negativeDuration      = "-1s"
)

func TestLoadLab4Configuration(t *testing.T) {
	setBaseEnvironment(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.PositionCheckInterval != 30*time.Second {
		t.Errorf("PositionCheckInterval = %s, want 30s", cfg.PositionCheckInterval)
	}
	if cfg.PositionStaleAfter != time.Minute {
		t.Errorf("PositionStaleAfter = %s, want 60s", cfg.PositionStaleAfter)
	}
	if cfg.PositionWorkers != 4 {
		t.Errorf("PositionWorkers = %d, want 4", cfg.PositionWorkers)
	}
	if cfg.PositionQueueSize != 100 {
		t.Errorf("PositionQueueSize = %d, want 100", cfg.PositionQueueSize)
	}
	if cfg.GRPCAddr != ":9091" {
		t.Errorf("GRPCAddr = %q, want :9091", cfg.GRPCAddr)
	}
	if cfg.PushGRPCAddr != "localhost:9095" {
		t.Errorf("PushGRPCAddr = %q, want localhost:9095", cfg.PushGRPCAddr)
	}
	if len(cfg.BrokerBrokers) != 2 || cfg.BrokerBrokers[0] != "localhost:19092" || cfg.BrokerBrokers[1] != "localhost:19093" {
		t.Errorf("BrokerBrokers = %v, want [localhost:19092 localhost:19093]", cfg.BrokerBrokers)
	}
	if cfg.BrokerRequestTimeout != 5*time.Second {
		t.Errorf("BrokerRequestTimeout = %s, want 5s", cfg.BrokerRequestTimeout)
	}
	if cfg.TripEventsTopic != "trip.events.v1" || cfg.TripCommandsTopic != "trip.commands.v1" || cfg.TripCommandsDLQTopic != "trip.commands.v1.dlq" || cfg.ConsumerGroup != "trip-service" {
		t.Errorf("unexpected Kafka configuration: %+v", cfg)
	}
	if cfg.PushRequestTimeout != time.Second {
		t.Errorf("PushRequestTimeout = %s, want 1s", cfg.PushRequestTimeout)
	}
}

func TestLoadRejectsInvalidLab3Configuration(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "zero scanner interval", key: positionCheckInterval, value: "0s"},
		{name: "negative stale threshold", key: positionStaleAfter, value: negativeDuration},
		{name: "non-positive worker count", key: positionWorkers, value: "0"},
		{name: "invalid queue size", key: positionQueueSize, value: "many"},
		{name: "zero push timeout", key: pushRequestTimeout, value: "0s"},
		{name: "empty broker address", key: brokerBrokers, value: "localhost:19092, "},
		{name: "zero broker timeout", key: brokerRequestTimeout, value: "0s"},
		{name: "zero shutdown timeout", key: "SHUTDOWN_TIMEOUT", value: "0s"},
		{name: "negative database query timeout", key: "DATABASE_QUERY_TIMEOUT", value: negativeDuration},
		{name: "zero database connect timeout", key: "DATABASE_CONNECT_TIMEOUT", value: "0s"},
		{name: "negative database connection lifetime", key: "DATABASE_MAX_CONN_LIFETIME", value: "-1m"},
		{name: "zero read timeout", key: "READ_TIMEOUT", value: "0s"},
		{name: "negative read header timeout", key: "READ_HEADER_TIMEOUT", value: negativeDuration},
		{name: "zero write timeout", key: "WRITE_TIMEOUT", value: "0s"},
		{name: "negative idle timeout", key: "IDLE_TIMEOUT", value: negativeDuration},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setBaseEnvironment(t)
			t.Setenv(tt.key, tt.value)
			if _, err := config.Load(); err == nil {
				t.Fatalf("Load() error = nil, want invalid %s to be rejected", tt.key)
			}
		})
	}
}

func TestLoadRequiresLab3Configuration(t *testing.T) {
	tests := []string{
		positionCheckInterval,
		positionStaleAfter,
		positionWorkers,
		positionQueueSize,
		pushGRPCAddr,
		pushRequestTimeout,
		"GRPC_ADDR",
		brokerBrokers,
		brokerRequestTimeout,
		"TRIP_EVENTS_TOPIC",
		"TRIP_COMMANDS_TOPIC",
		"TRIP_COMMANDS_DLQ_TOPIC",
		"CONSUMER_GROUP",
	}

	for _, key := range tests {
		t.Run(key, func(t *testing.T) {
			setBaseEnvironment(t)
			t.Setenv(key, "")
			if _, err := config.Load(); err == nil {
				t.Fatalf("Load() error = nil, want %s to be required", key)
			}
		})
	}
}

func setBaseEnvironment(t *testing.T) {
	t.Helper()
	values := map[string]string{
		"HTTP_ADDR":                  ":8080",
		"LOG_LEVEL":                  "info",
		"SHUTDOWN_TIMEOUT":           "10s",
		"DATABASE_URL":               "postgres://localhost:5432/tripgo?sslmode=disable",
		"DATABASE_MAX_CONNS":         "10",
		"DATABASE_MIN_CONNS":         "2",
		"DATABASE_MAX_CONN_LIFETIME": "30m",
		"DATABASE_CONNECT_TIMEOUT":   "5s",
		"DATABASE_QUERY_TIMEOUT":     "3s",
		"READ_TIMEOUT":               "5s",
		"READ_HEADER_TIMEOUT":        "5s",
		"WRITE_TIMEOUT":              "5s",
		"IDLE_TIMEOUT":               "30s",
		positionCheckInterval:        "30s",
		positionStaleAfter:           "60s",
		positionWorkers:              "4",
		positionQueueSize:            "100",
		"GRPC_ADDR":                  ":9091",
		pushGRPCAddr:                 "localhost:9095",
		"BROKER_BROKERS":             "localhost:19092,localhost:19093",
		"BROKER_REQUEST_TIMEOUT":     "5s",
		"TRIP_EVENTS_TOPIC":          "trip.events.v1",
		"TRIP_COMMANDS_TOPIC":        "trip.commands.v1",
		"TRIP_COMMANDS_DLQ_TOPIC":    "trip.commands.v1.dlq",
		"CONSUMER_GROUP":             "trip-service",
		pushRequestTimeout:           "1s",
	}
	for key, value := range values {
		t.Setenv(key, value)
	}
}
