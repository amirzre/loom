package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/config"
)

func TestQueryInsightsConfigDefaultsAndValidation(t *testing.T) {
	base := "listen: '127.0.0.1:5432'\nbackend:\n  dsn: 'postgres://localhost/db'\n"

	cfg, err := config.Load(writeTemp(t, base))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Queries.HistorySize != 1000 ||
		cfg.Queries.CaptureParameters ||
		cfg.Queries.SlowThreshold.Duration != time.Second ||
		cfg.Queries.AnomalyMultiplier != 3 ||
		cfg.Queries.MinSamples != 20 ||
		cfg.Queries.Window != 128 ||
		cfg.Queries.MaxKeys != 4096 {
		t.Fatalf("defaults: %+v", cfg.Queries)
	}

	for _, field := range []string{
		"slow_threshold: -1s",
		"anomaly_multiplier: 1",
		"anomaly_multiplier: .nan",
		"min_samples: 0",
		"window: 0",
		"max_keys: 0",
		"max_keys: 65536",
		"history_size: 0",
		"history_size: 100001",
	} {
		_, err := config.Load(writeTemp(t, base+"queries:\n  "+field+"\n"))
		if err == nil || !strings.Contains(err.Error(), "queries") {
			t.Errorf("invalid %s: %v", field, err)
		}
	}
}
