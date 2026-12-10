package positions

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/poiuyttq/tripgo/internal/model"
)

const (
	testTripID     = "trip-1"
	testDriverID   = "driver-1"
	resultEnqueued = "queued"
)

func TestTryEnqueueDeduplicatesAndDropsAtCapacity(t *testing.T) {
	t.Parallel()

	worker := newTestWorker(t, Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1}, nil, nil, nil)

	first := task{tripID: testTripID}
	result, queued := worker.tryEnqueue(context.Background(), first)
	if result != resultEnqueued || !queued {
		t.Fatalf("first tryEnqueue() = (%q, %t), want (%s, true)", result, queued, resultEnqueued)
	}
	result, queued = worker.tryEnqueue(context.Background(), first)
	if result != "duplicate" || queued {
		t.Fatalf("duplicate tryEnqueue() = (%q, %t), want (duplicate, false)", result, queued)
	}
	result, queued = worker.tryEnqueue(context.Background(), task{tripID: "trip-2"})
	if result != "dropped" || queued {
		t.Fatalf("full queue tryEnqueue() = (%q, %t), want (dropped, false)", result, queued)
	}
	if got := len(worker.queue); got != 1 {
		t.Fatalf("queue length = %d, want 1", got)
	}
}

func TestTryEnqueueDeduplicatesInFlightTrip(t *testing.T) {
	t.Parallel()

	push := &blockingPush{started: make(chan string, 1), release: make(chan struct{}, 1)}
	worker := newTestWorker(t, Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1}, nil, push, nil)
	item := task{tripID: testTripID, driverID: testDriverID}
	if result, queued := worker.tryEnqueue(context.Background(), item); result != resultEnqueued || !queued {
		t.Fatalf("tryEnqueue() = (%q, %t), want (%s, true)", result, queued, resultEnqueued)
	}
	done := make(chan struct{})
	go func() {
		worker.process(context.Background(), <-worker.queue)
		close(done)
	}()
	select {
	case <-push.started:
	case <-time.After(2 * time.Second):
		t.Fatal("position request did not start")
	}

	if result, queued := worker.tryEnqueue(context.Background(), item); result != "duplicate" || queued {
		t.Fatalf("in-flight tryEnqueue() = (%q, %t), want (duplicate, false)", result, queued)
	}
	push.release <- struct{}{}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("position request did not finish")
	}
	if result, queued := worker.tryEnqueue(context.Background(), item); result != resultEnqueued || !queued {
		t.Fatalf("tryEnqueue() after completion = (%q, %t), want (%s, true)", result, queued, resultEnqueued)
	}
}

func TestCancelTripSkipsQueuedRequest(t *testing.T) {
	t.Parallel()

	push := &testPush{}
	metrics := &testObserver{}
	worker := newTestWorker(t, Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1}, nil, push, metrics)
	item := task{tripID: testTripID, driverID: testDriverID}
	if result, queued := worker.tryEnqueue(context.Background(), item); result != resultEnqueued || !queued {
		t.Fatalf("tryEnqueue() = (%q, %t), want (%s, true)", result, queued, resultEnqueued)
	}

	worker.CancelTrip(item.tripID)
	worker.process(context.Background(), item)

	if got := push.calls.Load(); got != 0 {
		t.Fatalf("Push calls = %d, want 0", got)
	}
	if got := metrics.dropped.Load(); got != 1 {
		t.Fatalf("dropped request metric count = %d, want 1", got)
	}
}

func TestWorkerRequestSpanLinksToScannerSpan(t *testing.T) {
	t.Parallel()

	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exporter)))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown tracer provider: %v", err)
		}
	})
	repository := &testStaleRepository{trips: []model.StaleTrip{{ID: testTripID, DriverID: testDriverID}}}
	worker := newTestWorker(t,
		Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1},
		repository,
		&testPush{},
		&testObserver{},
	)
	worker.tracer = provider.Tracer("test")

	scanContext, tickSpan := worker.tracer.Start(context.Background(), "scanner tick")
	worker.scan(scanContext)
	tickSpan.End()
	worker.process(context.Background(), <-worker.queue)

	var scanSpan trace.SpanContext
	var requestLinks []sdktrace.Link
	for _, span := range exporter.GetSpans() {
		switch span.Name {
		case "positions.scan":
			scanSpan = span.SpanContext
		case "positions.request":
			requestLinks = span.Links
		}
	}
	if !scanSpan.IsValid() {
		t.Fatal("scanner span was not exported")
	}
	if len(requestLinks) != 1 ||
		requestLinks[0].SpanContext.TraceID() != scanSpan.TraceID() ||
		requestLinks[0].SpanContext.SpanID() != scanSpan.SpanID() {
		t.Fatalf("request span links = %+v, want one link to scanner span %v", requestLinks, scanSpan)
	}
}

func TestWorkerPoolBoundsConcurrencyAndContinuesAfterErrors(t *testing.T) {
	t.Parallel()

	trips := []model.StaleTrip{
		{ID: testTripID, DriverID: testDriverID},
		{ID: "trip-2", DriverID: "driver-2"},
		{ID: "trip-3", DriverID: "driver-3"},
		{ID: "trip-4", DriverID: "driver-4"},
	}
	repository := &testStaleRepository{trips: trips}
	push := &blockingPush{
		started: make(chan string, len(trips)),
		release: make(chan struct{}, len(trips)),
	}
	metrics := &testObserver{}
	ticker := &testTicker{ticks: make(chan time.Time, 1), stopped: make(chan struct{})}
	worker := newTestWorker(t, Config{
		CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 2, QueueSize: len(trips),
	}, repository, push, metrics, func(time.Duration) Ticker { return ticker })
	if err := worker.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ticker.ticks <- time.Now()

	for range 2 {
		select {
		case <-push.started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for workers to start")
		}
	}
	for range len(trips) {
		push.release <- struct{}{}
	}
	for range len(trips) - 2 {
		select {
		case <-push.started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker pool stopped after a request error")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := worker.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if got := push.calls.Load(); got != int64(len(trips)) {
		t.Fatalf("Push calls = %d, want %d", got, len(trips))
	}
	if got := push.maxActive.Load(); got > 2 {
		t.Fatalf("maximum concurrent requests = %d, want at most 2", got)
	}
	select {
	case <-ticker.stopped:
	default:
		t.Fatal("scanner ticker was not stopped")
	}
	if got := metrics.errors.Load(); got != 1 {
		t.Fatalf("error request metric count = %d, want 1", got)
	}
}

func TestStopTimeoutCancelsWorkersAndScannerExitsWhenRepositoryReturns(t *testing.T) {
	t.Parallel()

	repository := &blockingStaleRepository{started: make(chan struct{}), release: make(chan struct{})}
	ticker := &testTicker{ticks: make(chan time.Time, 1), stopped: make(chan struct{})}
	worker := newTestWorker(t,
		Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1},
		repository,
		&testPush{},
		nil,
		func(time.Duration) Ticker { return ticker },
	)
	if err := worker.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ticker.ticks <- time.Now()
	select {
	case <-repository.started:
	case <-time.After(2 * time.Second):
		t.Fatal("scanner did not start its repository query")
	}

	stopCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := worker.Stop(stopCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop() error = %v, want context cancellation", err)
	}
	close(repository.release)
	for name, done := range map[string]<-chan struct{}{
		"scanner": worker.scanDone,
		"workers": worker.workersDone,
	} {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not exit after cancellation", name)
		}
	}
	if err := worker.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() after scanner and workers exited = %v, want nil", err)
	}
}

func TestStartContextCancellationStopsScannerAndWorkers(t *testing.T) {
	t.Parallel()

	ticker := &testTicker{ticks: make(chan time.Time, 1), stopped: make(chan struct{})}
	worker := newTestWorker(t,
		Config{CheckInterval: time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: 1, QueueSize: 1},
		nil,
		nil,
		nil,
		func(time.Duration) Ticker { return ticker },
	)
	ctx, cancel := context.WithCancel(context.Background())
	if err := worker.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start() error = %v", err)
	}
	cancel()

	for name, done := range map[string]<-chan struct{}{
		"scanner": worker.scanDone,
		"workers": worker.workersDone,
	} {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not exit after Start context cancellation", name)
		}
	}
	select {
	case <-ticker.stopped:
	default:
		t.Fatal("scanner ticker was not stopped")
	}
}

func newTestWorker(t *testing.T, cfg Config, repository staleTripRepository, push pushGateway, metrics observer, tickerFactory ...TickerFactory) *Worker {
	t.Helper()
	if repository == nil {
		repository = &testStaleRepository{}
	}
	if push == nil {
		push = &testPush{}
	}
	if metrics == nil {
		metrics = &testObserver{}
	}
	factory := TickerFactory(nil)
	if len(tickerFactory) > 0 {
		factory = tickerFactory[0]
	}
	worker, err := New(cfg, repository, push, slog.New(slog.NewTextHandler(io.Discard, nil)), metrics, noop.NewTracerProvider().Tracer("test"), factory)
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

type testStaleRepository struct {
	trips []model.StaleTrip
}

func (r *testStaleRepository) ListStaleTrips(context.Context, time.Duration) ([]model.StaleTrip, error) {
	return r.trips, nil
}

type blockingStaleRepository struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingStaleRepository) ListStaleTrips(context.Context, time.Duration) ([]model.StaleTrip, error) {
	close(r.started)
	<-r.release
	return nil, nil
}

type testPush struct {
	calls atomic.Int64
}

func (p *testPush) RequestPosition(context.Context, string, string) error {
	p.calls.Add(1)
	return nil
}

type blockingPush struct {
	started   chan string
	release   chan struct{}
	calls     atomic.Int64
	active    atomic.Int64
	maxActive atomic.Int64
}

func (p *blockingPush) RequestPosition(_ context.Context, _, tripID string) error {
	p.calls.Add(1)
	active := p.active.Add(1)
	for {
		maxActive := p.maxActive.Load()
		if active <= maxActive || p.maxActive.CompareAndSwap(maxActive, active) {
			break
		}
	}
	p.started <- tripID
	<-p.release
	p.active.Add(-1)
	if tripID == testTripID {
		return errors.New("temporary Push Service failure")
	}
	return nil
}

type testObserver struct {
	dropped atomic.Int64
	errors  atomic.Int64
}

func (o *testObserver) StaleCheck(context.Context, string) {}

func (o *testObserver) PositionQueueChanged(context.Context, int) {}

func (o *testObserver) PositionWorkersChanged(context.Context, int) {}

func (o *testObserver) PositionRequest(_ context.Context, result string, _ time.Duration) {
	switch result {
	case "dropped":
		o.dropped.Add(1)
	case "error":
		o.errors.Add(1)
	}
}

type testTicker struct {
	ticks   chan time.Time
	stopped chan struct{}
	once    sync.Once
}

func (t *testTicker) C() <-chan time.Time {
	return t.ticks
}

func (t *testTicker) Stop() {
	t.once.Do(func() { close(t.stopped) })
}
