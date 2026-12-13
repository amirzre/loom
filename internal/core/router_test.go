package core

import (
	"context"
	"errors"
	"testing"
)

// routingPool builds a small fake pool with a stable identity.
func routingPool(t *testing.T, name string) *Pool {
	t.Helper()

	pool := NewPool(
		timedDialer{&timedBackend{}},
		PoolConfig{Name: name, MaxSize: 2},
		lifecycleLogger(),
	)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func TestRouterPoliciesAndRoundRobin(t *testing.T) {
	mainPool := routingPool(t, "main")
	east := routingPool(t, "east")
	west := routingPool(t, "west")

	targets := []Target{
		{Name: "main", Role: Primary, Pool: mainPool},
		{Name: "east", Role: Replica, Pool: east},
		{Name: "west", Role: Replica, Pool: west},
	}

	router, err := NewRouter(RouterConfig{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}

	for i, want := range []string{"east", "west", "east"} {
		got, err := router.Select(context.Background(), Read)
		if err != nil || got.Name != want {
			t.Fatalf("rotation %d: got %+v, err %v; want %q", i, got, err, want)
		}
	}

	for _, class := range []QueryClass{Unknown, Write} {
		got, err := router.Select(context.Background(), class)
		if err != nil || got.Name != "main" {
			t.Fatalf("%v routed to %q, err %v", class, got.Name, err)
		}
	}

	router.SetAvailable("east", false)
	router.SetAvailable("west", false)

	got, err := router.Select(context.Background(), Read)
	if err != nil || got.Name != "main" {
		t.Fatalf("fallback failed: %+v %v", got, err)
	}

	rejecting, err := NewRouter(RouterConfig{Targets: targets, RejectUnavailable: true})
	if err != nil {
		t.Fatal(err)
	}
	rejecting.SetAvailable("east", false)
	rejecting.SetAvailable("west", false)

	if _, err := rejecting.Select(context.Background(), Read); !errors.Is(err, ErrNoReplica) {
		t.Fatalf("reject policy returned %v", err)
	}

	// With no replicas configured there is nothing to reject: reads use primary.
	onlyPrimary, err := NewRouter(RouterConfig{Targets: targets[:1], RejectUnavailable: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := onlyPrimary.Select(context.Background(), Read); err != nil || got.Name != "main" {
		t.Fatalf("primary-only read: %+v %v", got, err)
	}
}

func TestRoutedSessionRetainsOwningPool(t *testing.T) {
	primary := routingPool(t, "main")
	replica := routingPool(t, "replica")

	session := NewSession(primary, SessionConfig{}, lifecycleLogger())
	session.Authenticate()
	defer func() { _ = session.Close(context.Background(), nil) }()

	first, _, err := session.AcquireFrom(context.Background(), replica)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Complete(context.Background(), TransactionOpen); err != nil {
		t.Fatal(err)
	}

	// An open transaction keeps its lease even if a later request selects primary.
	pinned, _, err := session.AcquireFrom(context.Background(), primary)
	if err != nil || pinned != first {
		t.Fatalf("lease migrated: %v", err)
	}

	if err := session.Complete(context.Background(), TransactionIdle); err != nil {
		t.Fatal(err)
	}

	if replica.Snapshot().Idle != 1 || primary.Snapshot().Established != 0 {
		t.Fatal("backend released to the wrong pool")
	}
	if replica.Snapshot().Name != "replica" {
		t.Fatalf("pool identity not published: %q", replica.Snapshot().Name)
	}
}

func TestRouterValidationAndCancellation(t *testing.T) {
	pool := routingPool(t, "main")

	invalid := [][]Target{
		nil,
		{{Name: "main", Role: Replica, Pool: pool}},
		{{Name: "bad/name", Role: Primary, Pool: pool}},
		{{Name: "main", Role: Primary, Pool: nil}},
		{
			{Name: "main", Role: Primary, Pool: pool},
			{Name: "other", Role: Replica, Pool: pool},
		},
	}
	for _, targets := range invalid {
		if _, err := NewRouter(RouterConfig{Targets: targets}); err == nil {
			t.Fatal("invalid target set accepted")
		}
	}

	router, err := NewRouter(RouterConfig{Targets: []Target{{Name: "main", Role: Primary, Pool: pool}}})
	if err != nil {
		t.Fatal(err)
	}

	copied := router.Targets()
	copied[0].Name = "changed"
	if router.Targets()[0].Name != "main" || router.Available("missing") {
		t.Fatal("target identity snapshot changed")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := router.Select(ctx, Read); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled select returned %v", err)
	}
}

func TestRouterPolicyUpdatesAtomically(t *testing.T) {
	mainPool, east := routingPool(t, "main"), routingPool(t, "east")
	router, err := NewRouter(RouterConfig{Targets: []Target{
		{Name: "main", Role: Primary, Pool: mainPool},
		{Name: "east", Role: Replica, Pool: east},
	}})
	if err != nil {
		t.Fatal(err)
	}

	if router.RejectsUnavailable() || router.EventualReads() {
		t.Fatal("unexpected initial policy")
	}

	router.SetPolicy(true, true)
	if !router.RejectsUnavailable() || !router.EventualReads() {
		t.Fatal("policy update not visible")
	}

	router.SetAvailable("east", false)
	if _, err := router.Select(context.Background(), Read); !errors.Is(err, ErrNoReplica) {
		t.Fatalf("updated reject policy not applied: %v", err)
	}

	router.SetPolicy(false, false)
	if router.RejectsUnavailable() || router.EventualReads() {
		t.Fatal("policy reset not visible")
	}
	if got, err := router.Select(context.Background(), Read); err != nil || got.Name != "main" {
		t.Fatalf("updated fallback policy not applied: %+v %v", got, err)
	}
}

func TestRouterPolicyConcurrentReaders(t *testing.T) {
	pool := routingPool(t, "main")
	router, err := NewRouter(RouterConfig{Targets: []Target{
		{Name: "main", Role: Primary, Pool: pool},
	}})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	for range 4 {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 500 {
				_, _ = router.Select(context.Background(), Read)
				_ = router.RejectsUnavailable()
				_ = router.EventualReads()
			}
		}()
	}

	for i := range 500 {
		reject, eventual := i%2 == 0, i%3 == 0
		router.SetPolicy(reject, eventual)
		if got := router.RejectsUnavailable(); got != reject {
			t.Errorf("reject = %v, want %v", got, reject)
			break
		}
		if got := router.EventualReads(); got != eventual {
			t.Errorf("eventual = %v, want %v", got, eventual)
			break
		}
	}

	for range 4 {
		<-done
	}
}

func TestDecisionCapturesFallbackPolicy(t *testing.T) {
	mainPool, replica := routingPool(t, "main"), routingPool(t, "read1")
	router, err := NewRouter(RouterConfig{
		Targets: []Target{
			{Name: "main", Role: Primary, Pool: mainPool},
			{Name: "read1", Role: Replica, Pool: replica},
		},
		EventualReads: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	decision, err := router.Decide(context.Background(), Read, true)
	if err != nil || decision.Target.Name != "read1" || decision.Sticky || !decision.AllowFallback {
		t.Fatalf("unexpected decision: %+v %v", decision, err)
	}

	router.SetPolicy(true, false)
	if !decision.AllowFallback {
		t.Fatal("reload changed a captured decision")
	}

	decision, err = router.Decide(context.Background(), Read, true)
	if err != nil || decision.Target.Name != "main" || !decision.Sticky || decision.AllowFallback {
		t.Fatalf("unexpected decision after policy change: %+v %v", decision, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := router.Decide(ctx, Read, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func BenchmarkRouterSelect(b *testing.B) {
	pool := NewPool(timedDialer{&timedBackend{}}, PoolConfig{}, lifecycleLogger())
	defer func() { _ = pool.Close() }()

	router, err := NewRouter(RouterConfig{Targets: []Target{{Name: "main", Role: Primary, Pool: pool}}})
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	ctx := context.Background()
	for b.Loop() {
		if _, err := router.Select(ctx, Read); err != nil {
			b.Fatal(err)
		}
	}
}
