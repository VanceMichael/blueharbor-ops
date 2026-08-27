package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/auth"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/config"
	"github.com/VanceMichael/blueharbor-ops/internal/httpapi"
	"github.com/VanceMichael/blueharbor-ops/internal/idempotency"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
	"github.com/VanceMichael/blueharbor-ops/internal/service"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
	"github.com/VanceMichael/blueharbor-ops/internal/worker"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	repository, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer repository.Close()
	clk := clock.Real{}
	ids := identity.Random{}
	authService := auth.New(repository, ids, clk, cfg.SessionTTL)
	if err := authService.EnsureBootstrap(ctx, cfg.BootstrapEmail, cfg.BootstrapPassword); err != nil {
		return err
	}
	operations := service.New(repository, ids, clk, cfg.WorkerMaxAttempts)
	idempotencyService := idempotency.New(repository, clk, 24*time.Hour)
	httpAPI := httpapi.New(authService, operations, idempotencyService, repository, logger)
	background := worker.New(repository, clk, logger, "server-worker", cfg.WorkerInterval, cfg.WorkerClaimTimeout, cfg.WorkerBatchSize)
	notifications := worker.NewNotificationHandler(logger)
	for _, kind := range []string{"incident.reported", "mission.assigned", "mission.completed"} {
		if err := background.Register(kind, notifications); err != nil {
			return err
		}
	}
	workerCtx, cancelWorker := context.WithCancel(ctx)
	defer cancelWorker()
	workerDone := make(chan error, 1)
	go func() { workerDone <- background.Run(workerCtx) }()
	server := &http.Server{
		Addr:              cfg.Address,
		Handler:           httpAPI.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	serverDone := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "address", cfg.Address)
		serverDone <- server.ListenAndServe()
	}()
	select {
	case err := <-serverDone:
		cancelWorker()
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return err
		}
		cancelWorker()
	}
	if err := <-workerDone; err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
