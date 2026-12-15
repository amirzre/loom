//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/api"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
)

type streamTestAuth struct{}

func (streamTestAuth) Authenticate(_ context.Context, token string) error {
	if token != "test-token" {
		return errors.New("unauthorized")
	}
	return nil
}

func TestDashboardStreamRealParameterizedPostgresQuery(t *testing.T) {
	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		CaptureParameters: true,
		SlowThreshold:     30 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxy := startMonitoredProxy(t, monitor)

	handler, err := api.New(
		api.Config{Monitor: monitor, Auth: streamTestAuth{}},
		logging.New(logging.Config{Level: "error"}),
	)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := handler.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		server.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stream, _, err := websocket.Dial(
		ctx,
		"ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/ws/queries",
		&websocket.DialOptions{
			HTTPHeader:   http.Header{"Authorization": []string{"Bearer test-token"}},
			Subprotocols: []string{"loom.queries.v1"},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.CloseNow() }()
	if _, _, err := stream.Read(ctx); err != nil {
		t.Fatal(err)
	}

	conn := client(t, proxy)
	if _, err := conn.Exec(
		ctx,
		"SELECT $1::text FROM pg_sleep(0.06)",
		pgx.QueryExecModeExec,
		"private-dashboard-stream-value",
	); err != nil {
		t.Fatal(err)
	}

	_, payload, err := stream.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var frame struct {
		Queries []struct {
			Sequence string  `json:"sequence"`
			Slow     bool    `json:"slow"`
			Backend  float64 `json:"backend_ms"`
			Queue    float64 `json:"queue_ms"`
			Client   float64 `json:"client_ms"`
		}
	}
	if err := json.Unmarshal(payload, &frame); err != nil {
		t.Fatal(err)
	}
	if len(frame.Queries) != 1 ||
		frame.Queries[0].Sequence != "1" ||
		!frame.Queries[0].Slow ||
		frame.Queries[0].Backend < 30 ||
		frame.Queries[0].Client <= 0 {
		t.Fatalf("missing stream timing/classification: %s", payload)
	}
	if strings.Contains(string(payload), "private-dashboard-stream-value") ||
		strings.Contains(string(payload), "parameters") {
		t.Fatal("stream exposed captured parameters")
	}
}
