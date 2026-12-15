package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func streamFixture(t *testing.T) (*core.QueryMonitor, *Handler, *httptest.Server, *metrics.Registry) {
	t.Helper()

	log := logging.New(logging.Config{Level: "error"})
	registry := metrics.New(log)
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		CaptureParameters: true,
		HistorySize:       8,
	})
	if err != nil {
		t.Fatal(err)
	}

	handler, err := New(Config{Monitor: monitor, Auth: testAuth{}, Metrics: registry}, log)
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := handler.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		server.Close()
	})
	return monitor, handler, server, registry
}

func dialStream(t *testing.T, server *httptest.Server, path string, protocolAuth bool) *websocket.Conn {
	t.Helper()

	options := &websocket.DialOptions{
		Subprotocols: []string{queryStreamProtocol},
		HTTPHeader:   http.Header{},
	}
	if protocolAuth {
		options.Subprotocols = append(
			options.Subprotocols,
			"loom.bearer."+base64.RawURLEncoding.EncodeToString([]byte("test-token")),
		)
	} else {
		options.HTTPHeader.Set("Authorization", "Bearer test-token")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+path, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readFrame(t *testing.T, conn *websocket.Conn) queryFrame {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var frame queryFrame
	if err := wsjson.Read(ctx, conn, &frame); err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestQueryStreamAuthenticatesStreamsAndResumesWithoutParameters(t *testing.T) {
	monitor, _, server, registry := streamFixture(t)
	conn := dialStream(t, server, queryStreamPath, true)
	if conn.Subprotocol() != queryStreamProtocol {
		t.Fatal("credential was selected or protocol missing")
	}

	first := readFrame(t, conn)
	if !first.Reset || first.Cursor != "0" || len(first.Queries) != 0 {
		t.Fatalf("initial frame: %+v", first)
	}

	monitor.Observe(core.QueryRecord{
		Fingerprints:    core.FingerprintSQL("SELECT 'secret-literal'"),
		BackendDuration: 2 * time.Second,
		Parameters:      core.QueryParameters{{Value: "private-stream-sentinel"}},
	})

	frame := readFrame(t, conn)
	if frame.Cursor != "1" ||
		len(frame.Queries) != 1 ||
		!frame.Queries[0].Slow ||
		frame.Queries[0].BackendMS != 2000 ||
		frame.Queries[0].Sequence != "1" ||
		len(frame.Queries[0].Parameters) != 0 {
		t.Fatalf("stream data: %+v", frame)
	}

	payload, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "private-stream-sentinel") ||
		strings.Contains(string(payload), "secret-literal") {
		t.Fatal("stream leaked sensitive values")
	}

	_ = conn.CloseNow()
	resumed := dialStream(
		t,
		server,
		queryStreamPath+"?after=1&instance="+frame.Instance,
		false,
	)
	replay := readFrame(t, resumed)
	if replay.Reset || len(replay.Queries) != 0 || replay.Cursor != "1" {
		t.Fatal("resume duplicated rows")
	}

	for range 12 {
		monitor.Observe(core.QueryRecord{})
	}
	missed := readFrame(t, resumed)
	if missed.Dropped != 4 || missed.Cursor != "13" || len(missed.Queries) != 8 {
		t.Fatalf("overwrite not reported: %+v", missed)
	}

	recorder := httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(recorder.Body.String(), "loom_dashboard_stream_dropped_total 4") ||
		!strings.Contains(recorder.Body.String(), "loom_instrumentation_errors_total 0") {
		t.Fatal(recorder.Body.String())
	}
}

func TestQueryStreamRejectsBadAuthOriginsAndParameters(t *testing.T) {
	_, _, server, _ := streamFixture(t)
	for _, tc := range []struct {
		path, token, origin string
		status              int
	}{
		{queryStreamPath, "", "", http.StatusUnauthorized},
		{queryStreamPath + "?token=test-token", "", "", http.StatusUnauthorized},
		{queryStreamPath, "wrong", "", http.StatusUnauthorized},
		{queryStreamPath, "test-token", "https://evil.example", http.StatusForbidden},
		{queryStreamPath + "?after=bad", "test-token", "", http.StatusBadRequest},
		{queryStreamPath + "?after=1&after=2", "test-token", "", http.StatusBadRequest},
		{queryStreamPath + "?token=private", "test-token", "", http.StatusBadRequest},
	} {
		req, err := http.NewRequestWithContext(
			context.Background(),
			http.MethodGet,
			server.URL+tc.path,
			nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}

		response, err := (&http.Client{Timeout: time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("%s: %d want %d", tc.path, response.StatusCode, tc.status)
		}
	}

	invalidHeaders := []string{
		queryStreamProtocol,
		queryStreamProtocol + ", loom.bearer.!!!",
		queryStreamProtocol + ", loom.bearer." + strings.Repeat("a", 97),
		queryStreamProtocol + ", loom.bearer.dGVzdC10b2tlbg, extra",
	}
	for _, header := range invalidHeaders {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Sec-WebSocket-Protocol", header)
		if _, ok := streamBearer(r); ok {
			t.Fatal("invalid subprotocol authentication accepted")
		}
	}
}

func TestQueryStreamShutdownJoinsHandlersAndPreventsNewStreams(t *testing.T) {
	_, handler, server, registry := streamFixture(t)
	conn := dialStream(t, server, queryStreamPath, true)
	readFrame(t, conn)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := handler.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := handler.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("shutdown left websocket open")
	}

	req := httptest.NewRequest(http.MethodGet, queryStreamPath, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatal("closed handler accepted stream", recorder.Code)
	}

	recorder = httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(recorder.Body.String(), "loom_dashboard_stream_clients 0") {
		t.Fatal("stream handler not joined")
	}
}

func TestQueryStreamCapacityAndDeadlineCanBeJoinedAgain(t *testing.T) {
	_, handler, _, _ := streamFixture(t)
	for range maxStreamClients {
		if !handler.streams.acquire() {
			t.Fatal("early capacity rejection")
		}
	}
	if handler.streams.acquire() {
		t.Fatal("unbounded stream admission")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := handler.Shutdown(ctx); err == nil {
		t.Fatal("shutdown with active leases did not respect deadline")
	}
	for range maxStreamClients {
		handler.streams.release()
	}
	if err := handler.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if handler.streams.acquire() {
		t.Fatal("closed owner admitted stream")
	}
}

type cleanupMetrics struct {
	core.Metrics
	entered chan struct{}
	release <-chan struct{}
}

func (m cleanupMetrics) Counter(name string) core.Counter {
	if name == "loom_admin_requests_total" {
		return cleanupCounter{Counter: m.Metrics.Counter(name), owner: m}
	}
	return m.Metrics.Counter(name)
}

type cleanupCounter struct {
	core.Counter
	owner   cleanupMetrics
	upgrade bool
}

func (c cleanupCounter) With(labels ...string) core.Counter {
	c.Counter = c.Counter.With(labels...)
	c.upgrade = len(labels) == 3 && labels[2] == "1xx"
	return c
}

func (c cleanupCounter) Add(value float64) {
	if c.upgrade {
		close(c.owner.entered)
		<-c.owner.release
	}
	c.Counter.Add(value)
}

func TestQueryStreamShutdownJoinsRequestCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	release := make(chan struct{})
	entered := make(chan struct{})
	cfg := Config{
		Auth: testAuth{},
		Metrics: cleanupMetrics{
			Metrics: core.NoopMetrics{},
			entered: entered,
			release: release,
		},
	}

	handler, err := New(cfg, logging.New(logging.Config{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)

	var done chan struct{}
	var shutdownErr error
	defer server.Close()
	defer func() {
		close(release)
		cleanupCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := handler.Shutdown(cleanupCtx); err != nil {
			t.Error(err)
		}
		if done != nil {
			select {
			case <-done:
				if shutdownErr != nil {
					t.Error(shutdownErr)
				}
			case <-cleanupCtx.Done():
				t.Error("shutdown caller did not exit")
			}
		}
	}()

	conn := dialStream(t, server, queryStreamPath, true)
	readFrame(t, conn)
	done = make(chan struct{})
	go func() { shutdownErr = handler.Shutdown(ctx); close(done) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("request cleanup was not reached")
	}
	select {
	case <-done:
		t.Fatalf("shutdown returned before request cleanup: %v", shutdownErr)
	case <-time.After(20 * time.Millisecond):
	}
}
