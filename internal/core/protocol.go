package core

import (
	"context"
	"log/slog"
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
	// error. onQuery runs synchronously for each observed execution or failed attempt.
	RunLoop(ctx context.Context, onQuery func(QueryRecord)) error
	// Close releases upstream resources after RunLoop returns; it is idempotent.
	Close() error
}

// QueryRecord is engine-neutral observability data for an execution or failed attempt.
type QueryRecord struct {
	// CacheHit identifies a replay that did not touch a backend.
	CacheHit bool `json:"cache_hit"`

	// CacheMiss identifies an eligible lookup that went to the backend.
	CacheMiss bool `json:"cache_miss"`

	// Class is the adapter's conservative execution classification. It is
	// Unknown unless the adapter classified the statement.
	Class QueryClass

	// Pool is the configured target that served the execution, or the policy
	// target for a rejected attempt. Empty means the single legacy backend.
	Pool string

	// SessionID identifies the owning client lifecycle.
	SessionID string

	// Parameters contains opted-in bounded Bind values. Structural logging
	// excludes them.
	Parameters QueryParameters

	// SQL is transient input for normalization. Never log it or retain it in history.
	SQL string

	// Fingerprints holds safe per-statement shapes. Nil lets the core normalize SQL.
	Fingerprints []Fingerprint

	// Duration is the monotonic elapsed time for the observed operation.
	Duration time.Duration

	// QueueDuration is capacity wait only, excluding dial/check and backend execution.
	QueueDuration time.Duration

	// ClientDuration is observed request transfer and response-write time, excluding
	// session idle. It reflects the client's network path, not database latency.
	ClientDuration time.Duration

	// Backend is the credential-free upstream identity used for baseline grouping.
	Backend string

	// BackendDuration ends at statement completion/error, excluding acquisition,
	// cleanup, and measured client writes.
	BackendDuration time.Duration

	// RowCount counts result rows, excluding command tags.
	RowCount int64

	// Err describes a database error. Error text may contain sensitive values.
	Err error

	// BackendID identifies the leased upstream for transaction diagnostics.
	BackendID string
}

// LogValue excludes transient SQL and backend error text at every log level.
func (q QueryRecord) LogValue() slog.Value {
	shapes := q.Fingerprints
	if len(shapes) == 0 {
		shapes = FingerprintSQL(q.SQL)
	}

	return slog.GroupValue(
		slog.Any("fingerprints", shapes),
		slog.String("pool", q.Pool),
		slog.String("class", q.Class.String()),
		slog.Duration("duration", q.Duration),
		slog.Duration("queue_duration", q.QueueDuration),
		slog.Duration("backend_duration", q.BackendDuration),
		slog.Duration("client_duration", q.ClientDuration),
		slog.Int64("rows", q.RowCount),
		slog.String("backend_id", q.BackendID),
		slog.Bool("error", q.Err != nil),
	)
}
