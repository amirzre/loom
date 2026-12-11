package core

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQueryHistoryOverwriteOrderAndIndependentSnapshots(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{HistorySize: 3, CaptureParameters: true})
	ctx := context.Background()

	record := baselineRecord("SELECT 1", "a", time.Millisecond)
	record.Parameters = []QueryParameter{{Value: "private-value"}}
	record.SessionID = "session"
	record.BackendID = "socket"
	record.RowCount = 7
	record.QueueDuration = 2 * time.Millisecond
	record.ClientDuration = 3 * time.Millisecond
	record.Duration = 6 * time.Millisecond

	for i := 0; i < 5; i++ {
		record.RowCount = int64(i)
		monitor.Observe(record)
	}
	record.Parameters[0].Value = "mutated"

	rows := monitor.Recent(ctx, 0)
	if len(rows) != 3 || rows[0].RowCount != 4 || rows[2].RowCount != 2 {
		t.Fatalf("ring order: %+v", rows)
	}

	first := rows[0]
	if first.Timestamp.IsZero() ||
		first.Timestamp.Location() != time.UTC ||
		first.SessionID != "session" ||
		first.BackendID != "socket" ||
		first.QueueDuration != record.QueueDuration ||
		first.ClientDuration != record.ClientDuration ||
		first.BackendDuration != record.BackendDuration ||
		first.Duration != record.Duration ||
		first.Parameters[0].Value != "private-value" {
		t.Fatalf("history fields/copy: %+v", first)
	}

	rows[0].Parameters[0].Value = "snapshot-mutated"
	rows[0].RowCount = 99

	next := monitor.Recent(ctx, 1)
	if len(next) != 1 || next[0].RowCount != 4 || next[0].Parameters[0].Value != "private-value" {
		t.Fatalf("snapshot aliases storage: %+v", next)
	}
	if len(monitor.Recent(ctx, -1)) != 3 || len(monitor.Recent(ctx, 100000)) != 3 {
		t.Fatal("snapshot limits")
	}
}

func TestQueryHistoryCaptureDisabledAndStructuralRedaction(t *testing.T) {
	record := baselineRecord("SELECT 1", "a", time.Millisecond)
	record.Parameters = []QueryParameter{{Value: "private-value"}}

	disabled := monitorForTest(t, QueryMonitorConfig{})
	disabled.Observe(record)
	if len(disabled.Recent(context.Background(), 1)[0].Parameters) != 0 {
		t.Fatal("parameter capture enabled by default")
	}

	enabled := monitorForTest(t, QueryMonitorConfig{CaptureParameters: true})
	observation := enabled.Observe(record)

	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	logger.Debug("redaction",
		"observation", observation,
		"parameter", record.Parameters[0],
		"record", record,
		"history", enabled.Recent(context.Background(), 1)[0],
		"snapshot", enabled.Recent(context.Background(), 1),
		"parameters", record.Parameters,
	)

	if strings.Contains(out.String(), "private-value") {
		t.Fatal("parameter leaked through logging")
	}
}

func TestQueryHistoryBoundsCallerMetadataAndParameters(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{HistorySize: 2, CaptureParameters: true})

	record := baselineRecord("SELECT 1", "a", time.Millisecond)
	record.Backend = strings.Repeat("b", 10000)
	record.BackendID = record.Backend
	record.SessionID = record.Backend
	record.Fingerprints[0].Text = strings.Repeat("界", 10000)
	record.Fingerprints[0].Hash = record.Backend

	for range 100 {
		record.Parameters = append(record.Parameters, QueryParameter{Value: strings.Repeat("x", 10000)})
	}
	monitor.Observe(record)

	observation := monitor.Recent(context.Background(), 1)[0]
	total := 0
	for _, parameter := range observation.Parameters {
		total += len(parameter.Value)
	}
	if len(observation.Parameters) > 32 ||
		total > 4096 ||
		len(observation.Fingerprint.Text) > 1024 ||
		len(observation.Fingerprint.Hash) > 64 ||
		len(observation.Backend) > 512 ||
		len(observation.BackendID) > 512 ||
		len(observation.SessionID) > 128 {
		t.Fatal("retention limits exceeded")
	}
	if !observation.Fingerprint.Truncated || !observation.Parameters[0].Truncated {
		t.Fatal("truncation was not visible")
	}

	if _, err := NewQueryMonitor(QueryMonitorConfig{HistorySize: -1}); err == nil {
		t.Fatal("negative history accepted")
	}
	if _, err := NewQueryMonitor(QueryMonitorConfig{HistorySize: 100001}); err == nil {
		t.Fatal("unbounded history accepted")
	}
}

func TestQueryHistoryConcurrentBoundedTraffic(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{HistorySize: 32, MaxKeys: 8})
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			record := baselineRecord("SELECT 1", fmt.Sprint(i), time.Millisecond)
			for range 1000 {
				monitor.Observe(record)
				if rows := monitor.Recent(ctx, 5); len(rows) > 5 {
					t.Error("snapshot limit")
				}
			}
		}(i)
	}
	wg.Wait()

	if len(monitor.Recent(ctx, 0)) != 32 || len(monitor.history.entries) != 32 {
		t.Fatal("history grew past capacity")
	}
}

func TestFilteredHistoryClonesOnlyRequestedMatches(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{HistorySize: 1000, CaptureParameters: true})

	record := baselineRecord("SELECT 1", "a", time.Millisecond)
	record.Parameters = []QueryParameter{{Value: "private"}}
	for i := 0; i < 1000; i++ {
		record.BackendDuration = time.Millisecond
		if i == 10 {
			record.BackendDuration = 2 * time.Second
		}
		record.RowCount = int64(i)
		monitor.Observe(record)
	}

	rows := monitor.RecentFiltered(context.Background(), 1, true, false)
	if len(rows) != 1 || rows[0].RowCount != 10 {
		t.Fatalf("filter before limit: %+v", rows)
	}

	rows[0].Parameters[0].Value = "changed"
	if monitor.RecentFiltered(context.Background(), 1, true, false)[0].Parameters[0].Value != "private" {
		t.Fatal("snapshot alias")
	}
}

func BenchmarkQueryHistoryConcurrent(b *testing.B) {
	monitor, err := NewQueryMonitor(QueryMonitorConfig{})
	if err != nil {
		b.Fatal(err)
	}
	record := baselineRecord("SELECT 1", "a", time.Millisecond)

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			monitor.Observe(record)
		}
	})
}
