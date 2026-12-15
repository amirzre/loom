package core_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

func TestQueryStreamCursorOverwritePrivacyAndCancellation(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		HistorySize:       3,
		CaptureParameters: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	for range 5 {
		monitor.Observe(core.QueryRecord{
			BackendDuration: time.Millisecond,
			Parameters:      core.QueryParameters{{Value: "private-stream-value"}},
			Fingerprints:    core.FingerprintSQL("SELECT 'private-literal'"),
		})
	}

	batch := monitor.ReadQueries(ctx, 0, 2)
	if batch.Dropped != 2 ||
		batch.Cursor != 4 ||
		len(batch.Queries) != 2 ||
		batch.Queries[0].Sequence != 3 ||
		batch.Queries[1].Sequence != 4 {
		t.Fatalf("incorrect bounded cursor: %+v", batch)
	}
	for _, entry := range batch.Queries {
		if len(entry.Observation.Parameters) != 0 {
			t.Fatal("stream copied parameters")
		}
	}

	next := monitor.ReadQueries(ctx, batch.Cursor, 128)
	if len(next.Queries) != 1 || next.Queries[0].Sequence != 5 || next.Dropped != 0 {
		t.Fatalf("incorrect resume: %+v", next)
	}
	if again := monitor.ReadQueries(ctx, next.Cursor, 128); len(again.Queries) != 0 || again.Cursor != 5 {
		t.Fatal("duplicate replay")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got := monitor.ReadQueries(canceled, 1, 128); got.Cursor != 1 || len(got.Queries) != 0 {
		t.Fatal("cancellation advanced cursor")
	}
	if len(monitor.Recent(ctx, 1)[0].Parameters) != 1 {
		t.Fatal("stream erased original captured values")
	}
}

func TestQueryStreamNeverBlocksConcurrentWriters(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{HistorySize: 128})
	if err != nil {
		t.Fatal(err)
	}

	var writers sync.WaitGroup
	for range 4 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for range 1000 {
				monitor.Observe(core.QueryRecord{})
			}
		}()
	}

	cursor := uint64(0)
	for range 1000 {
		batch := monitor.ReadQueries(context.Background(), cursor, 8)
		if batch.Cursor < cursor || len(batch.Queries) > 8 {
			t.Error("cursor or batch bound violated")
		}
		cursor = batch.Cursor
	}

	writers.Wait()
	batch := monitor.ReadQueries(context.Background(), 0, 10000)
	if len(batch.Queries) != 128 || batch.Dropped != 4000-128 || batch.Cursor != 4000 {
		t.Fatalf("lost bounded history: %+v", batch)
	}
}
