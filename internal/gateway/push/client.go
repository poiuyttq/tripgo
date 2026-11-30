package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const requestPath = "/api/v1/push"

type Client struct {
	endpoint string
	client   *http.Client
	tracer   trace.Tracer
}

type request struct {
	RequestID   string            `json:"request_id"`
	RecipientID string            `json:"recipient_id"`
	Kind        string            `json:"kind"`
	Data        map[string]string `json:"data"`
}

type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("Push Service returned HTTP %d", e.StatusCode)
}

func NewClient(baseURL string, timeout time.Duration, tracer trace.Tracer) (*Client, error) {
	parsed, err := url.ParseRequestURI(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse Push Service URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("push service URL must be an absolute HTTP URL")
	}
	if timeout <= 0 {
		return nil, errors.New("push service timeout must be positive")
	}
	if tracer == nil {
		return nil, errors.New("push service tracer is required")
	}

	return &Client{
		endpoint: strings.TrimRight(baseURL, "/") + requestPath,
		client:   &http.Client{Timeout: timeout},
		tracer:   tracer,
	}, nil
}

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID string) (err error) {
	ctx, span := c.tracer.Start(ctx, "POST /api/v1/push", trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()

	payload := request{
		RequestID:   uuid.NewString(),
		RecipientID: driverID,
		Kind:        "REQUEST_POSITION",
		Data:        map[string]string{"trip_id": tripID},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		err = fmt.Errorf("encode Push Service request: %w", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "encode request")
		return err
	}

	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		err = fmt.Errorf("create Push Service request: %w", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "create request")
		return err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(httpRequest.Header))

	response, err := c.client.Do(httpRequest)
	if err != nil {
		err = fmt.Errorf("call Push Service: %w", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "transport error")
		return err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	_, readErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if readErr != nil {
		err = fmt.Errorf("read Push Service response: %w", readErr)
		span.RecordError(err)
		span.SetStatus(codes.Error, "read response")
		return err
	}
	if closeErr != nil {
		err = fmt.Errorf("close Push Service response: %w", closeErr)
		span.RecordError(err)
		span.SetStatus(codes.Error, "close response")
		return err
	}
	if response.StatusCode != http.StatusAccepted {
		err = &StatusError{StatusCode: response.StatusCode}
		span.RecordError(err)
		span.SetStatus(codes.Error, http.StatusText(response.StatusCode))
		return err
	}
	return nil
}

func (c *Client) Close() {
	c.client.CloseIdleConnections()
}
