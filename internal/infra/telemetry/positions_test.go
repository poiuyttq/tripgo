package telemetry_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	collectormetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/poiuyttq/tripgo/internal/config"
	"github.com/poiuyttq/tripgo/internal/infra/telemetry"
)

func TestPositionMetricsExportNamesTypesAndAttributes(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_HEADERS", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_TRACES_SAMPLER", "parentbased_always_on")
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "")

	metricsRequests := make(chan *collectormetricspb.ExportMetricsServiceRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/metrics" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read metrics request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var request collectormetricspb.ExportMetricsServiceRequest
			if err := proto.Unmarshal(body, &request); err != nil {
				t.Errorf("decode metrics request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			metricsRequests <- &request
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)

	instrumentation, err := telemetry.New(context.Background(), config.Config{LogLevel: "error"}, "test")
	if err != nil {
		t.Fatalf("create telemetry: %v", err)
	}
	instrumentation.PositionSaved(context.Background())
	instrumentation.SetActiveTripsCount(3)
	instrumentation.TripCreated(context.Background(), "trip-created")
	instrumentation.TripCompleted(context.Background(), "trip-completed")
	instrumentation.StaleCheck(context.Background(), "queued")
	instrumentation.StaleCheck(context.Background(), "duplicate")
	instrumentation.StaleCheck(context.Background(), "dropped")
	instrumentation.PositionQueueChanged(context.Background(), 3)
	instrumentation.PositionQueueChanged(context.Background(), -1)
	instrumentation.PositionWorkersChanged(context.Background(), 2)
	instrumentation.PositionWorkersChanged(context.Background(), -1)
	instrumentation.PositionRequest(context.Background(), "success", 25*time.Millisecond)
	instrumentation.PositionRequest(context.Background(), "error", 50*time.Millisecond)
	instrumentation.PositionRequest(context.Background(), "dropped", 0)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := instrumentation.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown telemetry: %v", err)
	}

	var request *collectormetricspb.ExportMetricsServiceRequest
	select {
	case request = <-metricsRequests:
	case <-time.After(5 * time.Second):
		t.Fatal("metrics exporter did not send its final batch")
	}

	metrics := map[string]*metricspb.Metric{}
	for _, resourceMetrics := range request.GetResourceMetrics() {
		for _, scopeMetrics := range resourceMetrics.GetScopeMetrics() {
			for _, exportedMetric := range scopeMetrics.GetMetrics() {
				metrics[exportedMetric.GetName()] = exportedMetric
			}
		}
	}
	for _, name := range []string{
		"tripgo.trips.created",
		"tripgo.trips.completed",
		"tripgo.trips.active",
		"tripgo.positions.saved",
		"tripgo.stale_checks",
		"tripgo.position_requests.queue.size",
		"tripgo.position_requests.workers.active",
		"tripgo.position_requests",
		"tripgo.position_requests.duration",
	} {
		if metrics[name] == nil {
			t.Fatalf("exported metrics missing %q", name)
		}
	}
	if metrics["tripgo.positions.saved"].GetSum() == nil {
		t.Fatal("tripgo.positions.saved is not exported as a counter")
	}
	if metrics["tripgo.stale_checks"].GetSum() == nil {
		t.Fatal("tripgo.stale_checks is not exported as a counter")
	}
	if metrics["tripgo.position_requests"].GetSum() == nil {
		t.Fatal("tripgo.position_requests is not exported as a counter")
	}
	activeTripsGauge := metrics["tripgo.trips.active"].GetGauge()
	if activeTripsGauge == nil || len(activeTripsGauge.GetDataPoints()) != 1 {
		t.Fatal("active trips metric has no single gauge data point")
	}
	if got := activeTripsGauge.GetDataPoints()[0].GetAsInt(); got != 3 {
		t.Errorf("active trips gauge = %d, want 3", got)
	}
	queueGauge := metrics["tripgo.position_requests.queue.size"].GetGauge()
	if queueGauge == nil || len(queueGauge.GetDataPoints()) != 1 {
		t.Fatal("queue size metric has no single gauge data point")
	}
	if got := queueGauge.GetDataPoints()[0].GetAsInt(); got != 2 {
		t.Errorf("queue size gauge = %d, want 2", got)
	}
	workersGauge := metrics["tripgo.position_requests.workers.active"].GetGauge()
	if workersGauge == nil || len(workersGauge.GetDataPoints()) != 1 {
		t.Fatal("active workers metric has no single gauge data point")
	}
	if got := workersGauge.GetDataPoints()[0].GetAsInt(); got != 1 {
		t.Errorf("active workers gauge = %d, want 1", got)
	}
	durationHistogram := metrics["tripgo.position_requests.duration"].GetHistogram()
	if durationHistogram == nil {
		t.Error("tripgo.position_requests.duration is not exported as a histogram")
		return
	}

	assertMetricResult(t, metrics["tripgo.stale_checks"].GetSum().GetDataPoints(), "queued")
	assertMetricResult(t, metrics["tripgo.stale_checks"].GetSum().GetDataPoints(), "duplicate")
	assertMetricResult(t, metrics["tripgo.stale_checks"].GetSum().GetDataPoints(), "dropped")
	assertMetricResult(t, metrics["tripgo.position_requests"].GetSum().GetDataPoints(), "success")
	assertMetricResult(t, metrics["tripgo.position_requests"].GetSum().GetDataPoints(), "error")
	assertMetricResult(t, metrics["tripgo.position_requests"].GetSum().GetDataPoints(), "dropped")
	assertMetricResult(t, durationHistogram.GetDataPoints(), "success")
	assertMetricResult(t, durationHistogram.GetDataPoints(), "error")
	if got := metrics["tripgo.position_requests.duration"].GetUnit(); got != "s" {
		t.Errorf("duration histogram unit = %q, want s", got)
	}
}

type metricDataPoint interface {
	GetAttributes() []*commonpb.KeyValue
}

func assertMetricResult[T metricDataPoint](t *testing.T, dataPoints []T, want string) {
	t.Helper()
	for _, dataPoint := range dataPoints {
		for _, attribute := range dataPoint.GetAttributes() {
			if attribute.GetKey() == "result" && attribute.GetValue().GetStringValue() == want {
				return
			}
		}
	}
	t.Errorf("metric data points do not include result=%q", want)
}
