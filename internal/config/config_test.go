package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{"BLUEHARBOR_ADDR", "BLUEHARBOR_DB", "BLUEHARBOR_SESSION_TTL", "BLUEHARBOR_WORKER_INTERVAL", "BLUEHARBOR_WORKER_BATCH", "BLUEHARBOR_WORKER_MAX_ATTEMPTS"} {
		t.Setenv(key, "")
	}
	t.Setenv("BLUEHARBOR_ADDR", ":8080")
	t.Setenv("BLUEHARBOR_DB", "data/test.db")
	t.Setenv("BLUEHARBOR_SESSION_TTL", "12h")
	t.Setenv("BLUEHARBOR_WORKER_INTERVAL", "1s")
	t.Setenv("BLUEHARBOR_WORKER_BATCH", "20")
	t.Setenv("BLUEHARBOR_WORKER_MAX_ATTEMPTS", "5")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Address != ":8080" || cfg.DatabasePath != "data/test.db" || cfg.SessionTTL != 12*time.Hour || cfg.WorkerBatchSize != 20 {
		t.Fatalf("cfg=%+v", cfg)
	}
}

func TestLoadRejectsMalformedValues(t *testing.T) {
	tests := []struct{ key, value string }{{"BLUEHARBOR_SESSION_TTL", "forever"}, {"BLUEHARBOR_WORKER_INTERVAL", "never"}, {"BLUEHARBOR_WORKER_BATCH", "many"}, {"BLUEHARBOR_WORKER_MAX_ATTEMPTS", "several"}}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			if _, err := Load(); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLoadRejectsNonPositiveRuntimeSettings(t *testing.T) {
	t.Setenv("BLUEHARBOR_SESSION_TTL", "0s")
	if _, err := Load(); err == nil {
		t.Fatal("zero session ttl accepted")
	}
	t.Setenv("BLUEHARBOR_SESSION_TTL", "1h")
	t.Setenv("BLUEHARBOR_WORKER_BATCH", "0")
	if _, err := Load(); err == nil {
		t.Fatal("zero batch accepted")
	}
}
