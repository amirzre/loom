package core_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

func TestQuerySummarySeparatesLifetimeCountersAndRetainedLatency(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{HistorySize: 3})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if summary := monitor.Summary(ctx); summary.Total != 0 || summary.Retained != 0 || summary.BackendSamples != 0 {
		t.Fatalf("nonempty new monitor: %+v", summary)
	}

	monitor.Observe(core.QueryRecord{BackendDuration: 2 * time.Second})
	monitor.Observe(core.QueryRecord{
		BackendDuration: 4 * time.Millisecond,
		QueueDuration:   2 * time.Millisecond,
		ClientDuration:  time.Millisecond,
	})
	monitor.Observe(core.QueryRecord{
		BackendDuration: 9 * time.Second,
		Err:             errors.New("private"),
		QueueDuration:   time.Millisecond,
	})
	monitor.Observe(core.QueryRecord{CacheHit: true, BackendDuration: 99 * time.Second})

	summary := monitor.Summary(ctx)
	if summary.Total != 4 ||
		summary.Slow != 2 ||
		summary.Failed != 1 ||
		summary.CacheHits != 1 ||
		summary.Retained != 3 ||
		summary.BackendSamples != 1 ||
		summary.BackendP50 != 4*time.Millisecond ||
		summary.BackendP95 != 4*time.Millisecond {
		t.Fatalf("wrong summary: %+v", summary)
	}
	if summary.QueueMean != time.Millisecond {
		t.Fatalf("queue mean not independent: %v", summary.QueueMean)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	canceledSummary := monitor.Summary(canceled)
	if canceledSummary.Total != 4 || canceledSummary.Retained != 0 || canceledSummary.BackendSamples != 0 {
		t.Fatalf("canceled summary: %+v", canceledSummary)
	}
}
