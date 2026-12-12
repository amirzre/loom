package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ErrExhausted means the connection limit, waiter limit, or maximum wait was reached.
var ErrExhausted = errors.New("pool: all connections exhausted")

// ErrPoolClosed means the pool no longer accepts acquisitions.
var ErrPoolClosed = errors.New("pool: pool is closed")

// ErrProbeBusy means application leases or waiting callers currently need all
// pool capacity. Skipping a probe is not evidence of backend failure.
var ErrProbeBusy = errors.New("pool: probe capacity busy")

type connState uint8

const (
	stateIdle connState = iota
	stateInUse
	stateChecking
	stateClosing
)

type poolEntry struct {
	backend Backend
	state   connState
}

// PoolConfig bounds backend connections, waiting callers, and blocking I/O.
type PoolConfig struct {
	// Name identifies the configured pool in metrics and snapshots. Empty
	// defaults to "primary"; it must be a valid target name.
	Name string
	// MaxSize limits all established and dialing connections; zero defaults to 10.
	MaxSize int
	// MaxWait limits an acquisition including checks and dialing. Zero rejects
	// immediately when exhausted; available connections still get OperationTimeout.
	MaxWait time.Duration
	// MaxWaiters bounds simultaneous waiting callers; zero defaults to 128.
	MaxWaiters int
	// OperationTimeout bounds each dial or health check; zero defaults to 5s.
	OperationTimeout time.Duration

	// Metrics receives bounded local observations. Nil uses NoopMetrics.
	Metrics Metrics
}

// Pool exclusively leases reusable backend connections. It owns no goroutines.
type Pool struct {
	// snapshot is published atomically so API reads never take mu.
	snapshot atomic.Pointer[PoolSnapshot]
	// healthManaged suppresses legacy gauge updates once an owned manager
	// publishes health snapshots for this pool.
	healthManaged atomic.Bool

	metrics       Metrics
	stateGauges   [4]Gauge
	waitMetric    Histogram
	acquireMetric Histogram
	healthMetric  Histogram
	healthGauge   Gauge

	mu           sync.Mutex
	cfg          PoolConfig
	entries      []*poolEntry
	idle         []*poolEntry
	reservations int
	closing      int
	waiters      int
	closed       bool
	changed      chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
	dialer       BackendDialer
	log          *slog.Logger
}

// NewPool constructs a bounded pool. Invalid limits, a nil dialer, or nil logger panic.
func NewPool(dialer BackendDialer, cfg PoolConfig, log *slog.Logger) *Pool {
	if dialer == nil || log == nil {
		panic("core: NewPool requires dialer and logger")
	}
	if cfg.MaxSize < 0 || cfg.MaxWait < 0 || cfg.MaxWaiters < 0 || cfg.OperationTimeout < 0 {
		panic("core: invalid pool limits")
	}
	if cfg.MaxSize == 0 {
		cfg.MaxSize = 10
	}
	if cfg.Name == "" {
		cfg.Name = "primary"
	}
	if !ValidTargetName(cfg.Name) {
		panic("core: invalid pool name")
	}
	if cfg.MaxWaiters == 0 {
		cfg.MaxWaiters = 128
	}
	if cfg.OperationTimeout == 0 {
		cfg.OperationTimeout = 5 * time.Second
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NoopMetrics{}
	}

	ctx, cancel := context.WithCancel(context.Background())
	p := &Pool{
		cfg:     cfg,
		dialer:  dialer,
		log:     log,
		metrics: cfg.Metrics,
		changed: make(chan struct{}),
		ctx:     ctx,
		cancel:  cancel,
	}

	for i, state := range []string{"idle", "in_use", "checking", "closing"} {
		p.stateGauges[i] = p.metrics.Gauge("loom_pool_connections").With(cfg.Name, state)
	}
	p.waitMetric = p.metrics.Histogram("loom_pool_wait_duration_seconds").With(cfg.Name)
	p.acquireMetric = p.metrics.Histogram("loom_pool_acquire_duration_seconds").With(cfg.Name)
	p.healthMetric = p.metrics.Histogram("loom_backend_health_check_duration_seconds").With(cfg.Name)
	p.healthGauge = p.metrics.Gauge("loom_backend_healthy").With(cfg.Name)
	p.observeHealth(false)

	p.publishSnapshot()
	return p
}

// Acquire obtains exclusive ownership until Release. Waiting is bounded in both
// time and number of callers. Caller cancellation and pool closure interrupt I/O.
func (p *Pool) Acquire(ctx context.Context) (Backend, error) {
	backend, _, err := p.AcquireWithTiming(ctx)
	return backend, err
}

// AcquisitionTiming separates capacity queueing from connection dial/check I/O.
// Its zero value describes an acquisition that did not wait for capacity.
type AcquisitionTiming struct {
	// QueueDuration is monotonic time waiting for pool capacity, retained on errors.
	QueueDuration time.Duration
}

// AcquireWithTiming acquires exclusive ownership and reports only capacity wait
// as QueueDuration. Dialing and health checks are excluded; errors retain timing.
func (p *Pool) AcquireWithTiming(ctx context.Context) (backend Backend, timing AcquisitionTiming, err error) {
	var queued time.Duration
	started := time.Now()

	p.mu.Lock()
	cfg := p.cfg
	p.mu.Unlock()

	defer func() { timing.QueueDuration = queued }()
	defer func() {
		p.waitMetric.Observe(queued.Seconds())
		p.acquireMetric.Observe(time.Since(started).Seconds())

		outcome := "success"
		if err != nil {
			outcome = "error"
			if errors.Is(err, ErrExhausted) || errors.Is(err, context.DeadlineExceeded) {
				outcome = "timeout"
			}
			p.metrics.Counter("loom_errors_total").With("pool").Add(1)
			if errors.Is(err, ErrExhausted) {
				p.metrics.Counter("loom_pool_exhausted_total").With(cfg.Name).Add(1)
			}
		}
		p.metrics.Counter("loom_pool_acquire_total").With(cfg.Name, outcome).Add(1)
	}()

	acquireCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	defer func() { stop(); cancel() }()

	if cfg.MaxWait > 0 {
		var timeoutCancel context.CancelFunc
		acquireCtx, timeoutCancel = context.WithTimeout(acquireCtx, cfg.MaxWait)
		defer timeoutCancel()
	}

	for {
		if err := acquireCtx.Err(); err != nil {
			return nil, timing, p.acquireError(ctx, err)
		}

		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, timing, ErrPoolClosed
		}

		if len(p.idle) > 0 {
			entry := p.idle[len(p.idle)-1]
			p.idle = p.idle[:len(p.idle)-1]
			entry.state = stateChecking
			p.publishSnapshot()
			p.mu.Unlock()

			checkCtx, checkCancel := context.WithTimeout(acquireCtx, cfg.OperationTimeout)
			checkStarted := time.Now()
			err := entry.backend.Ping(checkCtx)
			p.healthMetric.Observe(time.Since(checkStarted).Seconds())
			if err != nil {
				p.observeHealth(false)
				p.metrics.Counter("loom_errors_total").With("health").Add(1)
			} else {
				p.observeHealth(true)
			}
			checkCancel()

			p.mu.Lock()
			if err != nil || p.closed || acquireCtx.Err() != nil {
				p.removeEntry(entry)
				p.notify()
				p.mu.Unlock()
				_ = p.closeEntry(entry)
				if err != nil {
					p.log.Warn("pool health check failed", "backend_addr", entry.backend.Addr())
				}
				continue
			}
			entry.state = stateInUse
			p.publishSnapshot()
			p.mu.Unlock()

			return entry.backend, timing, nil
		}

		if len(p.entries)+p.reservations+p.closing < p.cfg.MaxSize {
			p.reservations++
			p.publishSnapshot()
			p.mu.Unlock()

			dialCtx, dialCancel := context.WithTimeout(acquireCtx, cfg.OperationTimeout)
			b, err := p.dialer.Dial(dialCtx)
			if err != nil {
				p.observeHealth(false)
				p.metrics.Counter("loom_errors_total").With("dial").Add(1)
			} else {
				p.observeHealth(true)
			}
			dialCancel()

			p.mu.Lock()
			p.reservations--
			if err != nil || p.closed || acquireCtx.Err() != nil {
				closed := p.closed
				if b != nil {
					p.closing++
				}
				p.notify()
				p.mu.Unlock()

				if b != nil {
					_ = p.closeEntry(&poolEntry{backend: b, state: stateClosing})
				}

				if closed {
					return nil, timing, ErrPoolClosed
				}

				if acquireCtx.Err() != nil {
					return nil, timing, p.acquireError(ctx, acquireCtx.Err())
				}

				return nil, timing, fmt.Errorf("pool: dial: %w", err)
			}
			p.entries = append(p.entries, &poolEntry{backend: b, state: stateInUse})
			p.publishSnapshot()
			p.mu.Unlock()

			return b, timing, nil
		}

		if cfg.MaxWait == 0 || p.waiters >= cfg.MaxWaiters {
			p.mu.Unlock()
			p.log.Warn("pool exhausted")

			return nil, timing, ErrExhausted
		}

		changed := p.changed
		p.waiters++
		p.publishSnapshot()
		p.mu.Unlock()

		waitStarted := time.Now()
		select {
		case <-changed:
		case <-acquireCtx.Done():
		}
		queued += time.Since(waitStarted)

		p.mu.Lock()
		p.waiters--
		p.publishSnapshot()
		p.mu.Unlock()
	}
}

// AcquisitionBudget returns the deadline a routed attempt may spend on one
// pool. Without an explicit MaxWait, an available connection still needs its
// operation timeout for dialing and checks.
func (p *Pool) AcquisitionBudget() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cfg.MaxWait > 0 {
		return p.cfg.MaxWait
	}
	return p.cfg.OperationTimeout
}

// Probe exclusively checks one idle or newly dialed connection without queuing
// or exceeding pool capacity. It respects caller cancellation and pool closure.
// A failed connection is discarded; a successful probe returns it idle.
func (p *Pool) Probe(ctx context.Context) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("pool: probe: %w", err)
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrPoolClosed
	}
	cfg := p.cfg

	// Never compete with application waiters for capacity.
	if p.waiters > 0 {
		p.mu.Unlock()
		return ErrProbeBusy
	}

	var entry *poolEntry

	switch {
	case len(p.idle) > 0:
		entry = p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		entry.state = stateChecking
	case len(p.entries)+p.reservations+p.closing < cfg.MaxSize:
		p.reservations++
	default:
		p.mu.Unlock()
		return ErrProbeBusy
	}
	p.publishSnapshot()
	p.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, cfg.OperationTimeout)
	stop := context.AfterFunc(p.ctx, cancel)
	defer func() { stop(); cancel() }()

	started := time.Now()
	defer func() { p.healthMetric.Observe(time.Since(started).Seconds()) }()

	if entry == nil {
		b, err := p.dialer.Dial(probeCtx)

		p.mu.Lock()
		p.reservations--
		if err != nil || p.closed || probeCtx.Err() != nil {
			if b != nil {
				p.closing++
			}
			p.notify()
			p.mu.Unlock()

			if b != nil {
				_ = p.closeEntry(&poolEntry{backend: b, state: stateClosing})
			}
			if err != nil {
				return fmt.Errorf("pool: probe dial: %w", err)
			}
			if probeCtx.Err() != nil {
				return fmt.Errorf("pool: probe dial: %w", probeCtx.Err())
			}
			return ErrPoolClosed
		}

		entry = &poolEntry{backend: b, state: stateChecking}
		p.entries = append(p.entries, entry)
		p.publishSnapshot()
		p.mu.Unlock()
	}

	err := entry.backend.Ping(probeCtx)
	if err == nil {
		// A cancellation that landed just as the probe returned still means the
		// connection's state is unproven.
		err = probeCtx.Err()
	}

	p.mu.Lock()
	entry.state = stateInUse
	p.publishSnapshot()
	p.mu.Unlock()

	p.Release(entry.backend, err)
	if err != nil {
		return fmt.Errorf("pool: probe query: %w", err)
	}
	return nil
}

// observeHealth updates the legacy gauge until an owned manager publishes
// complete health snapshots for this pool.
func (p *Pool) observeHealth(healthy bool) {
	if p.healthManaged.Load() {
		return
	}

	value := 0.0
	if healthy {
		value = 1
	}
	p.healthGauge.Set(value)
}

func (p *Pool) acquireError(ctx context.Context, err error) error {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()

	if closed {
		return ErrPoolClosed
	}

	if ctx.Err() != nil {
		return fmt.Errorf("pool: acquire: %w", ctx.Err())
	}

	return fmt.Errorf("pool: acquire: %w", errors.Join(ErrExhausted, err))
}

// Release returns a lease. A non-nil error discards damaged or uncertain state.
// Double releases are ignored so they cannot put the same connection in idle twice.
func (p *Pool) Release(b Backend, releaseErr error) {
	p.mu.Lock()

	var entry *poolEntry

	for _, e := range p.entries {
		if e.backend == b {
			entry = e
			break
		}
	}

	if entry == nil || entry.state != stateInUse {
		p.mu.Unlock()
		return
	}

	if p.closed || releaseErr != nil || len(p.entries)+p.reservations > p.cfg.MaxSize {
		p.removeEntry(entry)
		p.notify()
		p.mu.Unlock()
		_ = p.closeEntry(entry)
		return
	}

	entry.state = stateIdle
	p.idle = append(p.idle, entry)
	p.notify()
	p.mu.Unlock()
}

// Resize changes capacity without interrupting active leases. Surplus idle
// connections close now; checked-out connections retire when returned.
func (p *Pool) Resize(ctx context.Context, maxSize int) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("pool: resize: %w", err)
	}

	if maxSize <= 0 {
		return fmt.Errorf("pool: resize: max size must be positive")
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrPoolClosed
	}

	p.cfg.MaxSize = maxSize

	var closeEntries []*poolEntry

	for len(p.entries)+p.reservations > maxSize && len(p.idle) > 0 {
		e := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		p.removeEntry(e)
		closeEntries = append(closeEntries, e)
	}

	p.notify()
	p.mu.Unlock()

	var errs []error

	for _, e := range closeEntries {
		if err := p.closeEntry(e); err != nil {
			errs = append(errs, fmt.Errorf("pool: resize close: %w", err))
		}
	}

	p.log.Info("pool resized", "max_size", maxSize)

	return errors.Join(errs...)
}

// Close rejects acquisitions, interrupts in-flight checks/dials, and closes idle
// connections. Active leases close on Release. Close is idempotent.
func (p *Pool) Close() error {
	p.mu.Lock()

	if p.closed {
		p.mu.Unlock()
		return nil
	}

	p.closed = true
	p.cancel()
	idle := p.idle
	p.idle = nil

	for _, e := range idle {
		p.removeEntry(e)
	}

	p.notify()
	p.mu.Unlock()

	var errs []error
	for _, e := range idle {
		if err := p.closeEntry(e); err != nil {
			errs = append(errs, fmt.Errorf("pool: close: %w", err))
		}
	}

	return errors.Join(errs...)
}

// Len reports idle and established connections; pending dials are excluded.
func (p *Pool) Len() (idle, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.idle), len(p.entries) + p.closing
}

// notify broadcasts capacity/state changes. Caller holds mu.
func (p *Pool) notify() {
	p.publishSnapshot()
	close(p.changed)
	p.changed = make(chan struct{})
}

// publishSnapshot stores one consistent observation. The caller holds mu.
func (p *Pool) publishSnapshot() {
	checking, inUse := 0, 0
	for _, entry := range p.entries {
		switch entry.state {
		case stateChecking:
			checking++
		case stateInUse:
			inUse++
		}
	}

	p.snapshot.Store(&PoolSnapshot{
		Name:         p.cfg.Name,
		MaxSize:      p.cfg.MaxSize,
		Established:  len(p.entries),
		Idle:         len(p.idle),
		InUse:        inUse,
		Checking:     checking,
		Closing:      p.closing,
		Reservations: p.reservations,
		Waiters:      p.waiters,
		Closed:       p.closed,
	})

	p.stateGauges[0].Set(float64(len(p.idle)))
	p.stateGauges[1].Set(float64(inUse))
	p.stateGauges[2].Set(float64(checking))
	p.stateGauges[3].Set(float64(p.closing))
}
func (p *Pool) removeEntry(e *poolEntry) {
	e.state = stateClosing
	for i, candidate := range p.entries {
		if candidate == e {
			p.closing++
			p.entries = append(p.entries[:i], p.entries[i+1:]...)
			return
		}
	}
}

// closeEntry finishes a removal outside the lock, retaining its capacity until
// Close returns. Otherwise a waiter could dial while the old socket is live.
func (p *Pool) closeEntry(e *poolEntry) error {
	err := e.backend.Close()
	p.mu.Lock()
	p.closing--
	p.notify()
	p.mu.Unlock()
	if err != nil {
		p.log.Warn("pool backend close failed", "backend_addr", e.backend.Addr())
	}
	return err
}
