// Package metrics implements core's bounded metrics catalog with Prometheus.
package metrics

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"

	"github.com/amirzre/loom/internal/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type definition struct {
	name   string
	help   string
	labels []string
	values [][]string
}

// Registry owns its instruments and runtime collectors. No global registry is
// used. Instruments never perform network I/O and reject labels outside the
// catalog.
type Registry struct {
	registry   *prometheus.Registry
	counters   map[string]*counter
	histograms map[string]*histogram
	gauges     map[string]*gauge
	invalid    prometheus.Counter
	log        *slog.Logger
}

// New constructs a private registry whose only pool target is "primary".
// A nil logger is a programmer error.
func New(log *slog.Logger) *Registry {
	return newRegistry(log, []string{"primary"})
}

// NewWithTargets constructs a private registry with a validated fixed target
// vocabulary of 1-16 names. No client-supplied target label is admitted.
func NewWithTargets(log *slog.Logger, names []string) (*Registry, error) {
	if len(names) < 1 || len(names) > 16 {
		return nil, fmt.Errorf("metrics: require 1-16 target names")
	}

	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !core.ValidTargetName(name) || seen[name] {
			return nil, fmt.Errorf("metrics: invalid or duplicate target name")
		}
		seen[name] = true
	}
	return newRegistry(log, slices.Clone(names)), nil
}

func newRegistry(log *slog.Logger, names []string) *Registry {
	if log == nil {
		panic("metrics: nil logger")
	}

	r := &Registry{
		registry:   prometheus.NewRegistry(),
		counters:   make(map[string]*counter),
		histograms: make(map[string]*histogram),
		gauges:     make(map[string]*gauge),
		log:        log,
	}
	r.invalid = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "loom_instrumentation_errors_total",
		Help: "Invalid internal instrument names, labels or values rejected.",
	})
	r.registry.MustRegister(
		r.invalid,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	for _, d := range []definition{
		{
			name:   "loom_admin_requests_total",
			help:   "Admin HTTP requests by bounded route/method/status class.",
			labels: []string{"route", "method", "status"},
			values: [][]string{
				{
					"/api/v1/ws/queries", "/api/v1/overview", "/healthz", "/metrics",
					"/api/v1/status", "/api/v1/pools", "/api/v1/queries/recent",
					"/api/v1/queries/slow", "/api/v1/queries/anomalous", "other",
				},
				{"GET", "other"},
				{"1xx", "2xx", "3xx", "4xx", "5xx"},
			},
		},
		{
			name:   "loom_auth_failures_total",
			help:   "Authentication failures by surface.",
			labels: []string{"surface"},
			values: [][]string{{"admin_api", "client"}},
		},
		{
			name:   "loom_dashboard_stream_total",
			help:   "Dashboard query stream admission and write failures.",
			labels: []string{"result"},
			values: [][]string{{"connected", "capacity", "error"}},
		},
		{
			name: "loom_dashboard_stream_dropped_total",
			help: "Per-reader query records missed due to bounded history overwrite.",
		},
		{
			name:   "loom_client_connections_total",
			help:   "Completed client connections by reason.",
			labels: []string{"reason"},
			values: [][]string{{"normal", "error", "timeout"}},
		},
		{
			name:   "loom_webhook_deliveries_total",
			help:   "Webhook delivery outcomes and scheduled retries.",
			labels: []string{"event", "result"},
			values: [][]string{
				{"slow_query", "anomalous_query", "backend_unhealthy", "config_reloaded"},
				{"success", "retry", "failed"},
			},
		},
		{
			name:   "loom_webhook_dropped_total",
			help:   "Webhook notifications discarded per destination.",
			labels: []string{"event", "reason"},
			values: [][]string{
				{"slow_query", "anomalous_query", "backend_unhealthy", "config_reloaded"},
				{"overflow", "shutdown"},
			},
		},
		{
			name:   "loom_config_reload_total",
			help:   "Configuration reload attempts by result.",
			labels: []string{"result"},
			values: [][]string{{"success", "rejected"}},
		},
		{
			name: "loom_cache_hits_total",
			help: "Eligible result-cache hits.",
		},
		{
			name: "loom_cache_misses_total",
			help: "Eligible result-cache misses.",
		},
		{
			name: "loom_cache_evictions_total",
			help: "Entries removed by capacity or observed expiry.",
		},
		{
			name:   "loom_tls_handshake_failures_total",
			help:   "Failed PostgreSQL TLS handshakes or required-encryption refusals.",
			labels: []string{"leg"},
			values: [][]string{{"client", "backend"}},
		},
		{
			name:   "loom_router_decisions_total",
			help:   "Routing decisions by configured target.",
			labels: []string{"target"},
			values: [][]string{names},
		},
		{
			name:   "loom_pool_acquire_total",
			help:   "Pool acquisitions by result.",
			labels: []string{"pool", "result"},
			values: [][]string{names, {"success", "timeout", "error"}},
		},
		{
			name:   "loom_pool_exhausted_total",
			help:   "Acquisitions rejected by capacity, waiter count or wait deadline.",
			labels: []string{"pool"},
			values: [][]string{names},
		},
		{
			name: "loom_query_slow_total",
			help: "Executions above the absolute backend threshold.",
		},
		{
			name: "loom_query_anomalous_total",
			help: "Executions above their prior backend/query-shape baseline.",
		},
		{
			name:   "loom_query_total",
			help:   "Completed query executions by type and outcome.",
			labels: []string{"type", "outcome"},
			values: [][]string{{"unknown", "read", "write"}, {"success", "error"}},
		},
		{
			name:   "loom_errors_total",
			help:   "Failures by bounded subsystem category.",
			labels: []string{"category"},
			values: [][]string{{
				"listen", "accept", "dial", "health", "pool", "query",
				"handshake", "session", "cleanup", "idle_in_transaction",
				"fingerprint", "routing",
			}},
		},
	} {
		vec := prometheus.NewCounterVec(prometheus.CounterOpts{Name: d.name, Help: d.help}, d.labels)
		r.registry.MustRegister(vec)
		r.counters[d.name] = &counter{owner: r, def: d, vec: vec}
	}

	for _, d := range []definition{
		{
			name:   "loom_webhook_attempt_duration_seconds",
			help:   "Webhook HTTP attempt duration including unsuccessful attempts.",
			labels: []string{"event"},
			values: [][]string{{
				"slow_query", "anomalous_query", "backend_unhealthy", "config_reloaded",
			}},
		},
		{
			name:   "loom_admin_request_duration_seconds",
			help:   "Admin HTTP request latency.",
			labels: []string{"route"},
			values: [][]string{{
				"/api/v1/ws/queries", "/api/v1/overview", "/healthz", "/metrics",
				"/api/v1/status", "/api/v1/pools", "/api/v1/queries/recent",
				"/api/v1/queries/slow", "/api/v1/queries/anomalous", "other",
			}},
		},
		{
			name: "loom_client_connection_duration_seconds",
			help: "Client connection lifetime.",
		},
		{
			name:   "loom_pool_wait_duration_seconds",
			help:   "Time queued for pool capacity, excluding dial and health checks.",
			labels: []string{"pool"},
			values: [][]string{names},
		},
		{
			name:   "loom_pool_acquire_duration_seconds",
			help:   "Full pool acquisition latency, including I/O.",
			labels: []string{"pool"},
			values: [][]string{names},
		},
		{
			name:   "loom_backend_health_check_duration_seconds",
			help:   "Backend health check round trip.",
			labels: []string{"backend"},
			values: [][]string{names},
		},
		{
			name:   "loom_query_backend_duration_seconds",
			help:   "Backend query round trip excluding measured client writes.",
			labels: []string{"type"},
			values: [][]string{{"unknown", "read", "write"}},
		},
		{
			name:   "loom_query_client_duration_seconds",
			help:   "Observed client request transfer and response write time, excluding idle.",
			labels: []string{"type"},
			values: [][]string{{"unknown", "read", "write"}},
		},
		{
			name:   "loom_query_queue_wait_seconds",
			help:   "Time queued for query backend capacity.",
			labels: []string{"pool"},
			values: [][]string{names},
		},
	} {
		vec := prometheus.NewHistogramVec(
			prometheus.HistogramOpts{Name: d.name, Help: d.help, Buckets: prometheus.DefBuckets},
			d.labels,
		)
		r.registry.MustRegister(vec)
		r.histograms[d.name] = &histogram{owner: r, def: d, vec: vec}
	}

	for _, d := range []definition{
		{
			name: "loom_dashboard_stream_clients",
			help: "Currently admitted dashboard query stream handlers.",
		},
		{
			name: "loom_client_connections_active",
			help: "Currently connected clients.",
		},
		{
			name:   "loom_pool_connections",
			help:   "Established pool connections by state.",
			labels: []string{"pool", "state"},
			values: [][]string{names, {"idle", "in_use", "checking", "closing"}},
		},
		{
			name:   "loom_backend_healthy",
			help:   "Outcome of the latest backend dial or health check; zero before first success.",
			labels: []string{"backend"},
			values: [][]string{names},
		},
	} {
		vec := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: d.name, Help: d.help}, d.labels)
		r.registry.MustRegister(vec)
		r.gauges[d.name] = &gauge{owner: r, def: d, vec: vec}
	}

	return r
}

// Counter resolves a known counter; unknown names become no-op instruments.
func (r *Registry) Counter(name string) core.Counter {
	if value, ok := r.counters[name]; ok {
		return value
	}
	r.invalid.Inc()
	return core.NoopMetrics{}.Counter("")
}

// Histogram resolves a known histogram; unknown names become no-op instruments.
func (r *Registry) Histogram(name string) core.Histogram {
	if value, ok := r.histograms[name]; ok {
		return value
	}
	r.invalid.Inc()
	return core.NoopMetrics{}.Histogram("")
}

// Gauge resolves a known gauge; unknown names become no-op instruments.
func (r *Registry) Gauge(name string) core.Gauge {
	if value, ok := r.gauges[name]; ok {
		return value
	}
	r.invalid.Inc()
	return core.NoopMetrics{}.Gauge("")
}

// Handler returns a /metrics handler for this registry, including runtime
// collectors.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.registry, promhttp.HandlerOpts{
		ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelError),
	})
}

func valid(d definition, values []string) bool {
	if len(d.values) != len(values) {
		return false
	}
	for i, value := range values {
		found := false
		for _, allowed := range d.values[i] {
			if value == allowed {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

type counter struct {
	owner *Registry
	def   definition
	vec   *prometheus.CounterVec
	bound prometheus.Counter
}

func (c *counter) With(values ...string) core.Counter {
	if !valid(c.def, values) {
		c.owner.invalid.Inc()
		return core.NoopMetrics{}.Counter("")
	}
	return &counter{
		owner: c.owner,
		def:   c.def,
		vec:   c.vec,
		bound: c.vec.WithLabelValues(values...),
	}
}

func (c *counter) Add(value float64) {
	if !finite(value) || value < 0 {
		c.owner.invalid.Inc()
		return
	}
	if c.bound != nil {
		c.bound.Add(value)
		return
	}
	if len(c.def.labels) == 0 {
		c.vec.WithLabelValues().Add(value)
		return
	}
	c.owner.invalid.Inc()
}

type histogram struct {
	owner *Registry
	def   definition
	vec   *prometheus.HistogramVec
	bound prometheus.Observer
}

func (h *histogram) With(values ...string) core.Histogram {
	if !valid(h.def, values) {
		h.owner.invalid.Inc()
		return core.NoopMetrics{}.Histogram("")
	}
	return &histogram{
		owner: h.owner,
		def:   h.def,
		vec:   h.vec,
		bound: h.vec.WithLabelValues(values...),
	}
}

func (h *histogram) Observe(value float64) {
	if !finite(value) || value < 0 {
		h.owner.invalid.Inc()
		return
	}
	if h.bound != nil {
		h.bound.Observe(value)
		return
	}
	if len(h.def.labels) == 0 {
		h.vec.WithLabelValues().Observe(value)
		return
	}
	h.owner.invalid.Inc()
}

type gauge struct {
	owner *Registry
	def   definition
	vec   *prometheus.GaugeVec
	bound prometheus.Gauge
}

func (g *gauge) With(values ...string) core.Gauge {
	if !valid(g.def, values) {
		g.owner.invalid.Inc()
		return core.NoopMetrics{}.Gauge("")
	}
	return &gauge{
		owner: g.owner,
		def:   g.def,
		vec:   g.vec,
		bound: g.vec.WithLabelValues(values...),
	}
}

func (g *gauge) Set(value float64) { g.update(value, false) }
func (g *gauge) Add(value float64) { g.update(value, true) }

func (g *gauge) update(value float64, add bool) {
	if !finite(value) {
		g.owner.invalid.Inc()
		return
	}
	bound := g.bound
	if bound == nil && len(g.def.labels) == 0 {
		bound = g.vec.WithLabelValues()
	}
	if bound == nil {
		g.owner.invalid.Inc()
		return
	}
	if add {
		bound.Add(value)
	} else {
		bound.Set(value)
	}
}
