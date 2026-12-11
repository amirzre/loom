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
)

func testHandler(t *testing.T, monitor *core.QueryMonitor) http.Handler {
	t.Helper()

	handler, err := New(Config{
		Version: "test",
		Monitor: monitor,
	}, logging.New(logging.Config{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func serve(t *testing.T, handler http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequest(method, path, nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestStatusPoolsAndHealth(t *testing.T) {
	handler := testHandler(t, nil)

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/healthz", `"status":"ok"`},
		{"/api/v1/status", `"version":"test"`},
		{"/api/v1/status", `"pooling_enabled":false`},
		{"/api/v1/pools", `[]`},
	} {
		recorder := serve(t, handler, http.MethodGet, tc.path)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), tc.want) {
			t.Fatalf("%s: %d %s", tc.path, recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache-control: %q", got)
		}
	}
}

func TestQueryHistoryEndpoints(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{})
	if err != nil {
		t.Fatal(err)
	}

	monitor.Observe(core.QueryRecord{
		Fingerprints:    core.FingerprintSQL("SELECT 1"),
		Backend:         "primary",
		BackendDuration: time.Millisecond,
		SessionID:       "session",
	})
	monitor.Observe(core.QueryRecord{
		Fingerprints:    core.FingerprintSQL("SELECT 2"),
		Backend:         "primary",
		BackendDuration: 2 * time.Second,
	})

	warmed := core.QueryRecord{
		Fingerprints:    core.FingerprintSQL("SELECT 3"),
		Backend:         "primary",
		BackendDuration: time.Millisecond,
	}
	for range 20 {
		monitor.Observe(warmed)
	}
	warmed.BackendDuration = 10 * time.Millisecond
	monitor.Observe(warmed)

	handler := testHandler(t, monitor)

	recent := serve(t, handler, http.MethodGet, "/api/v1/queries/recent?limit=2")
	if recent.Code != http.StatusOK {
		t.Fatalf("recent: %d %s", recent.Code, recent.Body.String())
	}
	var rows []queryDTO
	if err := json.Unmarshal(recent.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Fingerprint.Text != "SELECT ?" {
		t.Fatalf("recent rows: %+v", rows)
	}

	slow := serve(t, handler, http.MethodGet, "/api/v1/queries/slow")
	var slowRows []queryDTO
	if err := json.Unmarshal(slow.Body.Bytes(), &slowRows); err != nil {
		t.Fatal(err)
	}
	if slow.Code != http.StatusOK || len(slowRows) != 1 || !slowRows[0].Slow {
		t.Fatalf("slow: %d %+v", slow.Code, slowRows)
	}

	anomalous := serve(t, handler, http.MethodGet, "/api/v1/queries/anomalous")
	var anomalousRows []queryDTO
	if err := json.Unmarshal(anomalous.Body.Bytes(), &anomalousRows); err != nil {
		t.Fatal(err)
	}
	if anomalous.Code != http.StatusOK || len(anomalousRows) != 1 || !anomalousRows[0].Anomalous {
		t.Fatalf("anomalous: %d %+v", anomalous.Code, anomalousRows)
	}
}

func TestMalformedQueryParameters(t *testing.T) {
	handler := testHandler(t, nil)

	for _, path := range []string{
		"/api/v1/queries/recent?limit=bad",
		"/api/v1/queries/recent?limit=0",
		"/api/v1/queries/recent?limit=1001",
		"/api/v1/queries/recent?limit=1&limit=2",
		"/api/v1/queries/recent?token=oops",
	} {
		recorder := serve(t, handler, http.MethodGet, path)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "invalid") {
			t.Fatalf("%s: %d %s", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestUnknownRoutesAndMethods(t *testing.T) {
	handler := testHandler(t, nil)

	missing := serve(t, handler, http.MethodGet, "/missing")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "not found") {
		t.Fatalf("missing: %d %s", missing.Code, missing.Body.String())
	}

	wrongMethod := serve(t, handler, http.MethodPost, "/api/v1/status")
	if wrongMethod.Code != http.StatusMethodNotAllowed ||
		!strings.Contains(wrongMethod.Body.String(), "method not allowed") {
		t.Fatalf("method: %d %s", wrongMethod.Code, wrongMethod.Body.String())
	}
}
