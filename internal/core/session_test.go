package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

type sessionBackend struct {
	*fakeBackend
	resets   atomic.Int32
	resetErr error
}

func (b *sessionBackend) Reset(ctx context.Context) error {
	b.resets.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.resetErr
}

func TestSessionTransactionLifecycle(t *testing.T) {
	for _, state := range []core.TransactionState{core.TransactionOpen, core.TransactionFailed} {
		t.Run(map[core.TransactionState]string{core.TransactionOpen: "open", core.TransactionFailed: "failed"}[state], func(t *testing.T) {
			b := &sessionBackend{fakeBackend: newFakeBackend()}
			p := newPool(t, core.PoolConfig{MaxSize: 1}, newFakeDialer(b))
			s := core.NewSession(p, core.SessionConfig{IdleInTransactionTimeout: time.Second}, discardLogger())

			ctx := context.Background()
			if _, err := s.Acquire(ctx); err == nil {
				t.Fatal("acquired before authentication")
			}
			s.Authenticate()

			first, err := s.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Complete(ctx, state); err != nil {
				t.Fatal(err)
			}
			if s.State() != state || s.IdleDeadline().IsZero() {
				t.Fatal("transaction state/deadline missing")
			}

			again, err := s.Acquire(ctx)
			if err != nil || again != first {
				t.Fatal("transaction moved backends", err)
			}
			if _, err := p.Acquire(ctx); !errors.Is(err, core.ErrExhausted) {
				t.Fatal("pinned lease available to another client", err)
			}
			if err := s.Complete(ctx, core.TransactionIdle); err != nil {
				t.Fatal(err)
			}
			if b.resets.Load() != 1 || !s.IdleDeadline().IsZero() {
				t.Fatal("idle connection not reset")
			}

			next, err := p.Acquire(ctx)
			if err != nil || next != first {
				t.Fatal("idle backend not reusable", err)
			}

			p.Release(next, nil)

			if err := s.Close(ctx, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(ctx, nil); err != nil {
				t.Fatal("non-idempotent close", err)
			}
			if _, err := s.Acquire(ctx); !errors.Is(err, core.ErrSessionClosed) {
				t.Fatal(err)
			}
		})
	}
}

func TestSessionDisconnectCleanup(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		damage, errorOnReset error
		wantClosed           bool
	}{
		{name: "transaction rolled back"},
		{name: "incomplete cycle discarded", damage: errors.New("I/O interrupted"), wantClosed: true},
		{name: "failed rollback discarded", errorOnReset: errors.New("reset failed"), wantClosed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &sessionBackend{fakeBackend: newFakeBackend(), resetErr: tc.errorOnReset}
			p := newPool(t, core.PoolConfig{MaxSize: 1}, newFakeDialer(b))
			s := core.NewSession(p, core.SessionConfig{}, discardLogger())
			s.Authenticate()

			if _, err := s.Acquire(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := s.Complete(context.Background(), core.TransactionOpen); err != nil {
				t.Fatal(err)
			}
			err := s.Close(context.Background(), tc.damage)
			if (err != nil) != tc.wantClosed || b.isClosed() != tc.wantClosed {
				t.Fatalf("err=%v closed=%v", err, b.isClosed())
			}
			if tc.damage != nil && b.resets.Load() != 0 {
				t.Fatal("reset attempted on uncertain protocol state")
			}
		})
	}
}

func TestSessionInvalidOperations(t *testing.T) {
	p := newPool(t, core.PoolConfig{}, newFakeDialer())
	s := core.NewSession(p, core.SessionConfig{}, discardLogger())
	s.Authenticate()

	if err := s.Complete(context.Background(), core.TransactionIdle); err == nil {
		t.Fatal("complete without lease succeeded")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(context.Background(), core.TransactionState(99)); err == nil {
		t.Fatal("invalid state accepted")
	}
	if err := s.Close(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(context.Background(), core.TransactionIdle); !errors.Is(err, core.ErrSessionClosed) {
		t.Fatal(err)
	}
}
