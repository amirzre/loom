package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

type timedBackend struct {
	pingEntered chan struct{}
	pingRelease chan struct{}
}

func (*timedBackend) Exec(ctx context.Context, _ string) error { return ctx.Err() }
func (*timedBackend) Reset(ctx context.Context) error          { return ctx.Err() }
func (*timedBackend) Addr() string                             { return "timed:5432" }
func (*timedBackend) Close() error                             { return nil }

func (b *timedBackend) Ping(ctx context.Context) error {
	if b.pingEntered == nil {
		return nil
	}

	close(b.pingEntered)

	select {
	case <-b.pingRelease:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type timedDialer struct{ backend *timedBackend }

func (d timedDialer) Dial(ctx context.Context) (Backend, error) {
	return d.backend, ctx.Err()
}

func waitForTimedWaiter(t *testing.T, p *Pool) {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		waiters := p.waiters
		p.mu.Unlock()
		if waiters > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("acquisition did not queue")
}

func TestAcquireWithTimingExcludesHealthChecks(t *testing.T) {
	backend := &timedBackend{
		pingEntered: make(chan struct{}),
		pingRelease: make(chan struct{}),
	}
	pool := NewPool(timedDialer{backend}, PoolConfig{MaxSize: 1, MaxWait: time.Second}, lifecycleLogger())
	defer func() { _ = pool.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Release(first, nil)

	type result struct {
		timing  AcquisitionTiming
		elapsed time.Duration
		err     error
	}
	results := make(chan result, 1)
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		start := time.Now()
		next, timing, err := pool.AcquireWithTiming(ctx)
		if next != nil {
			pool.Release(next, nil)
		}
		results <- result{timing: timing, elapsed: time.Since(start), err: err}
	}()
	defer func() { cancel(); <-finished }()

	waitForTimedWaiter(t, pool)
	time.Sleep(10 * time.Millisecond)
	pool.Release(first, nil)

	select {
	case <-backend.pingEntered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	time.Sleep(30 * time.Millisecond)
	close(backend.pingRelease)

	got := <-results
	if got.err != nil ||
		got.timing.QueueDuration < 10*time.Millisecond ||
		got.elapsed-got.timing.QueueDuration < 25*time.Millisecond {
		t.Fatalf("queue and I/O mixed: %+v", got)
	}
}

func TestCanceledAcquireRetainsQueueTiming(t *testing.T) {
	pool := NewPool(
		timedDialer{&timedBackend{}},
		PoolConfig{MaxSize: 1, MaxWait: time.Second},
		lifecycleLogger(),
	)
	defer func() { _ = pool.Close() }()

	first, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Release(first, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	finished := make(chan struct{})
	results := make(chan struct {
		timing AcquisitionTiming
		err    error
	}, 1)

	go func() {
		defer close(finished)

		_, timing, err := pool.AcquireWithTiming(ctx)
		results <- struct {
			timing AcquisitionTiming
			err    error
		}{timing: timing, err: err}
	}()
	defer func() { cancel(); <-finished }()

	waitForTimedWaiter(t, pool)
	cancel()

	got := <-results
	if !errors.Is(got.err, context.Canceled) || got.timing.QueueDuration <= 0 {
		t.Fatalf("canceled wait missing: %+v", got)
	}
}

func TestSessionAcquireWithTimingReusesPinnedLease(t *testing.T) {
	pool := NewPool(
		timedDialer{&timedBackend{}},
		PoolConfig{MaxSize: 1},
		lifecycleLogger(),
	)
	defer func() { _ = pool.Close() }()

	session := NewSession(pool, SessionConfig{}, lifecycleLogger())
	session.Authenticate()
	defer func() { _ = session.Close(context.Background(), nil) }()

	first, _, err := session.AcquireWithTiming(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Complete(context.Background(), TransactionOpen); err != nil {
		t.Fatal(err)
	}

	again, timing, err := session.AcquireWithTiming(context.Background())
	if err != nil || again != first || timing.QueueDuration != 0 {
		t.Fatalf("pinned lease queued: %+v %v", timing, err)
	}
}
