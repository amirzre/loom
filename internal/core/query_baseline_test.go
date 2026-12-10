package core

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func baselineRecord(sql, backend string, duration time.Duration) QueryRecord {
	return QueryRecord{
		Fingerprints:    FingerprintSQL(sql),
		Backend:         backend,
		BackendDuration: duration,
	}
}

func monitorForTest(t *testing.T, cfg QueryMonitorConfig) *QueryMonitor {
	t.Helper()

	monitor, err := NewQueryMonitor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return monitor
}

func TestQueryBaselineWarmupAndPreviousQuantiles(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{})

	for i := 0; i < 20; i++ {
		observation := monitor.Observe(baselineRecord("SELECT 1", "a", time.Millisecond))
		if observation.Anomalous || observation.Samples != i {
			t.Fatalf("warmup %+v", observation)
		}
	}

	// The comparison must use the prior window, before this sample is inserted.
	observation := monitor.Observe(baselineRecord("SELECT 2", "a", 2*time.Second))
	if !observation.Anomalous ||
		!observation.Slow ||
		observation.Samples != 20 ||
		observation.P95 != time.Millisecond ||
		observation.P50 != time.Millisecond {
		t.Fatalf("comparison must precede insertion: %+v", observation)
	}

	fresh := monitor.Observe(baselineRecord("SELECT 1,2", "a", 2*time.Second))
	if fresh.Anomalous || !fresh.Slow || fresh.Samples != 0 {
		t.Fatalf("fresh query: %+v", fresh)
	}
}

func TestQueryBaselinesAreIsolatedAndIgnoreOtherComponents(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{})

	for i := 0; i < 30; i++ {
		monitor.Observe(baselineRecord("SELECT 1", "fast", time.Millisecond))
		monitor.Observe(baselineRecord("SELECT 1", "slow", 100*time.Millisecond))
	}

	for _, backend := range []string{"fast", "slow"} {
		duration := time.Millisecond
		if backend == "slow" {
			duration = 100 * time.Millisecond
		}

		record := baselineRecord("SELECT 2", backend, duration)
		record.QueueDuration = time.Hour
		record.ClientDuration = time.Hour

		observation := monitor.Observe(record)
		if observation.Anomalous || observation.Slow || observation.P95 != duration {
			t.Fatalf("components or targets mixed: %+v", observation)
		}
	}
}

func TestQueryBaselineRollingWindowAndLRU(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{MaxKeys: 2, Window: 4, MinSamples: 2})

	for i := 0; i < 4; i++ {
		monitor.Observe(baselineRecord("SELECT 1", "a", time.Millisecond))
	}
	for i := 0; i < 4; i++ {
		monitor.Observe(baselineRecord("SELECT 1", "a", 10*time.Millisecond))
	}

	observation := monitor.Observe(baselineRecord("SELECT 1", "a", 10*time.Millisecond))
	if observation.P50 != 10*time.Millisecond || observation.Samples != 4 || observation.Anomalous {
		t.Fatalf("window did not roll: %+v", observation)
	}

	monitor.Observe(baselineRecord("SELECT 1", "b", time.Millisecond))
	monitor.Observe(baselineRecord("SELECT 1", "a", time.Millisecond)) // Keep a recent.
	monitor.Observe(baselineRecord("SELECT 1", "c", time.Millisecond))

	if evicted := monitor.Observe(baselineRecord("SELECT 1", "b", time.Millisecond)); evicted.Samples != 0 {
		t.Fatalf("least recent key retained: %+v", evicted)
	}
}

func TestFailedInvalidAndUnexecutedQueriesDoNotTrain(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{})

	for _, kind := range []string{"error", "invalid", "zero", "batch", "missing_backend"} {
		t.Run(kind, func(t *testing.T) {
			record := baselineRecord("SELECT 1", kind, time.Millisecond)

			switch kind {
			case "error":
				record.Err = errors.New("private")
			case "invalid":
				record.Fingerprints = FingerprintSQL("SELECT '")
			case "zero":
				record.BackendDuration = 0
			case "batch":
				record.Fingerprints = FingerprintSQL("SELECT 1; SELECT 2")
			case "missing_backend":
				record.Backend = ""
			}

			for range 25 {
				monitor.Observe(record)
			}

			if observation := monitor.Observe(baselineRecord("SELECT 1", kind, time.Millisecond)); observation.Samples != 0 {
				t.Fatalf("ineligible sample trained: %+v", observation)
			}
		})
	}
}

func TestQueryMonitorConfigurationBounds(t *testing.T) {
	for _, cfg := range []QueryMonitorConfig{
		{SlowThreshold: -1},
		{AnomalyMultiplier: 1},
		{MinSamples: -1},
		{Window: -1},
		{Window: 10, MinSamples: 20},
		{MaxKeys: -1},
		{MaxKeys: 65536, Window: 1024},
	} {
		if _, err := NewQueryMonitor(cfg); err == nil {
			t.Fatalf("accepted invalid config: %+v", cfg)
		}
	}
}

func TestQueryMonitorConcurrentObservations(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{MaxKeys: 8})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for range 100 {
				monitor.Observe(baselineRecord("SELECT 1", fmt.Sprint(i), time.Millisecond))
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkQueryMonitorObserve(b *testing.B) {
	monitor, err := NewQueryMonitor(QueryMonitorConfig{})
	if err != nil {
		b.Fatal(err)
	}
	record := baselineRecord("SELECT 1", "a", time.Millisecond)

	b.ReportAllocs()

	for b.Loop() {
		monitor.Observe(record)
	}
}
