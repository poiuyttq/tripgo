package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"google.golang.org/grpc"

	"github.com/poiuyttq/tripgo/internal/config"
	"github.com/poiuyttq/tripgo/internal/consumer/tripcommands"
	"github.com/poiuyttq/tripgo/internal/gateway/push"
	grpcserver "github.com/poiuyttq/tripgo/internal/grpc/trip"
	httpmiddleware "github.com/poiuyttq/tripgo/internal/http/middleware"
	servicehttp "github.com/poiuyttq/tripgo/internal/http/service"
	createhandler "github.com/poiuyttq/tripgo/internal/http/trip/create"
	finishhandler "github.com/poiuyttq/tripgo/internal/http/trip/finish"
	gethandler "github.com/poiuyttq/tripgo/internal/http/trip/get"
	createpositionhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/create"
	listpositionhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/list"
	"github.com/poiuyttq/tripgo/internal/httpserver"
	"github.com/poiuyttq/tripgo/internal/infra/kafka"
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
	handler        http.Handler
	grpcServer     *grpc.Server
	grpcListener   net.Listener
	closePool      func()
	telemetry      *telemetry.Telemetry
	push           *push.Client
	events         *kafka.TripEventPublisher
	positions      *positionworker.Worker
	commands       *tripcommands.Consumer
	commandFailure <-chan error
	grpcStopOnce   sync.Once
	grpcStopDone   chan struct{}
}

func New(ctx context.Context, cfg config.Config, version string) (*App, error) {
	instrumentation, err := telemetry.New(ctx, cfg, version)
	if err != nil {
		return nil, err
	}

	pool, err := postgres.NewPool(ctx, cfg, instrumentation.PGXTracer())
	if err != nil {
		shutdownCtx, cancel := cleanupContext(ctx, cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(err, instrumentation.Shutdown(shutdownCtx))
	}

	var pushClient *push.Client
	var eventWriter *kafkago.Writer
	var eventPublisher *kafka.TripEventPublisher
	var commandResources tripcommands.Resources
	var commandConsumer *tripcommands.Consumer
	var positions *positionworker.Worker
	var listener net.Listener
	positionStarted := false
	consumerStarted := false
	newCommandResources := func() (tripcommands.Resources, error) {
		dlqWriter, err := kafka.NewWriter(cfg.BrokerBrokers, cfg.BrokerRequestTimeout)
		if err != nil {
			return tripcommands.Resources{}, fmt.Errorf("create command DLQ writer: %w", err)
		}
		commandReader, err := kafka.NewCommandReader(cfg.BrokerBrokers, cfg.TripCommandsTopic, cfg.ConsumerGroup, cfg.BrokerRequestTimeout)
		if err != nil {
			return tripcommands.Resources{}, errors.Join(
				fmt.Errorf("create command reader: %w", err),
				closeResource("command DLQ writer", dlqWriter.Close()),
			)
		}
		groupLagReader, err := kafka.NewGroupLagReader(
			cfg.BrokerBrokers, cfg.TripCommandsTopic, cfg.ConsumerGroup, cfg.BrokerRequestTimeout,
		)
		if err != nil {
			return tripcommands.Resources{}, errors.Join(
				fmt.Errorf("create Kafka consumer lag reader: %w", err),
				closeResource("command reader", commandReader.Close()),
				closeResource("command DLQ writer", dlqWriter.Close()),
			)
		}
		return tripcommands.Resources{Reader: commandReader, DLQ: dlqWriter, Lag: groupLagReader}, nil
	}
	closeResources := func(closeCtx context.Context) error {
		var closeErr error
		if consumerStarted {
			closeErr = errors.Join(closeErr, commandConsumer.Stop(closeCtx))
		} else {
			if commandResources.Reader != nil {
				closeErr = errors.Join(closeErr, commandResources.Reader.Close())
			}
			if commandResources.DLQ != nil {
				closeErr = errors.Join(closeErr, commandResources.DLQ.Close())
			}
			if commandResources.Lag != nil {
				commandResources.Lag.Close()
			}
		}
		if positionStarted {
			closeErr = errors.Join(closeErr, positions.Stop(closeCtx))
		}
		if pushClient != nil {
			closeErr = errors.Join(closeErr, pushClient.Close())
		}
		if eventPublisher != nil {
			closeErr = errors.Join(closeErr, eventPublisher.Close())
		} else if eventWriter != nil {
			closeErr = errors.Join(closeErr, eventWriter.Close())
		}
		if listener != nil {
			closeErr = errors.Join(closeErr, listener.Close())
		}
		pool.Close()
		closeErr = errors.Join(closeErr, instrumentation.Shutdown(closeCtx))
		return closeErr
	}
	fail := func(cause error) (*App, error) {
		closeCtx, cancel := cleanupContext(ctx, cfg.ShutdownTimeout)
		defer cancel()
		return nil, errors.Join(cause, closeResources(closeCtx))
	}

	tripRepo := repository.NewTripRepository(pool)
	historyRepo := repository.NewTripStatusHistoryRepository()
	commandRepo := repository.NewProcessedCommandsRepository(pool)
	txManager := transaction.New(pool)

	pushClient, err = push.NewClient(
		cfg.PushGRPCAddr,
		cfg.PushRequestTimeout,
		instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/gateway/push"),
		instrumentation,
	)
	if err != nil {
		return fail(fmt.Errorf("create Push Service client: %w", err))
	}

	eventWriter, err = kafka.NewWriter(cfg.BrokerBrokers, cfg.BrokerRequestTimeout)
	if err != nil {
		return fail(fmt.Errorf("create trip event writer: %w", err))
	}
	eventPublisher, err = kafka.NewTripEventPublisher(
		eventWriter, cfg.TripEventsTopic, cfg.BrokerRequestTimeout, instrumentation.Logger(),
		instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/infra/kafka"),
		instrumentation,
	)
	if err != nil {
		return fail(fmt.Errorf("create trip event publisher: %w", err))
	}

	commandResources, err = newCommandResources()
	if err != nil {
		return fail(err)
	}

	activeTrips, err := tripRepo.CountActiveTrips(ctx)
	if err != nil {
		return fail(fmt.Errorf("load active trip count: %w", err))
	}
	instrumentation.SetActiveTripsCount(activeTrips)

	positions, err = positionworker.New(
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
		return fail(fmt.Errorf("create position worker: %w", err))
	}

	createTrip := create.NewWithCommands(tripRepo, historyRepo, txManager, instrumentation, commandRepo)
	getTrip := get.New(tripRepo)
	finishTrip := finish.NewWithPublisher(tripRepo, historyRepo, txManager, instrumentation, eventPublisher)
	createPosition := createposition.New(tripRepo, txManager, instrumentation, positions)
	listTripPositions := listpositions.New(tripRepo)

	handler := httpserver.NewRouter(
		servicehttp.ReadyHandler(pool, cfg.DatabaseQueryTimeout),
		createhandler.NewHandler(createTrip),
		gethandler.NewHandler(getTrip),
		finishhandler.NewHandler(finishTrip, getTrip),
		createpositionhandler.NewHandler(createPosition),
		listpositionhandler.NewHandler(listTripPositions),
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

	grpcService := grpcserver.NewService(createTrip, getTrip, finishTrip, createPosition, listTripPositions)
	grpcServer := grpcserver.NewGRPCServer(
		grpcService,
		instrumentation.Logger(),
		instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/grpc/trip"),
		instrumentation.Propagator(),
		instrumentation,
	)
	listener, err = net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fail(fmt.Errorf("listen for gRPC on %s: %w", cfg.GRPCAddr, err))
	}

	commandConsumer, err = tripcommands.New(
		tripcommands.Config{Topic: cfg.TripCommandsTopic, DLQTopic: cfg.TripCommandsDLQTopic, RequestTimeout: cfg.BrokerRequestTimeout},
		commandResources.Reader,
		commandResources.DLQ,
		createTrip,
		instrumentation.Logger(),
		instrumentation.TraceProvider().Tracer("github.com/poiuyttq/tripgo/internal/consumer/tripcommands"),
		instrumentation.Propagator(),
		instrumentation,
		commandResources.Lag,
		newCommandResources,
	)
	if err != nil {
		return fail(fmt.Errorf("create command consumer: %w", err))
	}
	if err := positions.Start(context.WithoutCancel(ctx)); err != nil {
		return fail(fmt.Errorf("start position worker: %w", err))
	}
	positionStarted = true
	if err := commandConsumer.Start(context.WithoutCancel(ctx)); err != nil {
		return fail(fmt.Errorf("start command consumer: %w", err))
	}
	consumerStarted = true

	return &App{
		handler: handler, grpcServer: grpcServer, grpcListener: listener, closePool: pool.Close,
		telemetry: instrumentation, push: pushClient, events: eventPublisher,
		positions: positions, commands: commandConsumer, commandFailure: commandConsumer.Failure(),
		grpcStopDone: make(chan struct{}),
	}, nil
}

func closeResource(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("close %s: %w", name, err)
}

func cleanupContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), timeout)
}

func (a *App) Handler() http.Handler {
	return a.handler
}

func (a *App) GRPCServer() *grpc.Server {
	return a.grpcServer
}

func (a *App) GRPCListener() net.Listener {
	return a.grpcListener
}

func (a *App) CommandConsumerFailure() <-chan error {
	return a.commandFailure
}

func (a *App) Logger() *slog.Logger {
	return a.telemetry.Logger()
}

func (a *App) GracefulStopGRPC(ctx context.Context) error {
	a.grpcStopOnce.Do(func() {
		go func() {
			a.grpcServer.GracefulStop()
			close(a.grpcStopDone)
		}()
	})
	select {
	case <-a.grpcStopDone:
		return nil
	case <-ctx.Done():
		a.grpcServer.Stop()
		<-a.grpcStopDone
		return fmt.Errorf("gracefully stop gRPC server: %w", ctx.Err())
	}
}

func (a *App) Close(ctx context.Context) error {
	var closeErrs [3]error
	var shutdown sync.WaitGroup
	shutdown.Add(len(closeErrs))
	go func() {
		defer shutdown.Done()
		closeErrs[0] = a.GracefulStopGRPC(ctx)
	}()
	go func() {
		defer shutdown.Done()
		closeErrs[1] = a.commands.Stop(ctx)
	}()
	go func() {
		defer shutdown.Done()
		closeErrs[2] = a.positions.Stop(ctx)
	}()
	shutdown.Wait()
	closeErr := errors.Join(closeErrs[:]...)
	closeErr = errors.Join(closeErr, a.push.Close())
	closeErr = errors.Join(closeErr, a.events.Close())
	if err := a.grpcListener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		closeErr = errors.Join(closeErr, fmt.Errorf("close gRPC listener: %w", err))
	}
	a.closePool()
	closeErr = errors.Join(closeErr, a.telemetry.Shutdown(ctx))
	return closeErr
}
