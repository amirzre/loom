package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// BackendConn is a live, poolable connection to a PostgreSQL backend.
type BackendConn struct {
	frontend          *pgproto3.Frontend
	conn              net.Conn
	addr              string
	parameterStatuses map[string]string
	processID         uint32
	txStatus          byte
}

// This constructor is used directly in tests; production code uses [Dialer]
// which also populates ParameterStatuses from the pgconn handshake.
func NewBackendConn(frontend *pgproto3.Frontend, conn net.Conn, addr string) *BackendConn {
	return &BackendConn{frontend: frontend, conn: conn, addr: addr}
}

// Frontend returns the underlying pgproto3.Frontend for direct protocol relay.
func (b *BackendConn) Frontend() *pgproto3.Frontend { return b.frontend }

// Conn returns the underlying net.Conn.
// Used by the adapter session for idle-in-transaction deadline management.
func (b *BackendConn) Conn() net.Conn { return b.conn }

// ParameterStatuses returns the PostgreSQL parameter status map received
// during the backend startup (e.g. server_version, client_encoding).
func (b *BackendConn) ParameterStatuses() map[string]string { return b.parameterStatuses }

// Exec implements [core.Backend]. It sends sql as a simple Query message,
// drains all responses, and returns any ErrorResponse as an error.
func (b *BackendConn) Exec(ctx context.Context, sql string) (result error) {
	defer func() {
		if result != nil && ctx.Err() != nil {
			result = fmt.Errorf("postgres backend exec: %w", ctx.Err())
		}
	}()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("postgres backend exec: %w", err)
	}

	stop := interruptIO(ctx, b.conn)
	defer stop()

	b.frontend.Send(&pgproto3.Query{String: sql})
	if err := b.frontend.Flush(); err != nil {
		return fmt.Errorf("postgres backend exec: flush: %w", err)
	}

	for {
		msg, err := b.frontend.Receive()
		if err != nil {
			return fmt.Errorf("postgres backend exec: recv: %w", err)
		}
		switch r := msg.(type) {
		case *pgproto3.ReadyForQuery:
			b.txStatus = r.TxStatus
			return nil
		case *pgproto3.ErrorResponse:
			drainErr := pgconn.ErrorResponseToPgError(r)
			if rerr := b.drainToReady(); rerr != nil {
				return rerr
			}
			return drainErr
		}
	}
}

// drainToReady discards backend messages until ReadyForQuery is received.
// Used to complete a protocol cycle after an ErrorResponse has already been
// noted.
func (b *BackendConn) drainToReady() error {
	for {
		msg, err := b.frontend.Receive()
		if err != nil {
			return fmt.Errorf("postgres backend drain: %w", err)
		}
		if ready, ok := msg.(*pgproto3.ReadyForQuery); ok {
			b.txStatus = ready.TxStatus
			return nil
		}
	}
}

// Reset rolls back any transaction, then clears prepared statements, session
// settings, temporary objects, advisory locks, and LISTEN subscriptions.
func (b *BackendConn) Reset(ctx context.Context) error {
	if err := b.Exec(ctx, "ROLLBACK"); err != nil {
		return fmt.Errorf("postgres reset rollback: %w", err)
	}
	if err := b.Exec(ctx, "DISCARD ALL"); err != nil {
		return fmt.Errorf("postgres reset discard: %w", err)
	}
	return nil
}

// Ping verifies a real query round trip and requires an idle transaction
// status. An empty query is not enough: it can succeed while actual statements
// fail or stall.
func (b *BackendConn) Ping(ctx context.Context) error {
	if err := b.Exec(ctx, "SELECT 1"); err != nil {
		return err
	}
	if b.txStatus != 'I' {
		return fmt.Errorf("postgres: ping found non-idle backend")
	}
	return nil
}

// Close immediately closes the socket. It never writes protocol buffers, so it
// can safely interrupt concurrent I/O during cancellation without blocking.
func (b *BackendConn) Close() error { return b.conn.Close() }

// ID returns the PostgreSQL backend PID for transaction diagnostics.
func (b *BackendConn) ID() string { return fmt.Sprintf("%s/%d", b.addr, b.processID) }

// Addr implements [core.Backend].
func (b *BackendConn) Addr() string { return b.addr }

// interruptIO is owned by the calling I/O operation. Its callback only sets
// deadlines; cleanup joins any running callback before clearing the deadline,
// preventing an old cancellation from poisoning a reused pooled connection.
func interruptIO(ctx context.Context, conn net.Conn) func() {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()); close(done) })
	return func() {
		if !stop() {
			<-done
		}
		_ = conn.SetDeadline(time.Time{})
	}
}

// Dialer implements [core.BackendDialer] for PostgreSQL.
//
// URL DSNs have their TLS policy parsed and frozen at construction. TLS is then
// negotiated in an owned dial callback before pgconn performs authentication;
// pgconn's own TLS handling is disabled for that connection. Keyword DSNs keep
// the standalone pgconn compatibility path.
type Dialer struct {
	dsn         string // PostgreSQL DSN passed to pgconn.Connect
	addr        string // "host:port" extracted from the DSN for Addr() logging
	maxMsgSize  int    // cap for pgproto3 message body sizes
	options     DialerOptions
	settings    *backendSettings
	settingsErr error
	config      *pgconn.Config
	urlDSN      bool
}

// NewDialer constructs a PostgreSQL Dialer. URL TLS material is snapshotted at
// construction, so replacing a CA file afterwards does not affect this dialer.
func NewDialer(dsn, addr string, maxMsgSize int) *Dialer {
	if maxMsgSize <= 0 {
		maxMsgSize = defaultMaxMessageSize
	}

	d := &Dialer{
		dsn:        dsn,
		addr:       addr,
		maxMsgSize: maxMsgSize,
		urlDSN:     strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://"),
	}

	if d.urlDSN {
		d.settings, d.settingsErr = parseBackendSettings(dsn)
		if d.settingsErr == nil {
			config, err := pgconn.ParseConfig(d.settings.cleanDSN)
			if err != nil {
				d.settingsErr = fmt.Errorf("postgres: invalid backend configuration")
			} else {
				d.config = config
			}
		}
	}
	return d
}

// DialerOptions injects bounded backend TLS observability.
type DialerOptions struct {
	// Metrics receives backend TLS failures; nil uses no-op instruments.
	Metrics core.Metrics
	// Logger receives secret-free TLS failure categories; nil disables these logs.
	Logger *slog.Logger
}

// NewDialerWithOptions validates and freezes TLS material before a pool starts.
// Certificate changes require a restart.
func NewDialerWithOptions(dsn, addr string, maxMsgSize int, options DialerOptions) (*Dialer, error) {
	d := NewDialer(dsn, addr, maxMsgSize)
	d.options = options
	if d.settingsErr != nil {
		return nil, d.settingsErr
	}
	return d, nil
}

// Dial implements [core.BackendDialer]. It establishes a new PostgreSQL
// connection (including the full startup/auth handshake) and hijacks the
// underlying raw connection so Loom can use pgproto3 directly for the query
// relay loop.
func (d *Dialer) Dial(ctx context.Context) (core.Backend, error) {
	pgConn, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}

	hc, err := pgConn.Hijack()
	if err != nil {
		_ = pgConn.Close(ctx)
		return nil, fmt.Errorf("postgres dialer: hijack: %w", err)
	}

	hc.Frontend.SetMaxBodyLen(d.maxMsgSize)

	return &BackendConn{
		frontend:          hc.Frontend,
		conn:              hc.Conn,
		addr:              d.addr,
		parameterStatuses: hc.ParameterStatuses,
		processID:         hc.PID,
		txStatus:          'I',
	}, nil
}

// connect negotiates TLS in an owned dial callback, then lets pgconn handle the
// startup and authentication exchange over the resulting connection.
func (d *Dialer) connect(ctx context.Context) (*pgconn.PgConn, error) {
	if !d.urlDSN {
		// Keep the standalone legacy keyword-DSN API; application config uses URLs.
		conn, err := pgconn.Connect(ctx, d.dsn)
		if err != nil {
			return nil, &backendConnectError{err}
		}
		return conn, nil
	}
	if d.settingsErr != nil {
		return nil, d.settingsErr
	}

	settings := d.settings
	cfg := d.config.Copy()

	metrics := d.options.Metrics
	if metrics == nil {
		metrics = core.NoopMetrics{}
	}

	originalDial := cfg.DialFunc
	useTLS := settings.mode != "disable" && settings.mode != "allow"

	cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := originalDial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if !useTLS {
			return conn, nil
		}

		secure, err := (&BackendTLS{
			Config:   settings.tlsConfig,
			Optional: settings.mode == "prefer" && !settings.direct,
			Direct:   settings.direct,
		}).upgrade(ctx, conn, metrics, d.options.Logger)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return secure, nil
	}

	conn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil && settings.mode == "allow" {
		// libpq's allow mode retries with TLS only when the server demands it.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "28000" {
			useTLS = true
			conn, err = pgconn.ConnectConfig(ctx, cfg)
		}
	}
	if err != nil {
		return nil, &backendConnectError{err}
	}
	return conn, nil
}

// backendConnectError keeps error text safe for logs while preserving the
// underlying typed cause for callers and diagnostics.
type backendConnectError struct{ cause error }

func (e *backendConnectError) Error() string {
	return "postgres dialer: backend connection failed"
}

func (e *backendConnectError) Unwrap() error { return e.cause }
