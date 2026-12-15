package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
)

func TestOverviewRequiresAuthAndReturnsSafeAggregates(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{CaptureParameters: true})
	if err != nil {
		t.Fatal(err)
	}
	monitor.Observe(core.QueryRecord{
		BackendDuration: 2 * time.Second,
		Parameters:      core.QueryParameters{{Value: "private-overview-value"}},
	})

	handler, err := New(
		Config{Monitor: monitor, Auth: testAuth{}, Version: "test"},
		logging.New(logging.Config{Level: "error"}),
	)
	if err != nil {
		t.Fatal(err)
	}

	for _, token := range []string{"", "test-token"} {
		recorder := serve(t, handler, http.MethodGet, "/api/v1/overview", token)
		if token == "" {
			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated overview: %d", recorder.Code)
			}
			continue
		}

		var data overviewDTO
		if err := json.Unmarshal(recorder.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusOK ||
			data.Total != 1 ||
			data.Slow != 1 ||
			data.P95MS != 2000 ||
			data.Instance == "" ||
			data.Pools == nil {
			t.Fatalf("incorrect overview: %s", recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "private-overview-value") {
			t.Fatal("parameters leaked in aggregate")
		}
	}
}

func TestOnlyKnownApplicationPathsArePublic(t *testing.T) {
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("application asset"))
	})

	handler, err := New(
		Config{Dashboard: static},
		logging.New(logging.Config{Level: "error"}),
	)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/", http.StatusOK},
		{"HEAD", "/", http.StatusOK},
		{"GET", "/assets/app.js", http.StatusOK},
		{"GET", "/favicon.svg", http.StatusOK},
		{"GET", "/api/v1/status", http.StatusUnauthorized},
		{"GET", "/api/v1/overview", http.StatusUnauthorized},
		{"GET", "/missing", http.StatusUnauthorized},
		{"POST", "/", http.StatusUnauthorized},
		{"GET", "/%61pi/v1/status", http.StatusUnauthorized},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
		if recorder.Code != tc.status {
			t.Errorf("%s %s=%d want %d", tc.method, tc.path, recorder.Code, tc.status)
		}
	}
}

func TestPublicAssetStatusIsInstrumented(t *testing.T) {
	logger := logging.New(logging.Config{Level: "error"})
	registry := metrics.New(logger)
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})

	handler, err := New(Config{Dashboard: static, Metrics: registry}, logger)
	if err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/assets/missing.js", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatal(recorder.Code)
	}

	scrape := httptest.NewRecorder()
	registry.Handler().ServeHTTP(scrape, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(
		scrape.Body.String(),
		`loom_admin_requests_total{method="GET",route="other",status="4xx"} 1`,
	) {
		t.Fatal("public asset error status not observed")
	}
}
