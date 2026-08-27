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
	"github.com/VanceMichael/blueharbor-ops/internal/lifecycle"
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

type databaseComponent struct{ repository *store.Store }

func (databaseComponent) Name() string { return "database" }
func (c databaseComponent) Run(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}
func (c databaseComponent) Shutdown(context.Context) error { return c.repository.Close() }

type workerComponent struct{ background *worker.Worker }

func (workerComponent) Name() string                    { return "outbox-worker" }
func (c workerComponent) Run(ctx context.Context) error { return c.background.Run(ctx) }
func (workerComponent) Shutdown(context.Context) error  { return nil }

type httpComponent struct{ server *http.Server }

func (httpComponent) Name() string { return "http-server" }
func (c httpComponent) Run(context.Context) error {
	err := c.server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func (c httpComponent) Shutdown(ctx context.Context) error { return c.server.Shutdown(ctx) }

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
	server := &http.Server{
		Addr:              cfg.Address,
		Handler:           httpAPI.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	logger.Info("http server listening", "address", cfg.Address)
	return lifecycle.New(
		cfg.ShutdownTimeout,
		databaseComponent{repository: repository},
		workerComponent{background: background},
		httpComponent{server: server},
	).Run(ctx)
}
