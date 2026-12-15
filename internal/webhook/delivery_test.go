package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
)

const testSecret logging.Secret = "test-signing-key-test-signing-key-test-signing-key-"

func testEndpoint(url string) Endpoint {
	return Endpoint{
		URL:                    url,
		Secret:                 testSecret,
		Events:                 []core.EventType{core.SlowQuery},
		AllowInsecureLocalHTTP: true,
	}
}

func startDelivery(t *testing.T, cfg Config) (*core.EventBus, *Dispatcher, *metrics.Registry) {
	t.Helper()

	log := logging.New(logging.Config{Level: "error"})
	registry := metrics.New(log)
	bus := core.NewEventBus(registry)

	dispatcher, err := Start(context.Background(), bus, cfg, registry, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := dispatcher.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return bus, dispatcher, registry
}

func metricBody(registry *metrics.Registry) string {
	recorder := httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	return recorder.Body.String()
}

func waitMetric(t *testing.T, registry *metrics.Registry, want string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(metricBody(registry), want) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("missing metric %s:\n%s", want, metricBody(registry))
}

func TestSignedDeliveryRetainsPayloadAcrossRetries(t *testing.T) {
	type request struct {
		body   []byte
		header http.Header
		at     time.Time
	}

	requests := make(chan request, 4)
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- request{body, r.Header.Clone(), time.Now()}
		if calls.Add(1) < 4 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()

	cfg := DefaultConfig()
	cfg.Endpoints = []Endpoint{testEndpoint(receiver.URL)}
	cfg.Backoff = 10 * time.Millisecond
	cfg.MaxBackoff = 25 * time.Millisecond
	cfg.MaxAttempts = 4

	bus, _, registry := startDelivery(t, cfg)
	bus.Publish(core.Event{Type: core.ConfigReloaded}) // not subscribed
	bus.Publish(core.Event{
		Type:            core.SlowQuery,
		Fingerprint:     strings.Repeat("a", 64),
		BackendDuration: 2 * time.Second,
		Slow:            true,
	})

	var previous request
	for i := range 4 {
		var got request
		select {
		case got = <-requests:
		case <-time.After(2 * time.Second):
			t.Fatal("delivery missing")
		}

		if got.header.Get("Content-Type") != "application/json" || got.header.Get("X-Loom-Event-ID") == "" {
			t.Fatal("missing headers")
		}

		timestamp := got.header.Get("X-Loom-Timestamp")
		seconds, err := strconv.ParseInt(timestamp, 10, 64)
		if err != nil || time.Since(time.Unix(seconds, 0)) > 3*time.Second {
			t.Fatal("invalid signing timestamp")
		}

		mac := hmac.New(sha256.New, []byte(testSecret))
		_, _ = mac.Write([]byte(timestamp + "."))
		_, _ = mac.Write(got.body)
		if !hmac.Equal(
			[]byte(got.header.Get("X-Loom-Signature")),
			[]byte("sha256="+hex.EncodeToString(mac.Sum(nil))),
		) {
			t.Fatal("invalid HMAC")
		}

		var event core.Event
		if err := json.Unmarshal(got.body, &event); err != nil {
			t.Fatal(err)
		}
		if event.ID != got.header.Get("X-Loom-Event-ID") ||
			event.Type != core.SlowQuery ||
			event.BackendDuration != 2*time.Second ||
			!event.Slow {
			t.Fatalf("wrong event: %+v", event)
		}

		if i > 0 {
			if !bytes.Equal(got.body, previous.body) {
				t.Fatal("retry changed payload or ID")
			}
			minimum := []time.Duration{0, 10 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond}[i]
			if got.at.Sub(previous.at) < minimum {
				t.Fatalf("retry too early: %v", got.at.Sub(previous.at))
			}
		}
		previous = got
	}

	waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="success"} 1`)
	waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="retry"} 3`)
	if !strings.Contains(metricBody(registry), "loom_instrumentation_errors_total 0") {
		t.Fatal("invalid instruments")
	}
}

func TestRetryStatusPolicyAndCap(t *testing.T) {
	for _, tc := range []struct{ status, attempts int }{
		{400, 1}, {401, 1}, {302, 1}, {408, 3}, {429, 3}, {500, 3}, {503, 3},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			var calls atomic.Int32
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
			}))
			defer receiver.Close()

			cfg := DefaultConfig()
			cfg.Endpoints = []Endpoint{testEndpoint(receiver.URL)}
			cfg.Backoff = time.Millisecond
			cfg.MaxBackoff = time.Millisecond

			bus, dispatcher, registry := startDelivery(t, cfg)
			bus.Publish(core.Event{Type: core.SlowQuery})
			waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="failed"} 1`)
			if err := dispatcher.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
			if int(calls.Load()) != tc.attempts {
				t.Fatalf("attempts %d, want %d", calls.Load(), tc.attempts)
			}
		})
	}
}

func TestNoRedirectOrCredentialsForwarded(t *testing.T) {
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
	}))
	defer target.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()

	cfg := DefaultConfig()
	cfg.Endpoints = []Endpoint{testEndpoint(redirect.URL)}

	bus, _, registry := startDelivery(t, cfg)
	bus.Publish(core.Event{Type: core.SlowQuery})
	waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="failed"} 1`)
	if forwarded.Load() != 0 {
		t.Fatal("signed payload followed redirect")
	}
}

func TestSlowReceiverIsolatedOverflowAndShutdown(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	defer slow.Close()
	defer unblock()

	received := make(chan struct{}, 1)
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case received <- struct{}{}:
		default:
		}
		w.WriteHeader(204)
	}))
	defer fast.Close()

	cfg := DefaultConfig()
	cfg.Timeout = 30 * time.Second
	cfg.QueueSize = 1
	cfg.Endpoints = []Endpoint{testEndpoint(slow.URL), testEndpoint(fast.URL)}

	bus, dispatcher, registry := startDelivery(t, cfg)
	bus.Publish(core.Event{Type: core.SlowQuery})

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("slow receiver not entered")
	}
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("slow receiver blocked fast receiver")
	}

	published := make(chan struct{})
	go func() {
		for range 1000 {
			bus.Publish(core.Event{Type: core.SlowQuery})
		}
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("receiver backpressured publisher")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := dispatcher.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Close(ctx); err != nil {
		t.Fatal(err)
	}
	unblock()

	body := metricBody(registry)
	if !strings.Contains(body, `loom_webhook_dropped_total{event="slow_query",reason="overflow"}`) ||
		!strings.Contains(body, `loom_webhook_dropped_total{event="slow_query",reason="shutdown"}`) {
		t.Fatal(body)
	}
}

func TestRequestTimeoutAndCancelBackoff(t *testing.T) {
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer receiver.Close()

	cfg := DefaultConfig()
	cfg.Endpoints = []Endpoint{testEndpoint(receiver.URL)}
	cfg.Timeout = 10 * time.Millisecond
	cfg.Backoff = time.Minute
	cfg.MaxBackoff = time.Minute

	bus, dispatcher, registry := startDelivery(t, cfg)
	bus.Publish(core.Event{Type: core.SlowQuery})
	waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="retry"} 1`)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := dispatcher.Close(ctx); err != nil {
		t.Fatal(err)
	}
	waitMetric(t, registry, `loom_webhook_dropped_total{event="slow_query",reason="shutdown"} 1`)
}

func TestUnreachableAndUntrustedTLSFailClosed(t *testing.T) {
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()

	var calls atomic.Int32
	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer untrusted.Close()

	for _, endpointURL := range []string{closed.URL, untrusted.URL} {
		cfg := DefaultConfig()
		cfg.Endpoints = []Endpoint{testEndpoint(endpointURL)}
		cfg.MaxAttempts = 2
		cfg.Backoff = time.Millisecond
		cfg.MaxBackoff = time.Millisecond

		bus, _, registry := startDelivery(t, cfg)
		bus.Publish(core.Event{Type: core.SlowQuery})
		waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="failed"} 1`)
		waitMetric(t, registry, `loom_webhook_deliveries_total{event="slow_query",result="retry"} 1`)
	}
	if calls.Load() != 0 {
		t.Fatal("untrusted TLS accepted")
	}
}

func TestValidationRejectsUnsafeDestinationsAndLimits(t *testing.T) {
	for _, endpointURL := range []string{
		"http://example.com",
		"http://localhost:8080",
		"http://0.0.0.0",
		"https://user:private@example.com",
		"https://example.com/?token=private",
		"https://example.com/#private",
		"file:///private",
		"https://example.com:0",
		"https://example.com:99999",
		"https://%",
	} {
		cfg := DefaultConfig()
		cfg.Endpoints = []Endpoint{testEndpoint(endpointURL)}
		if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("URL validation failure or leak: %v", err)
		}
	}

	for _, mutate := range []func(*Config){
		func(c *Config) { c.QueueSize = 0 },
		func(c *Config) { c.QueueSize = 4097 },
		func(c *Config) { c.MaxAttempts = 9 },
		func(c *Config) { c.Timeout = 31 * time.Second },
		func(c *Config) { c.MaxBackoff = c.Backoff - 1 },
		func(c *Config) { c.Endpoints[0].Secret = "short" },
		func(c *Config) { c.Endpoints[0].Events = nil },
		func(c *Config) { c.Endpoints[0].Events = []core.EventType{core.SlowQuery, core.SlowQuery} },
		func(c *Config) { c.Endpoints[0].Events = []core.EventType{"bad"} },
	} {
		cfg := DefaultConfig()
		cfg.Endpoints = []Endpoint{testEndpoint("https://example.com")}
		mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Start(ctx, core.NewEventBus(nil), DefaultConfig(), nil, logging.New(logging.Config{})); err == nil {
		t.Fatal("canceled startup accepted")
	}
}

func TestConfigRedactsNestedEndpoints(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Endpoints = []Endpoint{testEndpoint("https://private-receiver.example/events")}

	for _, value := range []string{cfg.LogValue().String(), cfg.Endpoints[0].LogValue().String()} {
		if strings.Contains(value, string(testSecret)) || strings.Contains(value, "private-receiver") {
			t.Fatal("secret-bearing config did not redact")
		}
	}
}
