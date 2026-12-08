package core

import (
	"context"
	"net"
	"time"
)

// Adapter creates an engine-specific client session. It owns any upstream
// connections it opens, but the Server retains ownership of client.
type Adapter interface {
	// Accept authenticates the client and returns a query-ready session.
	// Cancellation must interrupt the handshake. No resources remain on failure.
	Accept(ctx context.Context, client net.Conn) (AdapterSession, error)
}

// AdapterSession relays one client's protocol. It is used by one goroutine.
type AdapterSession interface {
	// RunLoop relays messages until disconnect, cancellation, or an unrecoverable
	// error. onQuery runs synchronously for each completed query cycle.
	RunLoop(ctx context.Context, onQuery func(QueryRecord)) error
	// Close releases upstream resources after RunLoop returns; it is idempotent.
	Close() error
}

// QueryRecord is engine-neutral observability data for a completed query cycle.
type QueryRecord struct {
	// SQL is the query text. It must only appear in Debug logs.
	SQL string
	// Duration is the monotonic elapsed time for the query cycle.
	Duration time.Duration
	// RowCount counts result rows, excluding command tags.
	RowCount int64
	// Err describes a database error. Error text may contain sensitive values.
	Err error
	// BackendID identifies the leased upstream for transaction diagnostics.
	BackendID string
}
