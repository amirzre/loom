package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/logging"
)

func TestConfiguredTargetVocabulary(t *testing.T) {
	logger := logging.New(logging.Config{Level: "error"})

	registry, err := NewWithTargets(logger, []string{"main", "read1"})
	if err != nil {
		t.Fatal(err)
	}

	registry.Counter("loom_router_decisions_total").With("read1").Add(1)
	registry.Gauge("loom_pool_connections").With("main", "idle").Set(2)

	recorder := httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	body := recorder.Body.String()

	for _, want := range []string{
		`loom_router_decisions_total{target="read1"} 1`,
		`loom_pool_connections{pool="main",state="idle"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}

	// Labels outside the configured vocabulary must be rejected, not created.
	registry.Counter("loom_router_decisions_total").With("other").Add(1)
	if strings.Contains(scrape(registry), `target="other"`) {
		t.Fatal("unknown target label was admitted")
	}

	for _, invalid := range [][]string{
		nil,
		{"invalid-name"},
		{"main", "main"},
	} {
		if _, err := NewWithTargets(logger, invalid); err == nil {
			t.Errorf("invalid vocabulary %v accepted", invalid)
		}
	}
}
