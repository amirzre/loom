package core

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// Cache stores immutable engine-owned response encodings under opaque digests.
// A miss or declined store never prevents an application query from executing.
type Cache interface {
	// Lookup returns immutable bytes as a string without copying the payload.
	Lookup(context.Context, [32]byte) (string, bool)
	// Store copies data before returning. The caller retains its buffer.
	Store(context.Context, [32]byte, []byte)
}

type cachedResult struct {
	key     [32]byte
	data    string
	expires time.Time
	age     *list.Element
}

// MemoryCache owns a bounded LRU with a fixed insertion TTL. Expiry is lazy
// and reads never renew it.
type MemoryCache struct {
	// mu guards the index, expiry chain, LRU order, and resident byte count.
	mu         sync.Mutex
	index      map[[32]byte]*list.Element
	order      list.List // most recently used first
	byAge      list.List // earliest expiry first
	used       int
	ttl        time.Duration
	entryLimit int
	byteLimit  int
	entryBytes int
	now        func() time.Time
	metrics    Metrics
}

// NewMemoryCache constructs an empty cache. Limits must be positive and
// entryBytes cannot exceed bytes. Entries bound the index and metadata.
func NewMemoryCache(
	ttl time.Duration,
	entries, bytes, entryBytes int,
	metrics Metrics,
) *MemoryCache {
	if ttl <= 0 || entries <= 0 || entryBytes <= 0 || bytes < entryBytes {
		panic("core: invalid cache limits")
	}
	if metrics == nil {
		metrics = NoopMetrics{}
	}

	return &MemoryCache{
		index:      make(map[[32]byte]*list.Element),
		ttl:        ttl,
		entryLimit: entries,
		byteLimit:  bytes,
		entryBytes: entryBytes,
		now:        time.Now,
		metrics:    metrics,
	}
}

// Lookup returns an immutable result while its insertion TTL is valid.
func (c *MemoryCache) Lookup(ctx context.Context, key [32]byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if ctx.Err() != nil {
		return "", false
	}

	if element := c.index[key]; element != nil {
		value := element.Value.(*cachedResult)
		if c.now().Before(value.expires) {
			c.order.MoveToFront(element)
			c.metrics.Counter("loom_cache_hits_total").Add(1)
			return value.data, true
		}
		c.remove(element, true)
	}

	c.metrics.Counter("loom_cache_misses_total").Add(1)
	return "", false
}

// Store admits one immutable result, evicting least-recently-used entries and
// reclaiming expired entries first.
func (c *MemoryCache) Store(ctx context.Context, key [32]byte, data []byte) {
	if ctx.Err() != nil || len(data) > c.entryBytes {
		return
	}

	owned := string(data)

	c.mu.Lock()
	defer c.mu.Unlock()

	if ctx.Err() != nil {
		return
	}

	now := c.now()
	if element := c.index[key]; element != nil {
		c.remove(element, !now.Before(element.Value.(*cachedResult).expires))
	}

	for c.order.Len() >= c.entryLimit || len(data) > c.byteLimit-c.used {
		victim := c.order.Back()

		// Prefer reclaiming an already-expired entry before a live LRU one.
		oldest := c.byAge.Front().Value.(*list.Element)
		if !now.Before(oldest.Value.(*cachedResult).expires) {
			victim = oldest
		}
		c.remove(victim, true)
	}

	value := &cachedResult{key: key, data: owned, expires: now.Add(c.ttl)}
	c.index[key] = c.order.PushFront(value)
	value.age = c.byAge.PushBack(c.index[key])
	c.used += len(data)
}

// remove drops one entry from every index and optionally counts eviction.
func (c *MemoryCache) remove(element *list.Element, evict bool) {
	value := element.Value.(*cachedResult)
	delete(c.index, value.key)
	c.used -= len(value.data)
	c.order.Remove(element)
	c.byAge.Remove(value.age)
	if evict {
		c.metrics.Counter("loom_cache_evictions_total").Add(1)
	}
}
