package metrics

import (
	"math"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/amirzre/loom/internal/logging"
)

func registry(t *testing.T) *Registry {
	t.Helper()
	return New(logging.New(logging.Config{Level: "error"}))
}

func scrape(r *Registry) string {
	recorder := httptest.NewRecorder()
	r.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	return recorder.Body.String()
}

func TestRegistryRuntimeAndIsolatedInstances(t *testing.T) {
	first, second := registry(t), registry(t)
	first.Counter("loom_query_total").With("unknown", "success").Add(2)
	first.Histogram("loom_query_backend_duration_seconds").With("unknown").Observe(0.25)
	first.Gauge("loom_client_connections_active").Add(1)

	body := scrape(first)
	for _, want := range []string{
		"go_goroutines ",
		"process_open_fds ",
		"process_start_time_seconds ",
		`loom_query_total{outcome="success",type="unknown"} 2`,
		`loom_query_backend_duration_seconds_count{type="unknown"} 1`,
		"loom_client_connections_active 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}

	if strings.Contains(scrape(second), "loom_query_total{") {
		t.Fatal("registries share state")
	}
}

func TestRegistryRejectsUnboundedLabelsAndInvalidValues(t *testing.T) {
	r := registry(t)

	r.Counter("SELECT secret").Add(1)
	r.Counter("loom_query_total").With("SELECT secret", "success").Add(1)
	r.Counter("loom_query_total").With("unknown", "secret").Add(1)
	r.Counter("loom_query_total").With("unknown").Add(1)
	r.Counter("loom_query_total").With("unknown", "success").Add(-1)
	r.Histogram("loom_query_backend_duration_seconds").With("SELECT secret").Observe(1)
	r.Histogram("loom_client_connection_duration_seconds").Observe(math.Inf(1))
	r.Gauge("loom_client_connections_active").Set(math.NaN())
	r.Gauge("loom_pool_connections").With("SELECT secret", "idle").Set(2)
	r.Gauge("unknown secret").Set(1)
	r.Histogram("unknown secret").Observe(1)

	body := scrape(r)
	if strings.Contains(body, "secret") {
		t.Fatal("untrusted labels or names exported")
	}
	if !strings.Contains(body, "loom_instrumentation_errors_total 11") {
		t.Fatal(body)
	}
}

func TestRegistryConcurrentObservations(t *testing.T) {
	r := registry(t)
	count := r.Counter("loom_query_total").With("unknown", "success")
	histogram := r.Histogram("loom_query_backend_duration_seconds").With("unknown")
	gauge := r.Gauge("loom_client_connections_active")

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				gauge.Add(1)
				count.Add(1)
				histogram.Observe(0.001)
				gauge.Add(-1)
			}
		}()
	}
	wg.Wait()

	body := scrape(r)
	if !strings.Contains(body, `loom_query_total{outcome="success",type="unknown"} 800`) ||
		!strings.Contains(body, "loom_client_connections_active 0") {
		t.Fatal(body)
	}
	if !strings.Contains(body, `loom_query_backend_duration_seconds_count{type="unknown"} 800`) {
		t.Fatal("lost histogram observations")
	}
}
