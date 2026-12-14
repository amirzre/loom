package core

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestResultCache(t *testing.T) {
	ctx := context.Background()
	a, b, d := [32]byte{1}, [32]byte{2}, [32]byte{3}
	cache := NewMemoryCache(time.Second, 2, 10, 5, NoopMetrics{})

	clock := time.Now()
	cache.now = func() time.Time { return clock }

	cache.Store(ctx, a, []byte("first"))
	clock = clock.Add(750 * time.Millisecond)
	cache.Store(ctx, b, []byte("next"))

	if value, ok := cache.Lookup(ctx, a); !ok || value != "first" {
		t.Fatal("lost entry")
	}

	cache.Store(ctx, d, []byte("last"))
	if _, ok := cache.Lookup(ctx, b); ok {
		t.Fatal("LRU entry retained")
	}

	// Reads must not renew the insertion TTL.
	clock = clock.Add(250 * time.Millisecond)
	if _, ok := cache.Lookup(ctx, a); ok {
		t.Fatal("TTL refreshed by lookup")
	}

	// An entry larger than the per-entry limit is refused.
	cache.Store(ctx, d, []byte("large!"))
	if value, _ := cache.Lookup(ctx, d); value != "last" {
		t.Fatal("oversized result replaced the entry")
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok := cache.Lookup(cancelCtx, d); ok {
		t.Fatal("cancelled lookup succeeded")
	}
	cache.Store(cancelCtx, b, []byte("x"))
	if _, ok := cache.Lookup(ctx, b); ok {
		t.Fatal("cancelled store admitted an entry")
	}
}

func BenchmarkResultCache(b *testing.B) {
	cache := NewMemoryCache(time.Minute, 1, 1024, 1024, NoopMetrics{})
	key := [32]byte{1}
	cache.Store(b.Context(), key, []byte("result"))

	for b.Loop() {
		cache.Lookup(b.Context(), key)
	}
}

func TestCacheConcurrentCapacityAndOwnership(t *testing.T) {
	cache := NewMemoryCache(time.Hour, 256, 63, 8, nil)

	var wg sync.WaitGroup
	for i := range byte(48) {
		wg.Go(func() {
			key := [32]byte{i}
			for range 20 {
				cache.Store(t.Context(), key, []byte("12345678"))
				cache.Lookup(t.Context(), key)
			}
		})
	}
	wg.Wait()

	if cache.used > 63 || cache.order.Len() > 7 {
		t.Fatalf("unbounded retained bytes: used=%d entries=%d", cache.used, cache.order.Len())
	}
}

func TestCacheOwnsStoredBytes(t *testing.T) {
	cache := NewMemoryCache(time.Hour, 2, 10, 10, nil)
	key := [32]byte{7}

	data := []byte("before")
	cache.Store(t.Context(), key, data)
	data[0] = 'x'
	if got, ok := cache.Lookup(t.Context(), key); !ok || got != "before" {
		t.Fatal("caller modified a cached response")
	}

	cache.Store(t.Context(), key, []byte("after"))
	if got, _ := cache.Lookup(t.Context(), key); got != "after" || cache.used != 5 || cache.order.Len() != 1 {
		t.Fatalf("replacement accounting: value=%q used=%d entries=%d", got, cache.used, cache.order.Len())
	}
}

func TestAdmissionReclaimsExpiredBeforeLiveLRU(t *testing.T) {
	cache := NewMemoryCache(time.Second, 2, 16, 8, nil)
	now := time.Now()
	cache.now = func() time.Time { return now }

	a, b, d := [32]byte{1}, [32]byte{2}, [32]byte{3}
	cache.Store(t.Context(), a, []byte("a"))
	now = now.Add(time.Second / 2)
	cache.Store(t.Context(), b, []byte("b"))
	cache.Lookup(t.Context(), a) // Make the oldest entry most recently used.
	now = now.Add(time.Second / 2)
	cache.Store(t.Context(), d, []byte("d"))

	if _, ok := cache.Lookup(t.Context(), b); !ok {
		t.Fatal("expired MRU displaced live LRU")
	}
}
