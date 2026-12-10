package middleware_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/poiuyttq/tripgo/internal/http/middleware"
)

type requestMetrics struct {
	started  int
	finished int
	method   string
	route    string
	status   int
	duration time.Duration
}

func (m *requestMetrics) RequestStarted(_ context.Context, method, route string) {
	m.started++
	m.method = method
	m.route = route
}

func (m *requestMetrics) RequestFinished(_ context.Context, method, route string, status int, duration time.Duration) {
	m.finished++
	m.method = method
	m.route = route
	m.status = status
	m.duration = duration
}

func TestMetricsFinishesPanickedRequestAsInternalServerError(t *testing.T) {
	metrics := &requestMetrics{}
	handler := middleware.Metrics(metrics, func(*http.Request) string {
		return "/api/v1/trips/{tripId}"
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("handler failed")
	}))

	var recovered any
	func() {
		defer func() {
			recovered = recover()
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/trips/id", nil))
	}()

	if recovered != "handler failed" {
		t.Fatalf("panic = %v, want handler failed to continue to outer recovery middleware", recovered)
	}
	if metrics.started != 1 || metrics.finished != 1 {
		t.Fatalf("started/finished = %d/%d, want 1/1", metrics.started, metrics.finished)
	}
	if metrics.method != http.MethodGet || metrics.route != "/api/v1/trips/{tripId}" {
		t.Fatalf("labels = %s %s, want GET /api/v1/trips/{tripId}", metrics.method, metrics.route)
	}
	if metrics.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", metrics.status, http.StatusInternalServerError)
	}
	if metrics.duration <= 0 {
		t.Fatalf("duration = %s, want a positive duration", metrics.duration)
	}
}

func TestMiddlewareChainRecoversPanicAndReportsIt(t *testing.T) {
	metrics := &requestMetrics{}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown tracer provider: %v", err)
		}
	})
	routeFor := func(*http.Request) string { return "/panic" }
	var handler http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("handler failed")
	})
	handler = middleware.Metrics(metrics, routeFor)(handler)
	handler = middleware.Logging(logger, routeFor)(handler)
	handler = middleware.Tracing(provider, propagation.TraceContext{}, routeFor)(handler)
	handler = middleware.Recover(logger)(handler)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/panic", nil))

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
	}
	if metrics.status != http.StatusInternalServerError {
		t.Fatalf("metric status = %d, want %d", metrics.status, http.StatusInternalServerError)
	}
	if !strings.Contains(logs.String(), `"status":500`) || !strings.Contains(logs.String(), `"msg":"panic recovered"`) {
		t.Fatalf("logs do not contain the completed 500 request and recovered panic: %s", logs.String())
	}
	endedSpans := spans.Ended()
	if len(endedSpans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(endedSpans))
	}
	if endedSpans[0].Name() != "GET /panic" || endedSpans[0].Status().Code != codes.Error {
		t.Fatalf("span = %q with status %v, want GET /panic with error status", endedSpans[0].Name(), endedSpans[0].Status().Code)
	}
}
