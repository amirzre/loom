package core

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
)

type queryRecordsAdapter struct{ records []QueryRecord }

func (a queryRecordsAdapter) Accept(context.Context, net.Conn) (AdapterSession, error) {
	return a, nil
}

func (a queryRecordsAdapter) RunLoop(_ context.Context, observe func(QueryRecord)) error {
	for _, record := range a.records {
		observe(record)
	}
	return nil
}

func (queryRecordsAdapter) Close() error { return nil }

func TestQueryLoggingNeverExposesLiteralsOrBackendErrors(t *testing.T) {
	var out bytes.Buffer

	logger := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))

	server := NewServer(ServerConfig{Adapter: queryRecordsAdapter{records: []QueryRecord{
		{SQL: "SELECT 'private-value'", Err: errors.New("invalid input: private-value")},
		{SQL: "SELECT 'private-value"},
		{SQL: "SELECT 1; SELECT 2"},
	}}}, logger)

	if err := server.serveProtocol(context.Background(), nil, logger, "test"); err != nil {
		t.Fatal(err)
	}

	// Logging a record directly must redact SQL and error text through LogValue.
	logger.Info("structured record", "query", QueryRecord{
		SQL: "SELECT 'private-value'",
		Err: errors.New("private-value"),
	})

	if strings.Contains(out.String(), "private-value") {
		t.Fatalf("sensitive value reached query logs: %s", out.String())
	}

	if !strings.Contains(out.String(), "fingerprint") || !strings.Contains(out.String(), "SELECT ?") {
		t.Fatal("safe query shape missing")
	}
}
