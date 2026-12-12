package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// ErrIdleInTransaction identifies a session terminated for an idle open transaction.
var ErrIdleInTransaction = errors.New("session: idle-in-transaction timeout")

// ErrSessionClosed means a session cannot acquire another backend.
var ErrSessionClosed = errors.New("session: closed")

// TransactionState describes transaction ownership without engine-specific wire bytes.
type TransactionState uint8

const (
	// TransactionIdle means the backend can be reset and returned.
	TransactionIdle TransactionState = iota
	// TransactionOpen means all subsequent statements must use this backend.
	TransactionOpen
	// TransactionFailed means a transaction needs rollback and remains pinned.
	TransactionFailed
)

// SessionConfig holds transaction lifecycle limits.
type SessionConfig struct {
	// IdleInTransactionTimeout bounds idle time after an open/failed transaction's
	// last completed cycle. Zero disables it; active query execution is excluded.
	IdleInTransactionTimeout time.Duration
}

// Session manages transaction-scoped leases. The adapter is its sole owner;
// callers must serialize methods. No goroutines are created by Session.
type Session struct {
	pool *Pool
	// leasePool owns the current backend; it can differ from pool when a
	// router selects a replica for independent reads.
	leasePool     *Pool
	cfg           SessionConfig
	log           *slog.Logger
	backend       Backend
	state         TransactionState
	authenticated bool
	closed        bool
	idleSince     time.Time
}

// NewSession creates an unauthenticated session; Authenticate follows a successful
// adapter handshake. A nil pool/logger or negative timeout panics.
func NewSession(pool *Pool, cfg SessionConfig, log *slog.Logger) *Session {
	if pool == nil || log == nil || cfg.IdleInTransactionTimeout < 0 {
		panic("core: invalid session configuration")
	}
	return &Session{pool: pool, cfg: cfg, log: log}
}

// Authenticate marks a successful adapter handshake. Repeated calls are harmless.
func (s *Session) Authenticate() {
	if !s.closed {
		s.authenticated = true
	}
}

// Acquire leases a backend or returns the transaction's existing lease.
func (s *Session) Acquire(ctx context.Context) (Backend, error) {
	backend, _, err := s.AcquireWithTiming(ctx)
	return backend, err
}

// AcquireWithTiming reports capacity queueing when taking a lease from the
// session's default pool.
func (s *Session) AcquireWithTiming(ctx context.Context) (Backend, AcquisitionTiming, error) {
	return s.AcquireFrom(ctx, s.pool)
}

// AcquireFrom takes a new lease from pool and remembers it for release. An
// existing lease always wins, including incomplete cycles and failed
// transactions, so a routed session cannot migrate mid-transaction.
func (s *Session) AcquireFrom(ctx context.Context, pool *Pool) (Backend, AcquisitionTiming, error) {
	var timing AcquisitionTiming

	if err := ctx.Err(); err != nil {
		return nil, timing, fmt.Errorf("session: acquire: %w", err)
	}
	if s.closed {
		return nil, timing, ErrSessionClosed
	}
	if !s.authenticated {
		return nil, timing, fmt.Errorf("session: acquire before authentication")
	}
	if s.backend != nil {
		return s.backend, timing, nil
	}
	if pool == nil {
		return nil, timing, fmt.Errorf("session: missing target pool")
	}

	b, timing, err := pool.AcquireWithTiming(ctx)
	if err != nil {
		return nil, timing, fmt.Errorf("session: acquire: %w", err)
	}

	s.backend = b
	s.leasePool = pool
	s.log.Debug("session acquired backend", "backend_addr", b.Addr())
	return b, timing, nil
}

// Complete applies the adapter's authoritative transaction state. Open and failed
// transactions retain their lease; idle backends are reset before pool reuse.
func (s *Session) Complete(ctx context.Context, state TransactionState) error {
	if s.closed {
		return ErrSessionClosed
	}
	if s.backend == nil {
		return fmt.Errorf("session: complete without backend")
	}
	if state > TransactionFailed {
		return fmt.Errorf("session: invalid transaction state")
	}

	s.state = state
	s.idleSince = time.Now()

	if state != TransactionIdle {
		return nil
	}
	return s.release(ctx, nil)
}

// State reports the transaction state from the last completed protocol cycle.
func (s *Session) State() TransactionState { return s.state }

// IdleDeadline returns the deadline for reading the next request in a transaction.
// A zero result means the session is idle outside a transaction or timeout is disabled.
func (s *Session) IdleDeadline() time.Time {
	if s.state == TransactionIdle || s.cfg.IdleInTransactionTimeout == 0 {
		return time.Time{}
	}
	return s.idleSince.Add(s.cfg.IdleInTransactionTimeout)
}

// Close ends the session. A non-nil damage error discards the backend; otherwise
// Reset rolls back any open transaction and clears session state before reuse.
func (s *Session) Close(ctx context.Context, damage error) error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.release(ctx, damage)
}

func (s *Session) release(ctx context.Context, damage error) error {
	if s.backend == nil {
		return nil
	}

	b := s.backend
	s.backend = nil

	if damage == nil {
		if s.state != TransactionIdle {
			s.log.Info("rolling back disconnected transaction", "backend_addr", b.Addr())
		}
		damage = b.Reset(ctx)
	}

	owner := s.leasePool
	if owner == nil {
		owner = s.pool
	}
	s.leasePool = nil

	owner.Release(b, damage)
	if damage != nil {
		s.log.Warn("discarded session backend")
		return fmt.Errorf("session: release: %w", damage)
	}
	return nil
}
