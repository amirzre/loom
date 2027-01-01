package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/jackc/pgx/v5/pgproto3"
)

type wirePool struct {
	mu       sync.Mutex
	commands []string
	dials    atomic.Uint32
	workers  sync.WaitGroup
}

func (w *wirePool) Dial(ctx context.Context) (core.Backend, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	client, server := net.Pipe()
	id := w.dials.Add(1)
	w.workers.Add(1)

	go func() { defer w.workers.Done(); defer server.Close(); w.serve(server) }()

	b := NewBackendConn(pgproto3.NewFrontend(client, client), client, "fake:5432")
	b.processID = id
	b.parameterStatuses = map[string]string{"client_encoding": "UTF8", "server_version": "18.0"}

	return b, nil
}
func (w *wirePool) serve(conn net.Conn) {
	be := pgproto3.NewBackend(conn, conn)
	state := byte('I')
	prepared := map[string]string{}
	portals := map[string]string{}
	failed := false

	for {
		msg, err := be.Receive()
		if err != nil {
			return
		}

		switch m := msg.(type) {
		case *pgproto3.Query:
			w.mu.Lock()
			w.commands = append(w.commands, m.String)
			w.mu.Unlock()

			switch m.String {
			case "SELECT 1/0; SELECT 2":
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "22012", Message: "division by zero"})
				_ = be.Flush()
				return

			case "SELECT 1; SELECT disconnect":
				be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
				if err := be.Flush(); err != nil {
					return
				}
				time.Sleep(30 * time.Millisecond)
				return

			case "SELECT disconnect":
				// Give the failure a measurable duration on platforms with coarse
				// monotonic clock resolution, such as Windows.
				time.Sleep(20 * time.Millisecond)
				return

			case "SELECT delayed; SELECT fast":
				time.Sleep(40 * time.Millisecond)
				be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 0")})
				if err := be.Flush(); err != nil {
					return
				}
				// The final completion below belongs to the second statement.

			case "BEGIN":
				state = 'T'
			case "COMMIT", "ROLLBACK":
				state = 'I'
			case "DISCARD ALL":
				clear(prepared)
			case ";":
			case "FAIL":
				state = 'E'
				// Keep the error-observation timing test measurable on coarse clocks.
				time.Sleep(20 * time.Millisecond)
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "22012", Message: "division by zero"})
			default:
				be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("value"), DataTypeOID: 25}}})
				be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(m.String)}})
			}

			if m.String != "FAIL" {
				be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			}
			be.Send(&pgproto3.ReadyForQuery{TxStatus: state})

		case *pgproto3.Parse:
			// A stalled parse lets tests exercise replay timeouts.
			if m.Query == "STALL_PARSE" {
				var one [1]byte
				_, _ = conn.Read(one[:])
				return
			}
			if failed {
				continue
			}
			if m.Query == "FAIL_PARSE" {
				failed = true
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "42601", Message: "parse failed"})
			} else {
				prepared[m.Name] = m.Query
				be.Send(&pgproto3.ParseComplete{})
			}

		case *pgproto3.Bind:
			if failed {
				continue
			}
			if _, ok := prepared[m.PreparedStatement]; !ok {
				failed = true
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "26000", Message: "prepared statement missing"})
			} else {
				portals[m.DestinationPortal] = prepared[m.PreparedStatement]
				be.Send(&pgproto3.BindComplete{})
			}

		case *pgproto3.Describe:
			if !failed {
				be.Send(&pgproto3.NoData{})
			}

		case *pgproto3.Execute:
			if !failed {
				if portals[m.Portal] == "SELECT delayed" {
					time.Sleep(30 * time.Millisecond)
				}
				be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("prepared")}})
				if portals[m.Portal] == "SELECT fail_rows" {
					failed = true
					be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "22012", Message: "execution failed"})
				} else {
					be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
				}
			}

		case *pgproto3.Sync:
			failed = false
			be.Send(&pgproto3.ReadyForQuery{TxStatus: state})

		case *pgproto3.Flush:

		case *pgproto3.Close:
			if m.ObjectType == 'S' {
				delete(prepared, m.Name)
			}
			be.Send(&pgproto3.CloseComplete{})

		default:
			return
		}

		if _, flushOnly := msg.(*pgproto3.Flush); !flushOnly {
			if err := be.Flush(); err != nil {
				return
			}
		}
	}
}
func pooledFixture(t *testing.T, max int, idle time.Duration) (*Adapter, *wirePool, *core.Pool) {
	t.Helper()
	w := &wirePool{}
	logger := logging.New(logging.Config{Level: "error"})
	pool := core.NewPool(w, core.PoolConfig{MaxSize: max, MaxWait: time.Second}, logger)

	t.Cleanup(func() {
		_ = pool.Close()
		done := make(chan struct{})
		go func() { w.workers.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("backend goroutine did not exit")
		}
	})

	a := NewAdapter(AdapterConfig{
		Pool:           pool,
		User:           "loom",
		Database:       "loomdev",
		Password:       testPoolPassword,
		MaxMessageSize: 1024 * 1024,
		DialTimeout:    time.Second,
		Session:        core.SessionConfig{IdleInTransactionTimeout: idle},
	}, logger)

	return a, w, pool
}

type wireClient struct {
	fe      *pgproto3.Frontend
	conn    net.Conn
	done    chan error
	records chan core.QueryRecord
}

func pooledClient(t *testing.T, a *Adapter) *wireClient {
	return pooledClientObserved(t, a, nil)
}

func pooledClientObserved(t *testing.T, a *Adapter, observe func(core.QueryRecord)) *wireClient {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	c := &wireClient{
		fe:      pgproto3.NewFrontend(client, client),
		conn:    client,
		done:    make(chan error, 1),
		records: make(chan core.QueryRecord, 32),
	}

	go func() {
		defer server.Close()
		s, err := a.Accept(ctx, server)
		if err != nil {
			c.done <- err
			return
		}
		err = s.RunLoop(ctx, func(qr core.QueryRecord) {
			if observe != nil {
				observe(qr)
			}
			c.records <- qr
		})
		closeErr := s.Close()
		c.done <- errors.Join(err, closeErr)
	}()

	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		select {
		case err := <-c.done:
			_ = err
		case <-time.After(2 * time.Second):
			t.Error("client goroutine did not exit")
		}
	})

	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	c.fe.Send(&pgproto3.StartupMessage{
		ProtocolVersion: pgproto3.ProtocolVersionNumber,
		Parameters:      map[string]string{"user": "loom", "database": "loomdev"},
	})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := authenticateTestClient(c.fe, testPoolPassword); err != nil {
		t.Fatal(err)
	}

	for {
		msg, err := c.fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := msg.(*pgproto3.ErrorResponse); ok {
			t.Fatal(e.Message)
		}
		if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
			break
		}
	}
	return c
}
func (c *wireClient) query(sql string) error {
	c.fe.Send(&pgproto3.Query{String: sql})
	if err := c.fe.Flush(); err != nil {
		return err
	}

	var queryErr error
	for {
		msg, err := c.fe.Receive()
		if err != nil {
			return err
		}

		switch m := msg.(type) {
		case *pgproto3.ErrorResponse:
			queryErr = errors.New(m.Message)
		case *pgproto3.ReadyForQuery:
			return queryErr
		}
	}
}

func TestPoolingTransactionPinningAndRelease(t *testing.T) {
	a, w, _ := pooledFixture(t, 1, 0)
	first := pooledClient(t, a)
	second := pooledClient(t, a)

	for _, sql := range []string{"BEGIN", "BEGIN", "SELECT 1", "FAIL"} {
		err := first.query(sql)
		if sql != "FAIL" && err != nil {
			t.Fatal(err)
		}
		qr := <-first.records
		if qr.BackendID != "fake:5432/1" {
			t.Fatal("transaction changed backend", qr.BackendID)
		}
	}

	done := make(chan error, 1)

	go func() { done <- second.query("SELECT second") }()

	select {
	case err := <-done:
		t.Fatal("second query ran during transaction", err)
	case <-time.After(20 * time.Millisecond):
	}

	if err := first.query("ROLLBACK"); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter did not run after rollback")
	}

	if w.dials.Load() != 1 {
		t.Fatal("pool exceeded one backend")
	}
}

func TestPoolingDisconnectRollsBackAndReuses(t *testing.T) {
	a, w, _ := pooledFixture(t, 1, 0)
	first := pooledClient(t, a)

	if err := first.query("BEGIN"); err != nil {
		t.Fatal(err)
	}

	_ = first.conn.Close()
	second := pooledClient(t, a)

	if err := second.query("SELECT after_disconnect"); err != nil {
		t.Fatal(err)
	}
	if w.dials.Load() != 1 {
		t.Fatal("clean disconnect did not reuse backend")
	}

	w.mu.Lock()
	commands := strings.Join(w.commands, "|")
	w.mu.Unlock()

	if !strings.Contains(commands, "BEGIN|ROLLBACK|DISCARD ALL") {
		t.Fatal("transaction not rolled back before reuse", commands)
	}
}

func TestPoolingIdleTransactionTimeout(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 30*time.Millisecond)
	c := pooledClient(t, a)

	if err := c.query("BEGIN"); err != nil {
		t.Fatal(err)
	}

	msg, err := c.fe.Receive()
	if err != nil {
		t.Fatal(err)
	}

	response, ok := msg.(*pgproto3.ErrorResponse)
	if !ok || response.Code != "25P03" {
		t.Fatalf("got %T %+v", msg, msg)
	}

	second := pooledClient(t, a)
	if err := second.query("SELECT timeout_recovered"); err != nil {
		t.Fatal(err)
	}
}

func TestPoolingPreparedStatementsSurviveBackendReset(t *testing.T) {
	a, w, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	for i := 0; i < 2; i++ {
		if i == 0 {
			c.fe.Send(&pgproto3.Parse{Name: "stmt", Query: "SELECT $1"})
		}

		c.fe.Send(&pgproto3.Bind{PreparedStatement: "stmt"})
		c.fe.Send(&pgproto3.Execute{})
		c.fe.Send(&pgproto3.Sync{})

		if err := c.fe.Flush(); err != nil {
			t.Fatal(err)
		}

		for {
			msg, err := c.fe.Receive()
			if err != nil {
				t.Fatal(err)
			}
			if e, ok := msg.(*pgproto3.ErrorResponse); ok {
				t.Fatal(e.Message)
			}
			if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
				break
			}
		}

		qr := <-c.records
		if qr.SQL != "SELECT $1" || qr.RowCount != 1 {
			t.Fatalf("record %+v", qr)
		}
	}
	if w.dials.Load() != 1 {
		t.Fatal("backend not reused")
	}
}

func TestPoolingFlushAndMultiStatementPipeline(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)
	c.fe.Send(&pgproto3.Parse{Name: "one", Query: "SELECT one"})
	c.fe.Send(&pgproto3.Flush{})

	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	msg, err := c.fe.Receive()
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := msg.(*pgproto3.ParseComplete); !ok {
		t.Fatalf("got %T", msg)
	}

	for i := 0; i < 2; i++ {
		name := fmt.Sprintf("stmt%d", i)
		sql := fmt.Sprintf("SELECT %d", i)
		c.fe.Send(&pgproto3.Parse{Name: name, Query: sql})
		c.fe.Send(&pgproto3.Bind{PreparedStatement: name})
		c.fe.Send(&pgproto3.Execute{})
	}

	c.fe.Send(&pgproto3.Sync{})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	for {
		msg, err := c.fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
			break
		}
	}

	for i := 0; i < 2; i++ {
		qr := <-c.records
		if qr.SQL != fmt.Sprintf("SELECT %d", i) {
			t.Fatalf("merged statement: %+v", qr)
		}
	}
}

func TestAdapterPooledRequiresIdentityAndPassword(t *testing.T) {
	logger := logging.New(logging.Config{Level: "error"})
	pool := core.NewPool(&wirePool{}, core.PoolConfig{}, logger)
	defer pool.Close()

	for _, cfg := range []AdapterConfig{
		{Pool: pool},
		{Pool: pool, User: "loom", Database: "loomdev"},
		{Pool: pool, User: "loom", Password: testPoolPassword},
		{Pool: pool, Database: "loomdev", Password: testPoolPassword},
		{Pool: pool, User: "loom", Database: "loomdev", Password: testPoolPassword, MaxMessageSize: -1},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("unsafe configuration accepted")
				}
			}()
			NewAdapter(cfg, logger)
		}()
	}
}

func TestAdapterPooledRejectsWrongPassword(t *testing.T) {
	a, w, _ := pooledFixture(t, 1, 0)
	client, server := net.Pipe()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		session, err := a.Accept(ctx, server)
		if err == nil {
			_ = session.Close()
		}
		done <- err
	}()

	fe := pgproto3.NewFrontend(client, client)
	fe.Send(&pgproto3.StartupMessage{
		ProtocolVersion: pgproto3.ProtocolVersionNumber,
		Parameters:      map[string]string{"user": "loom", "database": "loomdev"},
	})
	if err := fe.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := authenticateTestClient(fe, "wrong-password"); err == nil {
		t.Fatal("wrong password was accepted")
	}
	if err := <-done; err == nil {
		t.Fatal("adapter accepted wrong password")
	}
	if w.dials.Load() != 0 {
		t.Fatalf("wrong password dialed %d backends", w.dials.Load())
	}
}

func TestAdapterPooledStartupRestrictions(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)

	for _, params := range []map[string]string{
		{"user": "other", "database": "loomdev"},
		{"user": "loom", "database": "other"},
		{"user": "loom", "database": "loomdev", "options": "-c search_path=other"},
	} {
		client, server := net.Pipe()

		done := make(chan error, 1)

		go func() { defer server.Close(); _, err := a.Accept(context.Background(), server); done <- err }()

		fe := pgproto3.NewFrontend(client, client)
		fe.Send(&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: params})
		if err := fe.Flush(); err != nil {
			t.Fatal(err)
		}

		msg, err := fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := msg.(*pgproto3.ErrorResponse); !ok {
			t.Fatalf("got %T", msg)
		}
		if err := <-done; err == nil {
			t.Fatal("startup accepted")
		}
		_ = client.Close()
	}
}

func TestBackendConnExecCancellationAndReset(t *testing.T) {
	t.Run("cancellation without deadline", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()

		b := NewBackendConn(pgproto3.NewFrontend(client, client), client, "fake")

		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan error, 1)

		go func() { done <- b.Exec(ctx, "SELECT blocked") }()
		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation ignored")
			}
		case <-time.After(time.Second):
			t.Fatal("I/O not canceled")
		}
	})
	t.Run("reset ordering", func(t *testing.T) {
		w := &wirePool{}
		backend, err := w.Dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := backend.Exec(context.Background(), "BEGIN"); err != nil {
			t.Fatal(err)
		}
		if err := backend.Reset(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := backend.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = backend.Close()
		w.workers.Wait()
		if strings.Join(w.commands, "|") != "BEGIN|ROLLBACK|DISCARD ALL|SELECT 1" {
			t.Fatal(w.commands)
		}
	})
}

func TestAdapterHandshakeCancellation(t *testing.T) {
	a := NewAdapter(AdapterConfig{}, logging.New(logging.Config{Level: "error"}))
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)

	go func() { _, err := a.Accept(ctx, server); done <- err }()
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("handshake cancellation ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("handshake blocked")
	}
}
