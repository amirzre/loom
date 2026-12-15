package core

import (
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EventType identifies a supported operator notification.
type EventType string

const (
	// SlowQuery reports an execution exceeding the absolute backend threshold.
	SlowQuery EventType = "slow_query"
	// AnomalousQuery reports an execution exceeding its trained baseline.
	AnomalousQuery EventType = "anomalous_query"
	// BackendUnhealthy reports a published healthy-to-unhealthy transition.
	BackendUnhealthy EventType = "backend_unhealthy"
	// ConfigReloaded reports a successfully accepted configuration reload.
	ConfigReloaded EventType = "config_reloaded"
)

// Valid reports whether the type belongs to the fixed event vocabulary.
func (t EventType) Valid() bool {
	return t == SlowQuery || t == AnomalousQuery || t == BackendUnhealthy || t == ConfigReloaded
}

// Event is an immutable value notification. It deliberately contains no SQL,
// parameters, connection addresses, configuration values or error text.
// Durations are nanoseconds. ID and Timestamp are assigned by the bus.
type Event struct {
	ID              string        `json:"id"`
	Type            EventType     `json:"type"`
	Timestamp       time.Time     `json:"timestamp"`
	Fingerprint     string        `json:"fingerprint,omitempty"`
	BackendDuration time.Duration `json:"backend_duration_ns,omitempty"`
	QueueDuration   time.Duration `json:"queue_duration_ns,omitempty"`
	ClientDuration  time.Duration `json:"client_duration_ns,omitempty"`
	Slow            bool          `json:"slow,omitempty"`
	Anomalous       bool          `json:"anomalous,omitempty"`
	Target          string        `json:"target,omitempty"`
}

// EventBus fans out to at most 16 independent bounded queues. Publish performs
// no I/O and never waits for queue capacity. A nil bus disables notifications.
type EventBus struct {
	// mu protects subscriptions and serializes channel close against publication.
	mu            sync.RWMutex
	subscriptions map[*EventSubscription]bool
	metrics       Metrics
	prefix        string
	sequence      atomic.Uint64
}

// NewEventBus constructs a worker-free bus with process-unique event IDs.
func NewEventBus(metrics Metrics) *EventBus {
	if metrics == nil {
		metrics = NoopMetrics{}
	}
	return &EventBus{
		subscriptions: make(map[*EventSubscription]bool),
		metrics:       metrics,
		prefix:        rand.Text(),
	}
}

// EventSubscription owns a bounded event queue; Close unregisters it. Consumers
// should periodically call TakeDropped and log overflow outside the query path.
type EventSubscription struct {
	bus     *EventBus
	types   map[EventType]bool
	queue   chan Event
	dropped atomic.Uint64
}

// Subscribe registers a queue of 1–4096 events for an explicit nonempty type set.
func (b *EventBus) Subscribe(types []EventType, capacity int) (*EventSubscription, error) {
	if b == nil || capacity < 1 || capacity > 4096 || len(types) < 1 || len(types) > 4 {
		return nil, fmt.Errorf("events: invalid subscription limits")
	}

	s := &EventSubscription{
		bus:   b,
		types: make(map[EventType]bool),
		queue: make(chan Event, capacity),
	}
	for _, t := range types {
		if !t.Valid() || s.types[t] {
			return nil, fmt.Errorf("events: invalid or duplicate event type")
		}
		s.types[t] = true
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subscriptions) >= 16 {
		return nil, fmt.Errorf("events: subscription limit exceeded")
	}
	b.subscriptions[s] = true
	return s, nil
}

// Events exposes the receive-only queue, closed when the subscription closes.
func (s *EventSubscription) Events() <-chan Event { return s.queue }

// TakeDropped atomically consumes the overflow count for rate-limited logging.
func (s *EventSubscription) TakeDropped() uint64 { return s.dropped.Swap(0) }

// Close unregisters the subscription once; buffered events remain readable.
func (s *EventSubscription) Close() {
	b := s.bus
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.subscriptions[s] {
		delete(b.subscriptions, s)
		close(s.queue)
	}
}

// Publish makes a bounded value copy for every matching subscription, dropping
// the newest notification on overflow. Unknown types are ignored. All receivers
// see the same ID, permitting deduplication across retries and destinations.
func (b *EventBus) Publish(e Event) {
	if b == nil || !e.Type.Valid() {
		return
	}

	e.ID = fmt.Sprintf("%s-%d", b.prefix, b.sequence.Add(1))
	e.Timestamp = time.Now().UTC()

	// Admit only a lowercase hex digest, never caller-provided SQL.
	if len(e.Fingerprint) != 64 {
		e.Fingerprint = ""
	}
	for _, c := range e.Fingerprint {
		if c < '0' || (c > '9' && c < 'a') || c > 'f' {
			e.Fingerprint = ""
			break
		}
	}
	e.Fingerprint = strings.Clone(e.Fingerprint)

	if len(e.Target) > 32 || (e.Target != "" && !ValidTargetName(e.Target)) {
		e.Target = ""
	}
	e.Target = strings.Clone(e.Target)

	b.mu.RLock()
	defer b.mu.RUnlock()

	for s := range b.subscriptions {
		if !s.types[e.Type] {
			continue
		}
		select {
		case s.queue <- e:
		default:
			s.dropped.Add(1)
			b.metrics.Counter("loom_webhook_dropped_total").
				With(string(e.Type), "overflow").Add(1)
		}
	}
}
