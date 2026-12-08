package core

import "context"

// Backend represents a single, live connection to one upstream database server.
type Backend interface {
	// Exec sends sql to the backend as a simple statement and discards all
	// response rows. Used for administrative commands such as ROLLBACK and
	// SET.
	Exec(ctx context.Context, sql string) error

	// Reset rolls back any open transaction and removes all per-client state.
	// Failure means the connection must be discarded. It respects cancellation.
	Reset(ctx context.Context) error

	// Ping verifies that the backend connection is still alive.
	Ping(ctx context.Context) error

	// Close permanently closes this backend connection, releasing OS resources.
	Close() error

	// Addr returns the backend server's network address ("host:port"),
	// used in structured log fields and metric labels.
	Addr() string
}

// BackendDialer creates new Backend connections on demand.
type BackendDialer interface {
	// Dial establishes a new, authenticated connection to the backend server.
	Dial(ctx context.Context) (Backend, error)
}
