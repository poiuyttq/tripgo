package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"google.golang.org/grpc"

	"github.com/poiuyttq/tripgo/internal/config"
	"github.com/poiuyttq/tripgo/internal/container"
)

func main() {
	if err := run(); err != nil {
		logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		logger.Error("trip service failed", "service", "trip-service", "trace_id", "", "span_id", "", "error", err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	app, err := container.New(ctx, cfg, buildVersion())
	if err != nil {
		return fmt.Errorf("initialize application: %w", err)
	}
	logger := app.Logger()
	logger.InfoContext(ctx, "service starting", "http_address", cfg.HTTPAddr, "grpc_address", cfg.GRPCAddr)

	appClosed := false
	defer func() {
		if !appClosed {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
			defer cancel()
			runErr = errors.Join(runErr, app.Close(shutdownCtx))
		}
	}()

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           app.Handler(),
		ReadTimeout:       cfg.ReadTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}

	serverFailed := make(chan error, 2)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverFailed <- err
		}
	}()
	go func() {
		if err := app.GRPCServer().Serve(app.GRPCListener()); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			serverFailed <- err
		}
	}()

	var serverErr error
	select {
	case <-ctx.Done():
		// graceful shutdown
	case serverErr = <-serverFailed:
	case consumerErr := <-app.CommandConsumerFailure():
		serverErr = fmt.Errorf("command consumer failed: %w", consumerErr)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}
	appErr := app.Close(shutdownCtx)
	appClosed = true
	if serverErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("HTTP server failed: %w", serverErr))
	}
	if shutdownErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("graceful shutdown timed out: %w", shutdownErr))
	}
	if appErr != nil {
		runErr = errors.Join(runErr, appErr)
	}
	logger.InfoContext(context.Background(), "service stopped")
	return runErr
}

func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "unknown"
	}
	return info.Main.Version
}
