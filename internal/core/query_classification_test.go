package core

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestQueryLoggingIncludesClassification(t *testing.T) {
	var out bytes.Buffer

	logger := slog.New(slog.NewJSONHandler(&out, nil))
	monitor, err := NewQueryMonitor(QueryMonitorConfig{
		SlowThreshold:     5 * time.Millisecond,
		AnomalyMultiplier: 3,
		MinSamples:        2,
		Window:            4,
		MaxKeys:           8,
	})
	if err != nil {
		t.Fatal(err)
	}

	server := NewServer(ServerConfig{
		QueryMonitor: monitor,
		Adapter: queryRecordsAdapter{records: []QueryRecord{
			{SQL: "SELECT 1", Backend: "db", BackendDuration: time.Millisecond},
			{SQL: "SELECT 1", Backend: "db", BackendDuration: time.Millisecond},
			{SQL: "SELECT 1", Backend: "db", BackendDuration: 10 * time.Millisecond},
			{SQL: "SELECT 2", Backend: "db", BackendDuration: 10 * time.Millisecond},
		}},
	}, logger)

	if err := server.serveProtocol(context.Background(), nil, logger); err != nil {
		t.Fatal(err)
	}

	logs := out.String()
	if !strings.Contains(logs, `"slow":true`) ||
		!strings.Contains(logs, `"anomalous":true`) ||
		!strings.Contains(logs, `"baseline_samples":2`) {
		t.Fatalf("classification fields missing: %s", logs)
	}

	// One warmed-up anomaly; the fresh slow shape must not be called anomalous.
	if got := strings.Count(logs, `"anomalous":true`); got != 1 {
		t.Fatalf("anomalous records = %d; want 1", got)
	}
	if got := strings.Count(logs, `"slow":true`); got != 2 {
		t.Fatalf("slow records = %d; want 2", got)
	}
}
