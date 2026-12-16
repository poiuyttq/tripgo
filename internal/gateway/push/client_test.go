package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestRequestPositionSendsContractPayload(t *testing.T) {
	t.Parallel()

	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
	})
	parentCtx, parentSpan := provider.Tracer("test").Start(context.Background(), "parent")
	parentSpanContext := trace.SpanContextFromContext(parentCtx)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Helper()
		if r.Method != http.MethodPost || r.URL.Path != requestPath {
			t.Errorf("request = %s %s, want POST %s", r.Method, r.URL.Path, requestPath)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		propagated := trace.SpanContextFromContext(
			propagation.TraceContext{}.Extract(context.Background(), propagation.HeaderCarrier(r.Header)),
		)
		if !propagated.IsValid() || propagated.TraceID() != parentSpanContext.TraceID() {
			t.Errorf("traceparent = %q, want valid context for trace %s", r.Header.Get("traceparent"), parentSpanContext.TraceID())
		}
		var got request
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request payload: %v", err)
		}
		if got.RequestID == "" || got.RecipientID != "driver-123" || got.Kind != "REQUEST_POSITION" || got.Data["trip_id"] != "trip-456" {
			t.Errorf("request payload = %+v, want request ID, driver-123, REQUEST_POSITION, trip-456", got)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	client, err := NewClient(server.URL, time.Second, provider.Tracer("client"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)

	if err := client.RequestPosition(parentCtx, "driver-123", "trip-456"); err != nil {
		t.Fatalf("RequestPosition() error = %v", err)
	}
	parentSpan.End()
}

func TestRequestPositionRequiresAcceptedStatus(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()

			client, err := NewClient(server.URL, time.Second, noop.NewTracerProvider().Tracer("test"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)

			err = client.RequestPosition(context.Background(), "driver-123", "trip-456")
			var statusErr *StatusError
			if !errors.As(err, &statusErr) || statusErr.StatusCode != status {
				t.Fatalf("RequestPosition() error = %v, want StatusError(%d)", err, status)
			}
		})
	}
}

func TestRequestPositionClosesResponseBody(t *testing.T) {
	t.Parallel()

	body := &closeTracker{Reader: bytes.NewReader(nil)}
	client, err := NewClient("http://push.test", time.Second, noop.NewTracerProvider().Tracer("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	client.client.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusAccepted,
			Header:     make(http.Header),
			Body:       body,
			Request:    r,
		}, nil
	})

	if err := client.RequestPosition(context.Background(), "driver-123", "trip-456"); err != nil {
		t.Fatalf("RequestPosition() error = %v", err)
	}
	if !body.closed {
		t.Fatal("response body was not closed")
	}
}

func TestRequestPositionReturnsTransportError(t *testing.T) {
	t.Parallel()

	transportErr := errors.New("connection failed")
	client, err := NewClient("http://push.test", time.Second, noop.NewTracerProvider().Tracer("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	client.client.Transport = roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, transportErr
	})

	if err := client.RequestPosition(context.Background(), "driver-123", "trip-456"); !errors.Is(err, transportErr) {
		t.Fatalf("RequestPosition() error = %v, want wrapped transport error", err)
	}
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (b *closeTracker) Close() error {
	b.closed = true
	return nil
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
