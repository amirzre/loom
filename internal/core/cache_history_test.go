package core

import (
	"testing"
	"time"
)

func TestCacheHitsSkipBaseline(t *testing.T) {
	monitor, err := NewQueryMonitor(QueryMonitorConfig{})
	if err != nil {
		t.Fatal(err)
	}

	observation := monitor.Observe(QueryRecord{
		CacheHit:        true,
		Backend:         "primary",
		BackendDuration: 2 * time.Second,
		Fingerprints:    FingerprintSQL("SELECT 1"),
	})
	if !observation.CacheHit || observation.Slow || observation.Samples != 0 {
		t.Fatalf("unexpected observation: %+v", observation)
	}
}
