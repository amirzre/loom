package core

import (
	"context"
	"net"
	"time"
)

// Adapter is the factory for engine-specific proxy sessions.
type Adapter interface {
	// Accept wraps raw client and backend net.Conns, performs the
	// engine-specific startup/auth handshake on both sides.
	Accept(ctx context.Context, client, backend net.Conn) (Session, error)
}

// Session represents an authenticated proxy session between one client
// connection and one backend connection.
type Session interface {
	// RunLoop relays messages between the client and backend until the
	// client terminates the session (returns nil) or an unrecoverable
	// error occurs.
	RunLoop(ctx context.Context, onQuery func(QueryRecord)) error

	// Close releases any session-level resources.
	Close() error
}

// QueryRecord carries per-query observability data emitted by a Session
// during RunLoop.
type QueryRecord struct {
	// SQL is the raw query text for a simple Query message, or the
	// statement text from a Parse message in the extended protocol.
	SQL string

	// Duration is the elapsed wall time from when the query was first
	// forwarded to the backend until the ReadyForQuery acknowledgement
	// was received back from the backend.
	Duration time.Duration

	// RowCount is the number of data rows received for this query.
	// Zero for DDL, DML without RETURNING, and error responses.
	RowCount int64

	// Err is non-nil when the backend responded with an error for this
	// query.
	Err error
}
