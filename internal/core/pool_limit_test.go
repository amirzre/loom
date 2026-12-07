package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/logging"
)

type limitedBackend struct {
	closed atomic.Bool
	ping   func(context.Context) error
	close  func()
}

func (*limitedBackend) Exec(context.Context, string) error { return nil }

func (*limitedBackend) Reset(context.Context) error { return nil }

func (b *limitedBackend) Ping(ctx context.Context) error {
	if b.ping != nil {
		return b.ping(ctx)
	}
	return nil
}

func (b *limitedBackend) Close() error {
	if b.close != nil {
		b.close()
	}
	b.closed.Store(true)
	return nil
}

func (*limitedBackend) Addr() string { return "fake" }

type dialFunc func(context.Context) (Backend, error)

func (f dialFunc) Dial(ctx context.Context) (Backend, error) { return f(ctx) }

func limitsPool(t *testing.T, cfg PoolConfig, d BackendDialer) *Pool {
	t.Helper()
	p := NewPool(d, cfg, logging.New(logging.Config{Level: "error"}))
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func waitForWaiters(t *testing.T, p *Pool, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)

	for time.Now().Before(deadline) {
		p.mu.Lock()
		got := p.waiters
		p.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(time.Millisecond)
	}

	t.Fatalf("waiter count did not become %d", n)
}

func TestPoolWaiterLimitAndCanceledHandoffs(t *testing.T) {
	p := limitsPool(t, PoolConfig{MaxSize: 1, MaxWait: time.Second, MaxWaiters: 1}, dialFunc(func(context.Context) (Backend, error) { return &limitedBackend{}, nil }))

	for i := 0; i < 100; i++ {
		b, err := p.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)

		go func() {
			next, err := p.Acquire(ctx)
			if next != nil {
				p.Release(next, nil)
			}
			done <- err
		}()

		waitForWaiters(t, p, 1)

		if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrExhausted) {
			t.Fatal("waiter cap not enforced", err)
		}

		cancel()
		p.Release(b, nil)

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}

		idle, total := p.Len()
		if idle != 1 || total != 1 {
			t.Fatalf("lost lease: idle=%d total=%d", idle, total)
		}
	}
}

func TestPoolResizeRetiresOnlySurplusConnections(t *testing.T) {
	p := limitsPool(t, PoolConfig{MaxSize: 3}, dialFunc(func(context.Context) (Backend, error) { return &limitedBackend{}, nil }))

	b1, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	b2, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	b3, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	p.Release(b1, nil)

	if err := p.Resize(context.Background(), 1); err != nil {
		t.Fatal(err)
	}

	if !b1.(*limitedBackend).closed.Load() || b2.(*limitedBackend).closed.Load() || b3.(*limitedBackend).closed.Load() {
		t.Fatal("resize interrupted borrower or kept idle surplus")
	}

	p.Release(b2, nil)
	p.Release(b3, nil)

	idle, total := p.Len()
	if idle != 1 || total != 1 {
		t.Fatalf("resize: %d/%d", idle, total)
	}

	if err := p.Resize(context.Background(), 4); err != nil {
		t.Fatal(err)
	}

	if err := p.Resize(context.Background(), 0); err == nil {
		t.Fatal("zero resize accepted")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Resize(ctx, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPoolCloseInterruptsHealthCheck(t *testing.T) {
	entered := make(chan struct{})
	b := &limitedBackend{ping: func(ctx context.Context) error { close(entered); <-ctx.Done(); return ctx.Err() }}
	p := limitsPool(t, PoolConfig{MaxSize: 1}, dialFunc(func(context.Context) (Backend, error) { return b, nil }))

	lease, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	p.Release(lease, nil)

	done := make(chan error, 1)

	go func() { _, err := p.Acquire(context.Background()); done <- err }()
	<-entered

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if !errors.Is(err, ErrPoolClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("health check did not stop")
	}

	if !b.closed.Load() {
		t.Fatal("checking connection not closed")
	}

	if err := p.Resize(context.Background(), 2); !errors.Is(err, ErrPoolClosed) {
		t.Fatal(err)
	}
}

func TestPoolConcurrentDialReservations(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})

	var calls atomic.Int32
	p := limitsPool(t, PoolConfig{MaxSize: 2}, dialFunc(func(ctx context.Context) (Backend, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return &limitedBackend{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}))

	done := make(chan Backend, 2)

	for i := 0; i < 2; i++ {
		go func() {
			b, err := p.Acquire(context.Background())
			if err != nil {
				t.Error(err)
			}
			done <- b
		}()
	}

	<-entered
	<-entered

	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrExhausted) {
		t.Fatal("reserved capacity exceeded", err)
	}

	close(release)
	p.Release(<-done, nil)
	p.Release(<-done, nil)

	if calls.Load() != 2 {
		t.Fatal("overdialed")
	}
}

func TestPoolDoubleReleaseDoesNotDuplicateLease(t *testing.T) {
	p := limitsPool(t, PoolConfig{MaxSize: 1}, dialFunc(func(context.Context) (Backend, error) { return &limitedBackend{}, nil }))

	b, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	p.Release(b, nil)
	p.Release(b, nil)
	idle, total := p.Len()

	if idle != 1 || total != 1 {
		t.Fatalf("double release: %d/%d", idle, total)
	}
}

func TestPoolClosingSocketStillConsumesCapacity(t *testing.T) {
	closing := make(chan struct{})
	finish := make(chan struct{})
	backend := &limitedBackend{close: func() { close(closing); <-finish }}

	var dials atomic.Int32
	p := limitsPool(t, PoolConfig{MaxSize: 1}, dialFunc(func(context.Context) (Backend, error) {
		if dials.Add(1) == 1 {
			return backend, nil
		}
		return &limitedBackend{}, nil
	}))

	b, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})

	go func() { p.Release(b, errors.New("discard")); close(done) }()
	<-closing
	_, acquireErr := p.Acquire(context.Background())
	close(finish)
	<-done

	if !errors.Is(acquireErr, ErrExhausted) || dials.Load() != 1 {
		t.Fatalf("replacement dialed before old close: err=%v dials=%d", acquireErr, dials.Load())
	}

	next, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	p.Release(next, nil)
}

func BenchmarkPoolAcquireRelease(b *testing.B) {
	p := NewPool(dialFunc(func(context.Context) (Backend, error) { return &limitedBackend{}, nil }), PoolConfig{MaxSize: 1}, logging.New(logging.Config{Level: "error"}))
	defer p.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, err := p.Acquire(context.Background())
		if err != nil {
			b.Fatal(err)
		}
		p.Release(lease, nil)
	}
}
