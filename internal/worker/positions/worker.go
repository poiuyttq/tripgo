package positions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/status"

	"github.com/poiuyttq/tripgo/internal/model"
)

type Config struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	RequestTimeout time.Duration
	Workers        int
	QueueSize      int
}

type staleTripRepository interface {
	ListStaleTrips(ctx context.Context, staleAfter time.Duration) ([]model.StaleTrip, error)
}

type pushGateway interface {
	RequestPosition(ctx context.Context, driverID, tripID string) error
}

type observer interface {
	StaleCheck(ctx context.Context, result string)
	PositionQueueChanged(ctx context.Context, delta int)
	PositionWorkersChanged(ctx context.Context, delta int)
	PositionRequest(ctx context.Context, result string, duration time.Duration)
}

type Ticker interface {
	C() <-chan time.Time
	Stop()
}

type TickerFactory func(time.Duration) Ticker

type task struct {
	tripID   string
	driverID string
	scanSpan trace.SpanContext
}

type Worker struct {
	config        Config
	trips         staleTripRepository
	push          pushGateway
	logger        *slog.Logger
	observer      observer
	tracer        trace.Tracer
	tickerFactory TickerFactory
	queue         chan task

	mu      sync.Mutex
	pending map[string]struct{}

	startMu     sync.Mutex
	started     bool
	scanCancel  context.CancelFunc
	poolCancel  context.CancelFunc
	scanDone    chan struct{}
	workersDone chan struct{}
	stopOnce    sync.Once
	closeOnce   sync.Once
	workers     sync.WaitGroup
}

func New(cfg Config, trips staleTripRepository, push pushGateway, logger *slog.Logger, metrics observer, tracer trace.Tracer, tickerFactory TickerFactory) (*Worker, error) {
	if cfg.CheckInterval <= 0 || cfg.StaleAfter <= 0 || cfg.RequestTimeout <= 0 {
		return nil, errors.New("position worker intervals and timeouts must be positive")
	}
	if cfg.Workers <= 0 || cfg.QueueSize <= 0 {
		return nil, errors.New("position worker count and queue size must be positive")
	}
	if trips == nil || push == nil || logger == nil || metrics == nil || tracer == nil {
		return nil, errors.New("position worker dependencies are required")
	}
	if tickerFactory == nil {
		tickerFactory = func(interval time.Duration) Ticker {
			return realTicker{ticker: time.NewTicker(interval)}
		}
	}
	return &Worker{
		config:        cfg,
		trips:         trips,
		push:          push,
		logger:        logger,
		observer:      metrics,
		tracer:        tracer,
		tickerFactory: tickerFactory,
		queue:         make(chan task, cfg.QueueSize),
		pending:       make(map[string]struct{}),
	}, nil
}

func (w *Worker) Start(ctx context.Context) error {
	w.startMu.Lock()
	defer w.startMu.Unlock()
	if w.started {
		return errors.New("position worker already started")
	}
	scannerCtx, scannerCancel := context.WithCancel(ctx)
	poolCtx, poolCancel := context.WithCancel(ctx)
	w.scanCancel = scannerCancel
	w.poolCancel = poolCancel
	w.scanDone = make(chan struct{})
	w.workersDone = make(chan struct{})
	w.started = true

	w.logger.InfoContext(ctx, "position scanner started", "interval", w.config.CheckInterval.String())
	w.logger.InfoContext(ctx, "position worker pool started", "workers", w.config.Workers, "queue_size", w.config.QueueSize)
	w.workers.Add(w.config.Workers)
	for range w.config.Workers {
		go w.runWorker(poolCtx)
	}
	go func() {
		defer close(w.scanDone)
		defer scannerCancel()
		w.runScanner(scannerCtx)
	}()
	go func() {
		defer poolCancel()
		w.workers.Wait()
		close(w.workersDone)
	}()
	return nil
}

func (w *Worker) Stop(ctx context.Context) error {
	w.startMu.Lock()
	started := w.started
	w.startMu.Unlock()
	if !started {
		return nil
	}

	w.stopOnce.Do(w.scanCancel)
	if !waitForShutdown(ctx, w.scanDone) {
		w.poolCancel()
		return fmt.Errorf("stop position scanner: %w", ctx.Err())
	}

	w.closeOnce.Do(func() { close(w.queue) })
	if !waitForShutdown(ctx, w.workersDone) {
		w.poolCancel()
		return fmt.Errorf("drain position worker pool: %w", ctx.Err())
	}
	w.poolCancel()
	w.logger.InfoContext(ctx, "position scanner stopped")
	w.logger.InfoContext(ctx, "position worker pool stopped")
	return nil
}

func waitForShutdown(ctx context.Context, done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}

func (w *Worker) CancelTrip(tripID string) {
	w.mu.Lock()
	delete(w.pending, tripID)
	w.mu.Unlock()
}

func (w *Worker) runScanner(ctx context.Context) {
	ticker := w.tickerFactory(w.config.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticker.C():
			if !ok {
				return
			}
			w.scan(ctx)
		}
	}
}

func (w *Worker) scan(ctx context.Context) {
	scanCtx, span := w.tracer.Start(ctx, "positions.scan")
	defer span.End()
	scanSpan := span.SpanContext()

	trips, err := w.trips.ListStaleTrips(scanCtx, w.config.StaleAfter)
	if err != nil {
		if ctx.Err() == nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "stale trip scan failed")
			w.logger.ErrorContext(scanCtx, "scan stale trips failed", "error", err)
		}
		return
	}

	for _, trip := range trips {
		if ctx.Err() != nil {
			return
		}
		result, queued := w.tryEnqueue(scanCtx, task{tripID: trip.ID, driverID: trip.DriverID, scanSpan: scanSpan})
		if result == "" {
			continue
		}
		w.observer.StaleCheck(scanCtx, result)
		if queued {
			continue
		}
		if result == "dropped" {
			w.observer.PositionRequest(scanCtx, "dropped", 0)
			w.logger.WarnContext(scanCtx, "stale trip dropped because position request queue is full", "trip_id", trip.ID)
		}
	}
}

func (w *Worker) tryEnqueue(ctx context.Context, item task) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.pending[item.tripID]; exists {
		return "duplicate", false
	}
	w.pending[item.tripID] = struct{}{}
	select {
	case w.queue <- item:
		w.observer.PositionQueueChanged(ctx, 1)
		return "queued", true
	default:
		delete(w.pending, item.tripID)
		return "dropped", false
	}
}

func (w *Worker) runWorker(ctx context.Context) {
	defer w.workers.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case item, ok := <-w.queue:
			if !ok {
				return
			}
			w.mu.Lock()
			w.observer.PositionQueueChanged(ctx, -1)
			w.mu.Unlock()
			w.process(ctx, item)
		}
	}
}

func (w *Worker) process(ctx context.Context, item task) {
	w.mu.Lock()
	_, isPending := w.pending[item.tripID]
	w.mu.Unlock()
	if !isPending {
		w.observer.PositionRequest(ctx, "dropped", 0)
		return
	}

	w.observer.PositionWorkersChanged(ctx, 1)
	defer func() {
		w.mu.Lock()
		delete(w.pending, item.tripID)
		w.mu.Unlock()
		w.observer.PositionWorkersChanged(ctx, -1)
	}()

	options := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer)}
	if item.scanSpan.IsValid() {
		options = append(options, trace.WithLinks(trace.Link{SpanContext: item.scanSpan}))
	}
	workCtx, span := w.tracer.Start(ctx, "positions.request", options...)
	defer span.End()

	requestCtx, cancel := context.WithTimeout(workCtx, w.config.RequestTimeout)
	defer cancel()
	startedAt := time.Now()
	err := w.push.RequestPosition(requestCtx, item.driverID, item.tripID)
	duration := time.Since(startedAt)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "Push Service request failed")
		w.observer.PositionRequest(workCtx, "error", duration)
		w.logger.WarnContext(workCtx, "Push Service position request failed", "trip_id", item.tripID, "grpc_code", status.Code(err).String(), "error", err)
		return
	}
	w.observer.PositionRequest(workCtx, "success", duration)
}

type realTicker struct {
	ticker *time.Ticker
}

func (t realTicker) C() <-chan time.Time {
	return t.ticker.C
}

func (t realTicker) Stop() {
	t.ticker.Stop()
}

var _ interface {
	Start(context.Context) error
	Stop(context.Context) error
	CancelTrip(string)
} = (*Worker)(nil)
