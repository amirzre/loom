package core_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

// fakeBackend is an in-memory [core.Backend] for pool tests.
type fakeBackend struct {
	mu      sync.Mutex
	addr    string
	pingErr error
	closed  bool
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{addr: "fake:5432"}
}

func (b *fakeBackend) Reset(_ context.Context) error { return nil }

func (b *fakeBackend) Exec(_ context.Context, _ string) error { return nil }

func (b *fakeBackend) Ping(_ context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pingErr
}

func (b *fakeBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

func (b *fakeBackend) Addr() string { return b.addr }

func (b *fakeBackend) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// fakeDialer creates [fakeBackend] instances on demand.
type fakeDialer struct {
	mu      sync.Mutex
	queue   []core.Backend
	dialErr error
	n       int
}

func newFakeDialer(backends ...core.Backend) *fakeDialer {
	return &fakeDialer{queue: backends}
}

func (d *fakeDialer) Dial(_ context.Context) (core.Backend, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	if d.dialErr != nil {
		return nil, d.dialErr
	}
	if len(d.queue) > 0 {
		b := d.queue[0]
		d.queue = d.queue[1:]
		return b, nil
	}
	return newFakeBackend(), nil
}

func (d *fakeDialer) calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

// newPool is a test helper that creates a Pool and registers a cleanup that
// calls Close.
func newPool(t *testing.T, cfg core.PoolConfig, d core.BackendDialer) *core.Pool {
	t.Helper()
	p := core.NewPool(d, cfg, discardLogger())
	t.Cleanup(func() { p.Close() })
	return p
}

func TestPoolBasicAcquireRelease(t *testing.T) {
	d := newFakeDialer()
	p := newPool(t, core.PoolConfig{MaxSize: 5}, d)
	ctx := context.Background()

	b1, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if d.calls() != 1 {
		t.Errorf("want 1 dial call after first Acquire; got %d", d.calls())
	}

	p.Release(b1, nil)

	b2, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("second Acquire: %v", err)
	}
	if b1 != b2 {
		t.Error("expected second Acquire to reuse the released connection (LIFO idle queue)")
	}
	if d.calls() != 1 {
		t.Errorf("want still 1 dial call after reuse; got %d", d.calls())
	}
	p.Release(b2, nil)
}

func TestPoolMaxSizeEnforcedImmediateReject(t *testing.T) {
	p := newPool(t, core.PoolConfig{MaxSize: 2, MaxWait: 0}, newFakeDialer())
	ctx := context.Background()

	b1, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire 1: %v", err)
	}
	b2, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire 2: %v", err)
	}
	defer p.Release(b1, nil)
	defer p.Release(b2, nil)

	_, err = p.Acquire(ctx)
	if !errors.Is(err, core.ErrExhausted) {
		t.Errorf("want ErrExhausted when pool full; got %v", err)
	}
}

func TestPoolWaiterUnblocksOnRelease(t *testing.T) {
	p := newPool(t, core.PoolConfig{
		MaxSize: 1,
		MaxWait: 3 * time.Second,
	}, newFakeDialer())
	ctx := context.Background()

	first, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire first: %v", err)
	}

	got := make(chan core.Backend, 1)
	go func() {
		b, err := p.Acquire(ctx)
		if err != nil {
			t.Logf("blocked Acquire error: %v", err)
			got <- nil
			return
		}
		got <- b
	}()

	time.Sleep(20 * time.Millisecond)

	p.Release(first, nil)

	select {
	case b := <-got:
		if b == nil {
			t.Error("blocked Acquire returned nil backend")
		} else {
			p.Release(b, nil)
		}
	case <-time.After(2 * time.Second):
		t.Error("waiter did not unblock after Release")
	}
}

func TestPoolContextCancelledWhileWaiting(t *testing.T) {
	p := newPool(t, core.PoolConfig{
		MaxSize: 1,
		MaxWait: 30 * time.Second,
	}, newFakeDialer())

	first, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire first: %v", err)
	}
	defer p.Release(first, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := p.Acquire(ctx)
		done <- err
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("want context.Canceled; got %v", err)
		}
	case <-time.After(time.Second):
		t.Error("Acquire did not return after context cancellation")
	}
}

func TestPoolMaxWaitExceeded(t *testing.T) {
	p := newPool(t, core.PoolConfig{
		MaxSize: 1,
		MaxWait: 50 * time.Millisecond,
	}, newFakeDialer())

	first, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire first: %v", err)
	}
	defer p.Release(first, nil)

	start := time.Now()
	_, err = p.Acquire(context.Background())
	elapsed := time.Since(start)

	if !errors.Is(err, core.ErrExhausted) {
		t.Errorf("want ErrExhausted after MaxWait; got %v", err)
	}
	if elapsed < 40*time.Millisecond {
		t.Errorf("Acquire returned too fast (%v); expected to wait ~50ms", elapsed)
	}
}

func TestPoolBrokenBackendOnRelease(t *testing.T) {
	d := newFakeDialer()
	p := newPool(t, core.PoolConfig{MaxSize: 5}, d)
	ctx := context.Background()

	b1, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	fb1 := b1.(*fakeBackend)

	p.Release(b1, errors.New("simulated I/O error"))

	if !fb1.isClosed() {
		t.Error("broken backend should be closed after Release with error")
	}

	b2, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("second Acquire: %v", err)
	}
	defer p.Release(b2, nil)

	if b1 == b2 {
		t.Error("expected a fresh connection, not the broken one")
	}
	if d.calls() != 2 {
		t.Errorf("expected 2 dial calls; got %d", d.calls())
	}
}

func TestPoolPingFailure(t *testing.T) {
	stale := newFakeBackend()
	stale.pingErr = errors.New("connection reset by peer")

	d := newFakeDialer(stale)
	p := newPool(t, core.PoolConfig{MaxSize: 5}, d)
	ctx := context.Background()

	b1, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	if b1 != stale {
		t.Fatal("expected to acquire the pre-configured stale backend")
	}
	p.Release(b1, nil)

	b2, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("second Acquire (after ping failure): %v", err)
	}
	defer p.Release(b2, nil)

	if b2 == stale {
		t.Error("pool handed out the stale connection despite ping failure")
	}
	if !stale.isClosed() {
		t.Error("stale backend should have been closed after ping failure")
	}
	if d.calls() != 2 {
		t.Errorf("expected 2 dial calls (1 stale + 1 fresh); got %d", d.calls())
	}
}

func TestPoolCloseClosesIdleConnections(t *testing.T) {
	p := core.NewPool(newFakeDialer(), core.PoolConfig{MaxSize: 5}, discardLogger())
	ctx := context.Background()

	b, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	fb := b.(*fakeBackend)
	p.Release(b, nil)

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if !fb.isClosed() {
		t.Error("idle backend should be closed after Pool.Close")
	}

	_, err = p.Acquire(ctx)
	if !errors.Is(err, core.ErrPoolClosed) {
		t.Errorf("want ErrPoolClosed after Close; got %v", err)
	}
}

func TestPoolInUseConnectionClosedOnRelease(t *testing.T) {
	p := core.NewPool(newFakeDialer(), core.PoolConfig{MaxSize: 5}, discardLogger())
	ctx := context.Background()

	b, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	fb := b.(*fakeBackend)

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fb.isClosed() {
		t.Error("in-use backend should NOT be closed immediately by Pool.Close")
	}

	p.Release(b, nil)
	if !fb.isClosed() {
		t.Error("in-use backend should be closed when released after Pool.Close")
	}
}

func TestPoolConcurrentAcquireRelease(t *testing.T) {
	p := newPool(t, core.PoolConfig{
		MaxSize: 3,
		MaxWait: 2 * time.Second,
	}, newFakeDialer())
	ctx := context.Background()

	const goroutines = 10
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := p.Acquire(ctx)
			if err != nil {
				errs <- err
				return
			}
			time.Sleep(5 * time.Millisecond)
			p.Release(b, nil)
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent Acquire: %v", err)
	}
}

func TestPoolNewPoolNilLogger(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic for nil logger, got none")
		}
	}()
	core.NewPool(newFakeDialer(), core.PoolConfig{}, nil)
}
