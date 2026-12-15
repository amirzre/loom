package core_test

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
)

func TestEventBusSubscriptionsOverflowAndClose(t *testing.T) {
	registry := metrics.New(logging.New(logging.Config{Level: "error"}))
	bus := core.NewEventBus(registry)

	first, err := bus.Subscribe([]core.EventType{core.SlowQuery}, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := bus.Subscribe([]core.EventType{core.ConfigReloaded, core.SlowQuery}, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	bus.Publish(core.Event{Type: core.SlowQuery, Fingerprint: "SELECT private", Target: "invalid target"})

	a, b := <-first.Events(), <-second.Events()
	if a.ID == "" || a.ID != b.ID || a.Timestamp.IsZero() || a.Fingerprint != "" || a.Target != "" {
		t.Fatalf("unsafe or inconsistent event: %+v %+v", a, b)
	}

	bus.Publish(core.Event{Type: core.ConfigReloaded})
	select {
	case <-first.Events():
		t.Fatal("wrong subscription received event")
	default:
	}

	bus.Publish(core.Event{Type: core.SlowQuery})
	bus.Publish(core.Event{Type: core.SlowQuery})
	if first.TakeDropped() != 1 || first.TakeDropped() != 0 {
		t.Fatal("overflow not counted exactly once")
	}
	if len(second.Events()) != 2 {
		t.Fatal("independent receiver did not receive events")
	}

	first.Close()
	first.Close()
	<-first.Events()
	if _, ok := <-first.Events(); ok {
		t.Fatal("subscription channel not closed")
	}

	bus.Publish(core.Event{Type: core.EventType("invalid")})
	var disabled *core.EventBus
	disabled.Publish(core.Event{Type: core.SlowQuery})

	recorder := httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(recorder.Body.String(), `loom_webhook_dropped_total{event="slow_query",reason="overflow"} 2`) {
		t.Fatalf("overflow metric missing:\n%s", recorder.Body.String())
	}
}

func TestEventBusLimitsAndConcurrentClose(t *testing.T) {
	bus := core.NewEventBus(nil)

	for _, tc := range []struct {
		types    []core.EventType
		capacity int
	}{
		{nil, 1},
		{[]core.EventType{core.SlowQuery}, 0},
		{[]core.EventType{core.SlowQuery}, 4097},
		{[]core.EventType{"bad"}, 1},
		{[]core.EventType{core.SlowQuery, core.SlowQuery}, 1},
	} {
		if subscription, err := bus.Subscribe(tc.types, tc.capacity); err == nil {
			subscription.Close()
			t.Fatal("accepted invalid subscription")
		}
	}

	var subscriptions []*core.EventSubscription
	for range 16 {
		subscription, err := bus.Subscribe([]core.EventType{core.SlowQuery}, 1)
		if err != nil {
			t.Fatal(err)
		}
		subscriptions = append(subscriptions, subscription)
	}
	if _, err := bus.Subscribe([]core.EventType{core.SlowQuery}, 1); err == nil {
		t.Fatal("subscriber cap exceeded")
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				bus.Publish(core.Event{Type: core.SlowQuery})
			}
		}()
	}
	for _, subscription := range subscriptions {
		subscription.Close()
	}
	wg.Wait()

	after, err := bus.Subscribe([]core.EventType{core.SlowQuery}, 1)
	if err != nil {
		t.Fatal(err)
	}
	after.Close()
}

func TestQueryMonitorPublishesClassifiedEventsWithoutParameters(t *testing.T) {
	bus := core.NewEventBus(nil)
	subscription, err := bus.Subscribe([]core.EventType{core.SlowQuery, core.AnomalousQuery}, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()

	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		Events:            bus,
		MinSamples:        1,
		SlowThreshold:     time.Second,
		CaptureParameters: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	record := core.QueryRecord{
		Backend:         "private-host",
		Fingerprints:    core.FingerprintSQL("SELECT 'private-literal'"),
		Parameters:      core.QueryParameters{{Value: "private-value"}},
		BackendDuration: time.Millisecond,
	}
	monitor.Observe(record)
	if len(subscription.Events()) != 0 {
		t.Fatal("normal query emitted an event")
	}

	record.BackendDuration = 2 * time.Second
	observation := monitor.Observe(record)
	if !observation.Slow || !observation.Anomalous || len(observation.Parameters) != 1 {
		t.Fatal("classification failed")
	}

	first, second := <-subscription.Events(), <-subscription.Events()
	if first.Type != core.SlowQuery ||
		second.Type != core.AnomalousQuery ||
		first.Fingerprint != record.Fingerprints[0].Hash ||
		first.BackendDuration != 2*time.Second ||
		!first.Slow || !first.Anomalous {
		t.Fatalf("wrong event: %+v", first)
	}

	record.CacheHit = true
	monitor.Observe(record)
	if len(subscription.Events()) != 0 {
		t.Fatal("cache hit emitted a query alert")
	}
}
