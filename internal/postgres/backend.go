package postgres

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// BackendConn is a live, poolable connection to a PostgreSQL backend.
type BackendConn struct {
	frontend *pgproto3.Frontend
	conn     net.Conn
	addr     string
}

// NewBackendConn constructs a BackendConn from an already-established and
// authenticated pgproto3.Frontend.
func NewBackendConn(frontend *pgproto3.Frontend, conn net.Conn, addr string) *BackendConn {
	return &BackendConn{frontend: frontend, conn: conn, addr: addr}
}

// Frontend returns the underlying pgproto3.Frontend for direct protocol relay.
func (b *BackendConn) Frontend() *pgproto3.Frontend { return b.frontend }

// Exec implements [core.Backend]. It sends sql as a simple Query message,
// drains all responses, and returns any ErrorResponse as an error.
func (b *BackendConn) Exec(ctx context.Context, sql string) error {
	b.applyDeadline(ctx)
	defer b.clearDeadline()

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
			return nil
		case *pgproto3.ErrorResponse:
			drainErr := fmt.Errorf("postgres backend exec: [%s] %s", r.Code, r.Message)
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
		if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
			return nil
		}
	}
}

// Ping implements [core.Backend]. It sends an empty query (";") which
// PostgreSQL answers with EmptyQueryResponse + ReadyForQuery, confirming
// the connection is alive with no visible side effects.
func (b *BackendConn) Ping(ctx context.Context) error {
	return b.Exec(ctx, ";")
}

// Close implements [core.Backend]. It sends a Terminate message (best effort)
// and closes the underlying network connection.
func (b *BackendConn) Close() error {
	b.frontend.Send(&pgproto3.Terminate{})
	_ = b.frontend.Flush()
	return b.conn.Close()
}

// Addr implements [core.Backend].
func (b *BackendConn) Addr() string { return b.addr }

// applyDeadline sets the connection's I/O deadline from ctx when ctx carries
// a deadline. Noop if ctx has no deadline.
func (b *BackendConn) applyDeadline(ctx context.Context) {
	if dl, ok := ctx.Deadline(); ok {
		_ = b.conn.SetDeadline(dl)
	}
}

// clearDeadline removes any deadline previously set by applyDeadline.
func (b *BackendConn) clearDeadline() {
	_ = b.conn.SetDeadline(time.Time{})
}

// Dialer implements [core.BackendDialer] for PostgreSQL.
type Dialer struct {
	dsn        string // PostgreSQL DSN passed to pgconn.Connect
	addr       string // "host:port" extracted from the DSN for Addr() logging
	maxMsgSize int    // cap for pgproto3 message body sizes
}

// NewDialer constructs a PostgreSQL Dialer.
func NewDialer(dsn, addr string, maxMsgSize int) *Dialer {
	if maxMsgSize <= 0 {
		maxMsgSize = defaultMaxMessageSize
	}
	return &Dialer{dsn: dsn, addr: addr, maxMsgSize: maxMsgSize}
}

// Dial implements [core.BackendDialer]. It establishes a new PostgreSQL
// connection (including the full startup/auth handshake) and hijacks the
// underlying raw connection so Loom can use pgproto3 directly for the query
// relay loop.
func (d *Dialer) Dial(ctx context.Context) (core.Backend, error) {
	pgConn, err := pgconn.Connect(ctx, d.dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres dialer: connect %s: %w", d.addr, err)
	}

	hc, err := pgConn.Hijack()
	if err != nil {
		_ = pgConn.Close(ctx)
		return nil, fmt.Errorf("postgres dialer: hijack: %w", err)
	}

	hc.Frontend.SetMaxBodyLen(d.maxMsgSize)

	return NewBackendConn(hc.Frontend, hc.Conn, d.addr), nil
}
