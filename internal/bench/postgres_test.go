package bench

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
)

// TestPostgresCloseJoinsAsyncCleanup reproduces pgx's real asynchronous close
// path: its cancel dial is gated after the timed-out query returns. A closed
// handle must not let our close return before that cleanup finishes.
func TestPostgresCloseJoinsAsyncCleanup(t *testing.T) {
	client, server := net.Pipe()
	gate := make(chan struct{})
	cancelStarted := make(chan struct{})
	serverDone := make(chan struct{})
	var release sync.Once
	closeFixture := func() {
		release.Do(func() {
			close(gate)
			// pgx v5.13 drains the socket after Terminate; close the fake server so
			// cleanup finishes promptly once the gate is released.
			_ = server.Close()
		})
	}
	defer func() {
		closeFixture()
		_ = client.Close()
		<-serverDone
	}()

	go func() {
		defer close(serverDone)
		backend := pgproto3.NewBackend(server, server)
		if _, err := backend.ReceiveStartupMessage(); err != nil {
			return
		}
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := backend.Flush(); err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, server)
	}()

	config, err := pgx.ParseConfig("postgres://bench@localhost/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	config.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return client, nil
		}
		close(cancelStarted)
		select {
		case <-gate:
			return nil, errors.New("cancel unavailable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	setup, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	conn, err := connectPostgres(setup, config)
	if err != nil {
		t.Fatal(err)
	}

	queryCtx, stopQuery := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stopQuery()
	if err := conn.executeQuery(queryCtx, "SELECT 1"); err == nil {
		t.Fatal("query should time out")
	}
	select {
	case <-cancelStarted:
	case <-time.After(time.Second):
		t.Fatal("driver async cancellation not started")
	}

	closed := make(chan error, 1)
	go func() { closed <- conn.close(setup) }()
	select {
	case err := <-closed:
		t.Fatalf("close returned before driver cleanup: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	closeFixture()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not join driver cleanup")
	}
}
