// Package webhook delivers signed operator events outside the proxy request
// path using bounded queues and capped retries.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
)

// Endpoint is a fixed notification destination and explicit subscription.
type Endpoint struct {
	// URL must use HTTPS, with no credentials, query or fragment.
	URL string
	// Secret signs each attempt; supply at least 32 bytes from secret storage.
	Secret logging.Secret
	// Events selects the event types delivered to this destination.
	Events []core.EventType
	// AllowInsecureLocalHTTP opts into HTTP to a numeric loopback address only.
	AllowInsecureLocalHTTP bool
}

// LogValue hides the destination and signing key, even for invalid input.
func (e Endpoint) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("url", "[REDACTED]"),
		slog.Any("secret", e.Secret),
	)
}

// Config bounds delivery resources. Use DefaultConfig for the default limits.
type Config struct {
	// Endpoints contains at most 16 destinations; empty disables delivery.
	Endpoints []Endpoint
	// QueueSize bounds pending events per endpoint (1–4096).
	QueueSize int
	// Timeout bounds a complete HTTP attempt (1ms–30s).
	Timeout time.Duration
	// MaxAttempts caps total attempts including the first (1–8).
	MaxAttempts int
	// Backoff is the initial retry delay (1ms–1m).
	Backoff time.Duration
	// MaxBackoff caps exponentially growing delays (Backoff–1m).
	MaxBackoff time.Duration
}

// LogValue hides nested endpoint URLs and signing keys when the entire runtime
// configuration is logged; reflected slices do not invoke element LogValuers.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("endpoints", len(c.Endpoints)),
		slog.Int("queue_size", c.QueueSize),
	)
}

// DefaultConfig returns bounded delivery defaults with no destinations.
func DefaultConfig() Config {
	return Config{
		QueueSize:   128,
		Timeout:     2 * time.Second,
		MaxAttempts: 3,
		Backoff:     100 * time.Millisecond,
		MaxBackoff:  2 * time.Second,
	}
}

// Validate rejects unsafe destinations and invalid resource bounds without
// echoing URLs, keys or receiver-controlled text into diagnostics.
func (c Config) Validate() error {
	if len(c.Endpoints) > 16 ||
		c.QueueSize < 1 || c.QueueSize > 4096 ||
		c.Timeout < time.Millisecond || c.Timeout > 30*time.Second ||
		c.MaxAttempts < 1 || c.MaxAttempts > 8 ||
		c.Backoff < time.Millisecond || c.Backoff > time.Minute ||
		c.MaxBackoff < c.Backoff || c.MaxBackoff > time.Minute {
		return fmt.Errorf(
			"webhooks: invalid endpoint count, queue_size, timeout, max_attempts, backoff or max_backoff",
		)
	}

	for i, endpoint := range c.Endpoints {
		u, err := url.Parse(endpoint.URL)
		if err != nil ||
			u.Hostname() == "" ||
			u.User != nil ||
			u.RawQuery != "" ||
			u.ForceQuery ||
			u.Fragment != "" ||
			len(endpoint.URL) > 2048 ||
			u.Opaque != "" {
			return fmt.Errorf(
				"webhooks: endpoint %d requires a URL without credentials, query or fragment", i,
			)
		}

		ip := net.ParseIP(u.Hostname())
		localHTTP := u.Scheme == "http" &&
			endpoint.AllowInsecureLocalHTTP &&
			ip != nil && ip.IsLoopback()
		if u.Scheme != "https" && !localHTTP {
			return fmt.Errorf(
				"webhooks: endpoint %d requires HTTPS or explicit numeric-loopback HTTP", i,
			)
		}

		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return fmt.Errorf("webhooks: endpoint %d has invalid port", i)
			}
		}

		if len(endpoint.Secret) < 32 || len(endpoint.Secret) > 4096 {
			return fmt.Errorf("webhooks: endpoint %d secret must contain 32–4096 bytes", i)
		}
		if len(endpoint.Events) < 1 || len(endpoint.Events) > 4 {
			return fmt.Errorf("webhooks: endpoint %d requires explicit events", i)
		}

		seen := make(map[core.EventType]bool, len(endpoint.Events))
		for _, event := range endpoint.Events {
			if !event.Valid() || seen[event] {
				return fmt.Errorf("webhooks: endpoint %d has invalid or duplicate events", i)
			}
			seen[event] = true
		}
	}
	return nil
}

type destination struct {
	endpoint     Endpoint
	subscription *core.EventSubscription
	log          *slog.Logger
}

// Dispatcher owns one cancelable worker per endpoint and a private HTTP
// transport. Close cancels in-flight requests and backoffs, unregisters queues
// and joins every worker. It does not promise persistence or shutdown draining.
type Dispatcher struct {
	cfg          Config
	metrics      core.Metrics
	client       *http.Client
	cancel       context.CancelFunc
	done         chan struct{}
	once         sync.Once
	destinations []destination
}

// Start validates and freezes settings, registers subscriptions and starts owned
// workers. Workers use ctx, never a query's context. A nil logger or bus is invalid.
func Start(
	ctx context.Context,
	bus *core.EventBus,
	cfg Config,
	metrics core.Metrics,
	log *slog.Logger,
) (*Dispatcher, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if bus == nil || log == nil {
		return nil, fmt.Errorf("webhooks: bus and logger required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("webhooks: start: %w", err)
	}
	if metrics == nil {
		metrics = core.NoopMetrics{}
	}

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   cfg.Timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:      true,
		IdleConnTimeout:        30 * time.Second,
		TLSHandshakeTimeout:    cfg.Timeout,
		ResponseHeaderTimeout:  cfg.Timeout,
		MaxConnsPerHost:        16,
		MaxIdleConns:           16,
		MaxIdleConnsPerHost:    1,
		MaxResponseHeaderBytes: 16 << 10,
	}
	// Destinations are explicit operator configuration. Bypass environment
	// proxies so a loopback opt-in cannot send signed events to a proxy.
	transport.Proxy = nil

	workerCtx, cancel := context.WithCancel(ctx)
	d := &Dispatcher{
		cfg:     cfg,
		metrics: metrics,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	d.client = &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for i, endpoint := range cfg.Endpoints {
		endpoint.Events = slices.Clone(endpoint.Events)
		subscription, err := bus.Subscribe(endpoint.Events, cfg.QueueSize)
		if err != nil {
			for _, dest := range d.destinations {
				dest.subscription.Close()
			}
			cancel()
			transport.CloseIdleConnections()
			return nil, fmt.Errorf("webhooks: subscribe: %w", err)
		}
		d.destinations = append(d.destinations, destination{
			endpoint:     endpoint,
			subscription: subscription,
			log:          log.With("webhook_index", i),
		})
	}

	var wg sync.WaitGroup
	for _, dest := range d.destinations {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.run(workerCtx, dest)
		}()
	}
	go func() {
		wg.Wait()
		transport.CloseIdleConnections()
		close(d.done)
	}()

	log.Info("webhook delivery started",
		"endpoints", len(d.destinations),
		"queue_size", cfg.QueueSize,
	)
	return d, nil
}

// Close cancels delivery and joins workers within ctx. It is idempotent and can
// be called again after a timeout to finish joining. Pending events are dropped.
func (d *Dispatcher) Close(ctx context.Context) error {
	d.once.Do(d.cancel)
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("webhooks: join: %w", ctx.Err())
	}
}

func (d *Dispatcher) logDrops(dest destination) {
	if n := dest.subscription.TakeDropped(); n > 0 {
		dest.log.Warn("webhook queue overflow", "dropped", n)
	}
}

func (d *Dispatcher) run(ctx context.Context, dest destination) {
	defer func() {
		dest.subscription.Close()
		for event := range dest.subscription.Events() {
			d.drop(event)
		}
		d.logDrops(dest)
	}()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.logDrops(dest)
		case event, ok := <-dest.subscription.Events():
			if !ok {
				return
			}
			d.deliver(ctx, dest, event)
		}
	}
}

func (d *Dispatcher) drop(event core.Event) {
	d.metrics.Counter("loom_webhook_dropped_total").
		With(string(event.Type), "shutdown").Add(1)
}

func (d *Dispatcher) deliver(ctx context.Context, dest destination, event core.Event) {
	body, err := json.Marshal(event)
	if err != nil {
		dest.log.Error("webhook payload encoding failed")
		d.metrics.Counter("loom_webhook_deliveries_total").
			With(string(event.Type), "failed").Add(1)
		return
	}

	delay := d.cfg.Backoff
	for attempt := 1; attempt <= d.cfg.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			d.drop(event)
			return
		}

		status, err := d.attempt(ctx, dest.endpoint, event, body)
		if ctx.Err() != nil {
			d.drop(event)
			return
		}
		if err == nil && status >= 200 && status < 300 {
			d.metrics.Counter("loom_webhook_deliveries_total").
				With(string(event.Type), "success").Add(1)
			return
		}

		retryable := err != nil || status == 408 || status == 429 || status >= 500
		if !retryable || attempt == d.cfg.MaxAttempts {
			d.metrics.Counter("loom_webhook_deliveries_total").
				With(string(event.Type), "failed").Add(1)
			dest.log.Warn("webhook delivery failed",
				"event", event.Type,
				"attempts", attempt,
				"http_status", status,
			)
			return
		}

		d.metrics.Counter("loom_webhook_deliveries_total").
			With(string(event.Type), "retry").Add(1)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			d.drop(event)
			return
		case <-timer.C:
		}
		delay = min(delay*2, d.cfg.MaxBackoff)
	}
}

// attempt sends one signed HTTP POST and reports the status code. Receiver
// bodies are closed unread and never logged.
func (d *Dispatcher) attempt(
	ctx context.Context,
	endpoint Endpoint,
	event core.Event,
	body []byte,
) (int, error) {
	started := time.Now()
	defer func() {
		d.metrics.Histogram("loom_webhook_attempt_duration_seconds").
			With(string(event.Type)).Observe(time.Since(started).Seconds())
	}()

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(endpoint.Secret))
	_, _ = mac.Write([]byte(timestamp + "."))
	_, _ = mac.Write(body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("webhook: request construction failed")
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Loom-Webhook/1")
	req.Header.Set("X-Loom-Timestamp", timestamp)
	req.Header.Set("X-Loom-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Loom-Event-ID", event.ID)

	response, err := d.client.Do(req)
	if err != nil {
		return 0, errors.New("webhook: HTTP attempt failed")
	}
	// Do not read or log receiver-controlled bodies. Closing unread bodies bounds
	// resource use even for streaming or maliciously large responses.
	_ = response.Body.Close()

	// The delivery policy decides retryability from the status code, so a
	// completed exchange is not itself a transport error.
	return response.StatusCode, nil
}
