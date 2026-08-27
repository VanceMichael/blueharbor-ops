package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Address            string
	DatabasePath       string
	SessionTTL         time.Duration
	WorkerInterval     time.Duration
	ShutdownTimeout    time.Duration
	BootstrapEmail     string
	BootstrapPassword  string
	WorkerBatchSize    int
	WorkerMaxAttempts  int
	WorkerClaimTimeout time.Duration
}

func Load() (Config, error) {
	c := Config{
		Address:            env("BLUEHARBOR_ADDR", ":8080"),
		DatabasePath:       env("BLUEHARBOR_DB", "data/blueharbor.db"),
		BootstrapEmail:     env("BLUEHARBOR_BOOTSTRAP_EMAIL", "coordinator@example.test"),
		BootstrapPassword:  env("BLUEHARBOR_BOOTSTRAP_PASSWORD", "ChangeMeNow123!"),
		WorkerBatchSize:    20,
		WorkerMaxAttempts:  5,
		WorkerClaimTimeout: 2 * time.Minute,
	}
	var err error
	if c.SessionTTL, err = duration("BLUEHARBOR_SESSION_TTL", 12*time.Hour); err != nil {
		return Config{}, err
	}
	if c.WorkerInterval, err = duration("BLUEHARBOR_WORKER_INTERVAL", time.Second); err != nil {
		return Config{}, err
	}
	if c.ShutdownTimeout, err = duration("BLUEHARBOR_SHUTDOWN_TIMEOUT", 10*time.Second); err != nil {
		return Config{}, err
	}
	if c.WorkerBatchSize, err = integer("BLUEHARBOR_WORKER_BATCH", c.WorkerBatchSize); err != nil {
		return Config{}, err
	}
	if c.WorkerMaxAttempts, err = integer("BLUEHARBOR_WORKER_MAX_ATTEMPTS", c.WorkerMaxAttempts); err != nil {
		return Config{}, err
	}
	if c.Address == "" || c.DatabasePath == "" {
		return Config{}, fmt.Errorf("address and database path are required")
	}
	if c.SessionTTL <= 0 || c.WorkerInterval <= 0 || c.WorkerBatchSize <= 0 {
		return Config{}, fmt.Errorf("durations and batch size must be positive")
	}
	return c, nil
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func duration(key string, fallback time.Duration) (time.Duration, error) {
	value := env(key, fallback.String())
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return d, nil
}

func integer(key string, fallback int) (int, error) {
	value := env(key, strconv.Itoa(fallback))
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return n, nil
}
