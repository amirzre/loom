package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// probeState drives the fake probe backend from tests.
type probeState struct {
	fail    atomic.Bool
	stall   atomic.Bool
	pings   atomic.Int32
	closed  atomic.Int32
	entered chan struct{}
}

type probeBackend struct{ state *probeState }

func (b *probeBackend) Exec(ctx context.Context, _ string) error { return ctx.Err() }
func (b *probeBackend) Reset(ctx context.Context) error          { return ctx.Err() }
func (b *probeBackend) Addr() string                             { return "probe:5432" }

func (b *probeBackend) Close() error {
	b.state.closed.Add(1)
	return nil
}

func (b *probeBackend) Ping(ctx context.Context) error {
	b.state.pings.Add(1)

	if b.state.entered != nil {
		select {
		case b.state.entered <- struct{}{}:
		default:
		}
	}

	if b.state.stall.Load() {
		<-ctx.Done()
		return ctx.Err()
	}
	if b.state.fail.Load() {
		return errors.New("query failed")
	}
	return ctx.Err()
}

type probeDialer struct{ state *probeState }

func (d probeDialer) Dial(ctx context.Context) (Backend, error) {
	return &probeBackend{d.state}, ctx.Err()
}

func probePool(t *testing.T, state *probeState) *Pool {
	t.Helper()

	pool := NewPool(
		probeDialer{state},
		PoolConfig{Name: "main", MaxSize: 1, MaxWait: time.Second},
		lifecycleLogger(),
	)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func TestProbeSkipsBusyAndUsesExistingCapacity(t *testing.T) {
	state := &probeState{}
	pool := probePool(t, state)
	ctx := context.Background()

	lease, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// A full pool with an active lease must not be raided by a probe.
	if err := pool.Probe(ctx); !errors.Is(err, ErrProbeBusy) {
		t.Fatalf("busy pool: %v", err)
	}
	if state.pings.Load() != 0 ||
		pool.Snapshot().Established != 1 ||
		pool.Snapshot().Waiters != 0 {
		t.Fatal("probe stole application capacity")
	}

	pool.Release(lease, nil)
	if err := pool.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if state.pings.Load() != 1 || pool.Snapshot().Idle != 1 {
		t.Fatal("probe did not reuse the idle connection")
	}

	state.stall.Store(true)
	stalledCtx, cancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel()

	if err := pool.Probe(stalledCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled probe: %v", err)
	}
	if pool.Snapshot().Established != 0 || state.closed.Load() != 1 {
		t.Fatal("failed probe connection retained")
	}
}

func TestHealthHysteresisBusyAndTimeout(t *testing.T) {
	state := &probeState{}
	pool := probePool(t, state)

	router, err := NewRouter(RouterConfig{Targets: []Target{
		{Name: "main", Role: Primary, Pool: pool},
	}})
	if err != nil {
		t.Fatal(err)
	}

	manager, err := NewHealthManager(router, HealthConfig{
		Interval:          20 * time.Millisecond,
		Timeout:           10 * time.Millisecond,
		RecoverySuccesses: 2,
	}, lifecycleLogger())
	if err != nil {
		t.Fatal(err)
	}

	target := router.targets[0]
	if router.Available("main") {
		t.Fatal("unprobed target started available")
	}

	manager.check(context.Background(), target)
	if router.Available("main") || router.Health("main").RecoverySuccesses != 1 {
		t.Fatal("first success recovered too early")
	}

	manager.check(context.Background(), target)
	if !router.Available("main") || router.Health("main").LastSuccess.IsZero() {
		t.Fatal("healthy target not published")
	}

	// Busy is not failure: an active lease skips the probe without changing state.
	lease, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	manager.check(context.Background(), target)
	if !router.Available("main") {
		t.Fatal("busy target marked unavailable")
	}
	pool.Release(lease, nil)

	state.fail.Store(true)
	manager.check(context.Background(), target)
	if router.Available("main") || router.Health("main").LastFailure.IsZero() {
		t.Fatal("failure not published")
	}

	state.fail.Store(false)
	manager.check(context.Background(), target)
	if router.Available("main") {
		t.Fatal("recovered without hysteresis")
	}

	state.fail.Store(true)
	manager.check(context.Background(), target)
	state.fail.Store(false)
	manager.check(context.Background(), target)
	if router.Available("main") {
		t.Fatal("flapping success did not reset the streak")
	}

	state.stall.Store(true)
	started := time.Now()
	manager.check(context.Background(), target)
	if time.Since(started) > time.Second || router.Available("main") {
		t.Fatal("stalled real query not bounded")
	}
}

func TestHealthCloseCancelsAndJoins(t *testing.T) {
	state := &probeState{entered: make(chan struct{}, 1)}
	state.stall.Store(true)

	pool := probePool(t, state)
	router, err := NewRouter(RouterConfig{Targets: []Target{
		{Name: "main", Role: Primary, Pool: pool},
	}})
	if err != nil {
		t.Fatal(err)
	}

	manager, err := NewHealthManager(router, HealthConfig{}, lifecycleLogger())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-state.entered:
	case <-time.After(time.Second):
		t.Fatal("no startup probe")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := manager.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if pool.Snapshot().Checking != 0 ||
		pool.Snapshot().Reservations != 0 ||
		state.closed.Load() != 1 {
		t.Fatal("Close did not join the in-flight probe")
	}
	if err := manager.Start(ctx); err == nil {
		t.Fatal("closed manager restarted")
	}
}

func TestHealthPublishesOnlyOutageEvents(t *testing.T) {
	bus := NewEventBus(nil)
	subscription, err := bus.Subscribe([]EventType{BackendUnhealthy}, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()

	state := &probeState{}
	pool := probePool(t, state)
	router, err := NewRouter(RouterConfig{Targets: []Target{
		{Name: "main", Role: Primary, Pool: pool},
	}})
	if err != nil {
		t.Fatal(err)
	}

	manager, err := NewHealthManager(router, HealthConfig{
		Events:            bus,
		RecoverySuccesses: 1,
	}, lifecycleLogger())
	if err != nil {
		t.Fatal(err)
	}

	manager.check(context.Background(), router.targets[0])
	if len(subscription.Events()) != 0 {
		t.Fatal("healthy probe emitted an outage")
	}

	state.fail.Store(true)
	manager.check(context.Background(), router.targets[0])
	manager.check(context.Background(), router.targets[0])
	if len(subscription.Events()) != 1 {
		t.Fatal("repeated failures emitted multiple outages")
	}

	if event := <-subscription.Events(); event.Target != "main" || event.Type != BackendUnhealthy {
		t.Fatalf("wrong outage event: %+v", event)
	}

	state.fail.Store(false)
	manager.check(context.Background(), router.targets[0])
	state.fail.Store(true)
	manager.check(context.Background(), router.targets[0])
	if len(subscription.Events()) != 1 {
		t.Fatal("a new outage was not emitted")
	}
}
