package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/poiuyttq/tripgo/internal/config"
	"github.com/poiuyttq/tripgo/internal/gateway/push"
	httpmiddleware "github.com/poiuyttq/tripgo/internal/http/middleware"
	servicehttp "github.com/poiuyttq/tripgo/internal/http/service"
	createhandler "github.com/poiuyttq/tripgo/internal/http/trip/create"
	finishhandler "github.com/poiuyttq/tripgo/internal/http/trip/finish"
	gethandler "github.com/poiuyttq/tripgo/internal/http/trip/get"
	createpositionhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/create"
	listpositionhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/list"
	"github.com/poiuyttq/tripgo/internal/httpserver"
	"github.com/poiuyttq/tripgo/internal/infra/postgres"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/infra/telemetry"
	"github.com/poiuyttq/tripgo/internal/repository"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/create"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/finish"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/get"
	createposition "github.com/poiuyttq/tripgo/internal/usecase/trip/positions/create"
	listpositions "github.com/poiuyttq/tripgo/internal/usecase/trip/positions/list"
	positionworker "github.com/poiuyttq/tripgo/internal/worker/positions"
)

type App struct {
	handler   http.Handler
	closePool func()
	telemetry *telemetry.Telemetry
	push      *push.Client
	positions *positionworker.Worker
}

func New(ctx context.Context, cfg config.Config, version string) (*App, error) {
	instrumentation, err := telemetry.New(ctx, cfg, version)
	if err != nil {
		return nil, err
	}

	pool, err := postgres.NewPool(ctx, cfg, instrumentation.PGXTracer())
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(err, instrumentation.Shutdown(shutdownCtx))
	}

	tripRepo := repository.NewTripRepository(pool)
	activeTrips, err := tripRepo.CountActiveTrips(ctx)
	if err != nil {
		pool.Close()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(fmt.Errorf("load active trip count: %w", err), instrumentation.Shutdown(shutdownCtx))
	}
	instrumentation.SetActiveTripsCount(activeTrips)
	historyRepo := repository.NewTripStatusHistoryRepository()
	txManager := transaction.New(pool)

	pushClient, err := push.NewClient(cfg.PushHTTPURL, cfg.PushRequestTimeout, instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/gateway/push"))
	if err != nil {
		pool.Close()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(err, instrumentation.Shutdown(shutdownCtx))
	}
	positions, err := positionworker.New(
		positionworker.Config{
			CheckInterval:  cfg.PositionCheckInterval,
			StaleAfter:     cfg.PositionStaleAfter,
			RequestTimeout: cfg.PushRequestTimeout,
			Workers:        cfg.PositionWorkers,
			QueueSize:      cfg.PositionQueueSize,
		},
		tripRepo,
		pushClient,
		instrumentation.Logger(),
		instrumentation,
		instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/worker/positions"),
		nil,
	)
	if err != nil {
		pushClient.Close()
		pool.Close()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(err, instrumentation.Shutdown(shutdownCtx))
	}

	createTrip := create.New(tripRepo, historyRepo, txManager, instrumentation)
	getTrip := get.New(tripRepo)
	finishTrip := finish.New(tripRepo, historyRepo, txManager, instrumentation)
	createPosition := createposition.New(tripRepo, txManager, instrumentation, positions)
	listPositions := listpositions.New(tripRepo)

	handler := httpserver.NewRouter(
		servicehttp.ReadyHandler(pool, cfg.DatabaseQueryTimeout),
		createhandler.NewHandler(createTrip),
		gethandler.NewHandler(getTrip),
		finishhandler.NewHandler(finishTrip, getTrip),
		createpositionhandler.NewHandler(createPosition),
		listpositionhandler.NewHandler(listPositions),
		httpserver.Instrumentation{
			Recover: httpmiddleware.Recover(instrumentation.Logger()),
			Tracing: func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
				return httpmiddleware.Tracing(instrumentation.TraceProvider(), instrumentation.Propagator(), routeFor)(next)
			},
			Logging: func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
				return httpmiddleware.Logging(instrumentation.Logger(), routeFor)(next)
			},
			Metrics: func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
				return httpmiddleware.Metrics(instrumentation, routeFor)(next)
			},
		},
	)

	// The main process shuts down HTTP before explicitly stopping the worker.
	if err := positions.Start(context.WithoutCancel(ctx)); err != nil {
		pushClient.Close()
		pool.Close()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(err, instrumentation.Shutdown(shutdownCtx))
	}

	return &App{handler: handler, closePool: pool.Close, telemetry: instrumentation, push: pushClient, positions: positions}, nil
}

func (a *App) Handler() http.Handler {
	return a.handler
}

func (a *App) Logger() *slog.Logger {
	return a.telemetry.Logger()
}

func (a *App) Close(ctx context.Context) error {
	workerErr := a.positions.Stop(ctx)
	a.push.Close()
	a.closePool()
	return errors.Join(workerErr, a.telemetry.Shutdown(ctx))
}
