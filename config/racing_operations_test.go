package config

import (
	"testing"
	"time"
)

func TestRacingOperationsConfig(t *testing.T) {
	t.Setenv("RACING_ENABLED", "false")
	t.Setenv("RACING_POLL_INTERVAL", "30s")
	cfg := DefaultRacingOperationsConfig()
	if cfg.Poll != 5*time.Second || cfg.FinanceTimeout != 20*time.Second ||
		cfg.DeliveryTimeout != 75*time.Second || cfg.RetryMax != time.Minute {
		t.Fatalf("unexpected internal defaults: %+v", cfg)
	}
}
