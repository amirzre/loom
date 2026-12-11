package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
)

type testAuth struct{}

func (testAuth) Authenticate(_ context.Context, token string) error {
	if token != "test-token" {
		return errors.New("private-value")
	}
	return nil
}

type busyAuth struct{}

func (busyAuth) Authenticate(context.Context, string) error { return ErrBusy }

func testHandler(t *testing.T, monitor *core.QueryMonitor, auth Authenticator) http.Handler {
	t.Helper()

	handler, err := New(Config{
		Version: "test",
		Monitor: monitor,
		Auth:    auth,
	}, logging.New(logging.Config{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func serve(t *testing.T, handler http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequest(method, path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestStatusPoolsAndHealth(t *testing.T) {
	handler := testHandler(t, nil, testAuth{})

	health := serve(t, handler, http.MethodGet, "/healthz", "")
	if health.Code != http.StatusOK || !strings.Contains(health.Body.String(), `"status":"ok"`) {
		t.Fatalf("health: %d %s", health.Code, health.Body.String())
	}

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/status", `"version":"test"`},
		{"/api/v1/status", `"pooling_enabled":false`},
		{"/api/v1/pools", `[]`},
	} {
		recorder := serve(t, handler, http.MethodGet, tc.path, "test-token")
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), tc.want) {
			t.Fatalf("%s: %d %s", tc.path, recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache-control: %q", got)
		}
	}
}

func TestAuthenticationFailuresAreGeneric(t *testing.T) {
	handler := testHandler(t, nil, testAuth{})

	for _, token := range []string{"", "wrong"} {
		recorder := serve(t, handler, http.MethodGet, "/api/v1/status", token)
		if recorder.Code != http.StatusUnauthorized ||
			!strings.Contains(recorder.Body.String(), "unauthorized") ||
			strings.Contains(recorder.Body.String(), "private-value") {
			t.Fatalf("token %q: %d %s", token, recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("WWW-Authenticate"); got != "Bearer" {
			t.Fatalf("challenge: %q", got)
		}
	}

	for _, authorization := range []string{
		"Basic test-token",
		"Bearer",
		"Bearer  test-token",
		"Bearer test token",
		"Bearer " + strings.Repeat("x", 73),
	} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
		request.Header.Set("Authorization", authorization)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%q: %d", authorization, recorder.Code)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	request.Header.Add("Authorization", "Bearer test-token")
	request.Header.Add("Authorization", "Bearer test-token")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate headers: %d", recorder.Code)
	}

	valid := serve(t, handler, http.MethodGet, "/api/v1/status", "test-token")
	if valid.Code != http.StatusOK {
		t.Fatalf("valid token: %d", valid.Code)
	}

	nilAuth := testHandler(t, nil, nil)
	nilResult := serve(t, nilAuth, http.MethodGet, "/api/v1/status", "test-token")
	if nilResult.Code != http.StatusUnauthorized {
		t.Fatalf("nil auth: %d", nilResult.Code)
	}

	busy := testHandler(t, nil, busyAuth{})
	busyResult := serve(t, busy, http.MethodGet, "/api/v1/status", "test-token")
	if busyResult.Code != http.StatusTooManyRequests {
		t.Fatalf("busy auth: %d", busyResult.Code)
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

	handler := testHandler(t, monitor, testAuth{})

	recent := serve(t, handler, http.MethodGet, "/api/v1/queries/recent?limit=2", "test-token")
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

	slow := serve(t, handler, http.MethodGet, "/api/v1/queries/slow", "test-token")
	var slowRows []queryDTO
	if err := json.Unmarshal(slow.Body.Bytes(), &slowRows); err != nil {
		t.Fatal(err)
	}
	if slow.Code != http.StatusOK || len(slowRows) != 1 || !slowRows[0].Slow {
		t.Fatalf("slow: %d %+v", slow.Code, slowRows)
	}

	anomalous := serve(t, handler, http.MethodGet, "/api/v1/queries/anomalous", "test-token")
	var anomalousRows []queryDTO
	if err := json.Unmarshal(anomalous.Body.Bytes(), &anomalousRows); err != nil {
		t.Fatal(err)
	}
	if anomalous.Code != http.StatusOK || len(anomalousRows) != 1 || !anomalousRows[0].Anomalous {
		t.Fatalf("anomalous: %d %+v", anomalous.Code, anomalousRows)
	}
}

func TestMalformedQueryParameters(t *testing.T) {
	handler := testHandler(t, nil, testAuth{})

	for _, path := range []string{
		"/api/v1/queries/recent?limit=bad",
		"/api/v1/queries/recent?limit=0",
		"/api/v1/queries/recent?limit=1001",
		"/api/v1/queries/recent?limit=1&limit=2",
		"/api/v1/queries/recent?token=oops",
	} {
		recorder := serve(t, handler, http.MethodGet, path, "test-token")
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "invalid") {
			t.Fatalf("%s: %d %s", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestUnknownRoutesAndMethods(t *testing.T) {
	handler := testHandler(t, nil, testAuth{})

	missing := serve(t, handler, http.MethodGet, "/missing", "test-token")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "not found") {
		t.Fatalf("missing: %d %s", missing.Code, missing.Body.String())
	}

	unknownUnauthenticated := serve(t, handler, http.MethodGet, "/missing", "")
	if unknownUnauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unknown unauthenticated: %d", unknownUnauthenticated.Code)
	}

	wrongMethod := serve(t, handler, http.MethodPost, "/api/v1/status", "test-token")
	if wrongMethod.Code != http.StatusMethodNotAllowed ||
		!strings.Contains(wrongMethod.Body.String(), "method not allowed") {
		t.Fatalf("method: %d %s", wrongMethod.Code, wrongMethod.Body.String())
	}

	wrongMethodUnauthenticated := serve(t, handler, http.MethodPost, "/api/v1/status", "")
	if wrongMethodUnauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("method unauthenticated: %d", wrongMethodUnauthenticated.Code)
	}
}
