package postgres_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/amirzre/loom/internal/postgres"
)

// newTestBackendConn creates a BackendConn connected via net.Pipe() to a
// simulated PostgreSQL backend (pgproto3.Backend).
func newTestBackendConn(t *testing.T) (bc *postgres.BackendConn, sim *pgproto3.Backend) {
	t.Helper()
	loomSide, pgSide := net.Pipe()
	t.Cleanup(func() { loomSide.Close(); pgSide.Close() })

	fe := pgproto3.NewFrontend(loomSide, loomSide)
	bc = postgres.NewBackendConn(fe, loomSide, "fake:5432")
	sim = pgproto3.NewBackend(pgSide, pgSide)
	return bc, sim
}

func TestBackendConnExecSuccess(t *testing.T) {
	bc, sim := newTestBackendConn(t)

	go func() {
		msg, err := sim.Receive()
		if err != nil {
			t.Logf("fake backend recv: %v", err)
			return
		}
		if _, ok := msg.(*pgproto3.Query); !ok {
			t.Logf("expected Query, got %T", msg)
			return
		}
		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.CommandComplete{CommandTag: []byte("UPDATE 1")},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}
		_ = sim.Flush()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := bc.Exec(ctx, "UPDATE t SET v = 1 WHERE id = 99"); err != nil {
		t.Errorf("Exec() unexpected error: %v", err)
	}
}

func TestBackendConnExecBackendError(t *testing.T) {
	bc, sim := newTestBackendConn(t)

	go func() {
		_, _ = sim.Receive()
		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.ErrorResponse{
				Severity: "ERROR",
				Code:     "42P01",
				Message:  "relation \"no_table\" does not exist",
			},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}
		_ = sim.Flush()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := bc.Exec(ctx, "UPDATE no_table SET v = 1")
	if err == nil {
		t.Fatal("Exec() expected error on ErrorResponse, got nil")
	}
}

func TestBackendConnPing(t *testing.T) {
	bc, sim := newTestBackendConn(t)

	go func() {
		msg, err := sim.Receive()
		if err != nil {
			t.Logf("fake backend recv: %v", err)
			return
		}
		q, ok := msg.(*pgproto3.Query)
		if !ok {
			t.Logf("expected *pgproto3.Query, got %T", msg)
			return
		}
		if q.String != "SELECT 1" {
			t.Logf("expected real ping query, got %q", q.String)
		}
		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}
		_ = sim.Flush()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := bc.Ping(ctx); err != nil {
		t.Errorf("Ping() unexpected error: %v", err)
	}
}

// TestPingExecutesRealQueryAndBoundsStalledPeer proves a probe is a real query
// and that a backend which accepts TCP but never answers is bounded.
func TestPingExecutesRealQueryAndBoundsStalledPeer(t *testing.T) {
	bc, sim := newTestBackendConn(t)

	queries := make(chan string, 1)
	go func() {
		msg, err := sim.Receive()
		if err != nil {
			queries <- "receive error"
			return
		}
		q, ok := msg.(*pgproto3.Query)
		if !ok {
			queries <- "not query"
			return
		}
		queries <- q.String
		// Deliberately never answer.
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	started := time.Now()
	err := bc.Ping(ctx)
	if query := <-queries; query != "SELECT 1" {
		t.Fatalf("probe did not execute real SQL: %q", query)
	}
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("stalled peer not bounded: %v", err)
	}
}

func TestBackendConnClose(t *testing.T) {
	bc, sim := newTestBackendConn(t)

	terminateSeen := make(chan struct{})
	go func() {
		defer close(terminateSeen)
		msg, err := sim.Receive()
		if err != nil {
			return
		}
		if _, ok := msg.(*pgproto3.Terminate); !ok {
			t.Logf("expected *pgproto3.Terminate, got %T", msg)
		}
	}()

	if err := bc.Close(); err != nil {
		t.Errorf("Close() unexpected error: %v", err)
	}

	select {
	case <-terminateSeen:
	case <-time.After(time.Second):
		t.Log("Terminate not seen by fake backend (connection closed before read)")
	}
}

func TestBackendConnFrontend(t *testing.T) {
	loomSide, pgSide := net.Pipe()
	defer loomSide.Close()
	defer pgSide.Close()

	fe := pgproto3.NewFrontend(loomSide, loomSide)
	bc := postgres.NewBackendConn(fe, loomSide, "fake:5432")

	if got := bc.Frontend(); got != fe {
		t.Error("Frontend() returned a different *pgproto3.Frontend than the one used at construction")
	}
}
