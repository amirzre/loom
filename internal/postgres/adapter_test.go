package postgres_test

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5/pgproto3"
)

// pipeConn creates a pair of connected net.Conns using net.Pipe().
// clientSide is what a real client (e.g. psql) writes to.
// serverSide is what Loom sees as the "client connection".
func pipeConn(t *testing.T) (clientSide, serverSide net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

// newTestAdapter returns an Adapter with a small MaxMessageSize for tests.
func newTestAdapter() *postgres.Adapter {
	return postgres.NewAdapter(postgres.AdapterConfig{
		MaxMessageSize: 1 * 1024 * 1024,
	})
}

// startupParams is a minimal set of parameters a real client sends.
var startupParams = map[string]string{
	"user":     "loom",
	"database": "loomdev",
}

// simulateBackendAuth simulates what a real PostgreSQL backend does after
// receiving a StartupMessage: sends AuthenticationOk, a ParameterStatus,
// BackendKeyData, and ReadyForQuery.
func simulateBackendAuth(t *testing.T, backendServerSide net.Conn) {
	t.Helper()
	sim := pgproto3.NewBackend(backendServerSide, backendServerSide)

	startupMsg, err := sim.ReceiveStartupMessage()
	if err != nil {
		t.Logf("simulateBackendAuth: read startup: %v", err)
		return
	}
	if _, ok := startupMsg.(*pgproto3.StartupMessage); !ok {
		t.Logf("simulateBackendAuth: expected StartupMessage, got %T", startupMsg)
		return
	}

	for _, m := range []pgproto3.BackendMessage{
		&pgproto3.AuthenticationOk{},
		&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0"},
		&pgproto3.BackendKeyData{ProcessID: 42, SecretKey: []byte{0, 0, 4, 210}},
		&pgproto3.ReadyForQuery{TxStatus: 'I'},
	} {
		sim.Send(m)
	}
	if err := sim.Flush(); err != nil {
		t.Logf("simulateBackendAuth: flush: %v", err)
	}
}

func TestAdapterAcceptPlainStartup(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	go simulateBackendAuth(t, backendServerSide)

	go func() {
		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})
		if err := fe.Flush(); err != nil {
			t.Logf("client flush startup: %v", err)
			return
		}
		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				return
			}
		}
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	session, err := adapter.Accept(ctx, serverSide, backendClient)
	if err != nil {
		t.Fatalf("Accept() error: %v", err)
	}
	if session == nil {
		t.Fatal("Accept() returned nil session")
	}
	session.Close()
}

func TestAdapterAcceptSSLRejection(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	go simulateBackendAuth(t, backendServerSide)

	go func() {
		sslRequest := []byte{0, 0, 0, 8, 4, 210, 22, 47}
		if _, err := clientSide.Write(sslRequest); err != nil {
			return
		}

		resp := make([]byte, 1)

		if _, err := io.ReadFull(clientSide, resp); err != nil {
			return
		}
		if resp[0] != 'N' {
			t.Errorf("expected 'N' SSL rejection byte, got %q", resp[0])
			return
		}

		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})

		if err := fe.Flush(); err != nil {
			return
		}

		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				return
			}
		}
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	session, err := adapter.Accept(ctx, serverSide, backendClient)
	if err != nil {
		t.Fatalf("Accept() after SSLRequest error: %v", err)
	}
	session.Close()
}

func TestAdapterAcceptBackendAuthError(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	go func() {
		sim := pgproto3.NewBackend(backendServerSide, backendServerSide)
		_, _ = sim.ReceiveStartupMessage()
		sim.Send(&pgproto3.ErrorResponse{
			Severity: "FATAL",
			Code:     "28P01",
			Message:  "password authentication failed",
		})
		_ = sim.Flush()
	}()

	go func() {
		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})
		_ = fe.Flush()
		fe.Receive()
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, err := adapter.Accept(ctx, serverSide, backendClient)
	if err == nil {
		t.Fatal("expected error when backend rejects auth, got nil")
	}
}

func TestSessionRunLoopSimpleQuery(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	go simulateBackendAuth(t, backendServerSide)

	var clientSQL string
	clientDone := make(chan struct{})

	go func() {
		defer close(clientDone)
		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})
		_ = fe.Flush()

		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		clientSQL = "SELECT 1"
		fe.Send(&pgproto3.Query{String: clientSQL})
		_ = fe.Flush()

		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		fe.Send(&pgproto3.Terminate{})
		_ = fe.Flush()
	}()

	go func() {
		sim := pgproto3.NewBackend(backendServerSide, backendServerSide)

		time.Sleep(100 * time.Millisecond)
		msg, err := sim.Receive()
		if err != nil {
			return
		}
		if _, ok := msg.(*pgproto3.Query); !ok {
			return
		}

		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("?column?")}}},
			&pgproto3.DataRow{Values: [][]byte{[]byte("1")}},
			&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}
		_ = sim.Flush()

		sim.Receive()
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	session, err := adapter.Accept(ctx, serverSide, backendClient)
	if err != nil {
		t.Fatalf("Accept() error: %v", err)
	}
	defer session.Close()

	var gotRecord core.QueryRecord
	err = session.RunLoop(ctx, func(qr core.QueryRecord) {
		gotRecord = qr
	})

	if err != nil {
		t.Errorf("RunLoop() error: %v", err)
	}

	<-clientDone

	if gotRecord.SQL != clientSQL {
		t.Errorf("QueryRecord.SQL = %q; want %q", gotRecord.SQL, clientSQL)
	}
	if gotRecord.RowCount != 1 {
		t.Errorf("QueryRecord.RowCount = %d; want 1", gotRecord.RowCount)
	}
	if gotRecord.Err != nil {
		t.Errorf("QueryRecord.Err = %v; want nil", gotRecord.Err)
	}
}

func TestSessionRunLoopTerminate(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	go simulateBackendAuth(t, backendServerSide)

	go func() {
		sim := pgproto3.NewBackend(backendServerSide, backendServerSide)
		time.Sleep(50 * time.Millisecond)
		sim.Receive()
	}()

	go func() {
		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})
		_ = fe.Flush()
		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		fe.Send(&pgproto3.Terminate{})
		_ = fe.Flush()
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	session, err := adapter.Accept(ctx, serverSide, backendClient)
	if err != nil {
		t.Fatalf("Accept() error: %v", err)
	}
	defer session.Close()

	err = session.RunLoop(ctx, nil)
	if err != nil {
		t.Errorf("RunLoop() after Terminate = %v; want nil", err)
	}
}

func containsAny(s string, substrings ...string) bool {
	for _, sub := range substrings {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}

func TestSessionRunLoopExtendedProtocol(t *testing.T) {
	clientSide, serverSide := pipeConn(t)
	backendClient, backendServerSide := pipeConn(t)

	const stmt = "SELECT $1::text"

	go func() {
		sim := pgproto3.NewBackend(backendServerSide, backendServerSide)

		startupMsg, err := sim.ReceiveStartupMessage()
		if err != nil {
			t.Logf("backend: startup recv: %v", err)
			return
		}

		if _, ok := startupMsg.(*pgproto3.StartupMessage); !ok {
			t.Logf("backend: expected StartupMessage, got %T", startupMsg)
			return
		}

		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.AuthenticationOk{},
			&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0"},
			&pgproto3.BackendKeyData{ProcessID: 42, SecretKey: []byte{0, 0, 4, 210}},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}

		if err := sim.Flush(); err != nil {
			t.Logf("backend: auth flush: %v", err)
			return
		}

		for {
			msg, err := sim.Receive()
			if err != nil {
				t.Logf("backend: extended recv: %v", err)
				return
			}
			if _, ok := msg.(*pgproto3.Sync); ok {
				break
			}
		}

		for _, m := range []pgproto3.BackendMessage{
			&pgproto3.ParseComplete{},
			&pgproto3.BindComplete{},
			&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("?column?")}}},
			&pgproto3.DataRow{Values: [][]byte{[]byte("hello")}},
			&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
			&pgproto3.ReadyForQuery{TxStatus: 'I'},
		} {
			sim.Send(m)
		}

		if err := sim.Flush(); err != nil {
			t.Logf("backend: extended flush: %v", err)
			return
		}

		sim.Receive()
	}()

	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		fe := pgproto3.NewFrontend(clientSide, clientSide)
		fe.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber,
			Parameters:      startupParams,
		})
		_ = fe.Flush()

		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		for _, m := range []pgproto3.FrontendMessage{
			&pgproto3.Parse{Name: "", Query: stmt},
			&pgproto3.Bind{},
			&pgproto3.Describe{ObjectType: 'P'},
			&pgproto3.Execute{},
			&pgproto3.Sync{},
		} {
			fe.Send(m)
		}
		_ = fe.Flush()

		for {
			msg, err := fe.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		fe.Send(&pgproto3.Terminate{})
		_ = fe.Flush()
	}()

	adapter := newTestAdapter()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	session, err := adapter.Accept(ctx, serverSide, backendClient)
	if err != nil {
		t.Fatalf("Accept() error: %v", err)
	}
	defer session.Close()

	var gotRecord core.QueryRecord
	err = session.RunLoop(ctx, func(qr core.QueryRecord) {
		gotRecord = qr
	})

	if err != nil {
		t.Errorf("RunLoop() error: %v", err)
	}

	<-clientDone

	if gotRecord.SQL != stmt {
		t.Errorf("QueryRecord.SQL = %q; want %q", gotRecord.SQL, stmt)
	}
	if gotRecord.RowCount != 1 {
		t.Errorf("QueryRecord.RowCount = %d; want 1", gotRecord.RowCount)
	}
	if gotRecord.Err != nil {
		t.Errorf("QueryRecord.Err = %v; want nil", gotRecord.Err)
	}
}
