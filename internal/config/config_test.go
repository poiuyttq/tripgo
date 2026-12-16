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
	pushHTTPURL           = "PUSH_HTTP_URL"
	pushRequestTimeout    = "PUSH_REQUEST_TIMEOUT"
	negativeDuration      = "-1s"
)

func TestLoadLab3Configuration(t *testing.T) {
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
	if cfg.PushHTTPURL != "http://localhost:8090" {
		t.Errorf("PushHTTPURL = %q, want http://localhost:8090", cfg.PushHTTPURL)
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
		{name: "invalid push URL scheme", key: pushHTTPURL, value: "ftp://localhost:8090"},
		{name: "missing push URL host", key: pushHTTPURL, value: "http:///push"},
		{name: "zero push timeout", key: pushRequestTimeout, value: "0s"},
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
		pushHTTPURL,
		pushRequestTimeout,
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
		pushHTTPURL:                  "http://localhost:8090",
		pushRequestTimeout:           "1s",
	}
	for key, value := range values {
		t.Setenv(key, value)
	}
}
