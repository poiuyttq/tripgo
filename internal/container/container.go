package container

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/poiuyttq/tripgo/internal/config"
	httpmiddleware "github.com/poiuyttq/tripgo/internal/http/middleware"
	servicehttp "github.com/poiuyttq/tripgo/internal/http/service"
	createhandler "github.com/poiuyttq/tripgo/internal/http/trip/create"
	finishhandler "github.com/poiuyttq/tripgo/internal/http/trip/finish"
	gethandler "github.com/poiuyttq/tripgo/internal/http/trip/get"
	"github.com/poiuyttq/tripgo/internal/httpserver"
	"github.com/poiuyttq/tripgo/internal/infra/postgres"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/infra/telemetry"
	"github.com/poiuyttq/tripgo/internal/repository"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/create"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/finish"
	"github.com/poiuyttq/tripgo/internal/usecase/trip/get"
)

type App struct {
	handler   http.Handler
	closePool func()
	telemetry *telemetry.Telemetry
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
	historyRepo := repository.NewTripStatusHistoryRepository()
	txManager := transaction.New(pool)

	createTrip := create.New(tripRepo, historyRepo, txManager, instrumentation)
	getTrip := get.New(tripRepo)
	finishTrip := finish.New(tripRepo, historyRepo, txManager, instrumentation)

	handler := httpserver.NewRouter(
		servicehttp.ReadyHandler(pool),
		createhandler.NewHandler(createTrip),
		gethandler.NewHandler(getTrip),
		finishhandler.NewHandler(finishTrip, getTrip),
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

	return &App{handler: handler, closePool: pool.Close, telemetry: instrumentation}, nil
}

func (a *App) Handler() http.Handler {
	return a.handler
}

func (a *App) Logger() *slog.Logger {
	return a.telemetry.Logger()
}

func (a *App) Close(ctx context.Context) error {
	a.closePool()
	return a.telemetry.Shutdown(ctx)
}
