//go:build integration

package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/amirzre/loom/internal/webhook"
	"github.com/jackc/pgx/v5"
)

// startMonitoredProxy starts a pooled proxy whose query monitor publishes to
// the configured event bus.
func startMonitoredProxy(t *testing.T, monitor *core.QueryMonitor) string {
	t.Helper()

	dsn := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN to the Compose PostgreSQL URL")
	}

	parsed, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid integration database configuration")
	}

	logger := logging.New(logging.Config{Level: "error"})
	address := net.JoinHostPort(parsed.Host, fmt.Sprint(parsed.Port))

	pool := core.NewPool(
		postgres.NewDialer(dsn, address, 0),
		core.PoolConfig{MaxSize: 1, MaxWait: 5 * time.Second},
		logger,
	)
	t.Cleanup(func() { _ = pool.Close() })

	adapter := postgres.NewAdapter(postgres.AdapterConfig{
		Pool:                        pool,
		AllowUnauthenticatedClients: true,
		User:                        parsed.User,
		Database:                    parsed.Database,
		DialTimeout:                 5 * time.Second,
	}, logger)

	server := core.NewServer(core.ServerConfig{
		Adapter:      adapter,
		QueryMonitor: monitor,
	}, logger)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()

	t.Cleanup(func() {
		cancel()
		shutdownCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = server.Shutdown(shutdownCtx)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	proxy := url.URL{
		Scheme: "postgres",
		Host:   listener.Addr().String(),
		User:   url.User(parsed.User),
		Path:   "/" + parsed.Database,
	}
	query := proxy.Query()
	query.Set("sslmode", "disable")
	proxy.RawQuery = query.Encode()

	return proxy.String()
}

func TestRealPostgresSlowQuerySignedWebhook(t *testing.T) {
	key := strings.Repeat("integration-key-", 3)

	type delivery struct {
		body                 []byte
		timestamp, signature string
	}
	received := make(chan delivery, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		received <- delivery{
			body:      body,
			timestamp: r.Header.Get("X-Loom-Timestamp"),
			signature: r.Header.Get("X-Loom-Signature"),
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()

	bus := core.NewEventBus(nil)
	cfg := webhook.DefaultConfig()
	cfg.Endpoints = []webhook.Endpoint{{
		URL:                    receiver.URL,
		Secret:                 logging.Secret(key),
		Events:                 []core.EventType{core.SlowQuery},
		AllowInsecureLocalHTTP: true,
	}}
	dispatcher, err := webhook.Start(
		context.Background(), bus, cfg, nil, logging.New(logging.Config{Level: "error"}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := dispatcher.Close(ctx); err != nil {
			t.Error(err)
		}
	}()

	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		Events:            bus,
		SlowThreshold:     40 * time.Millisecond,
		CaptureParameters: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	proxy := startMonitoredProxy(t, monitor)
	conn := client(t, proxy)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var private string
	before := time.Now()
	if err := conn.QueryRow(
		ctx, "SELECT $1::text FROM pg_sleep(0.08)", pgx.QueryExecModeExec, "private-webhook-sentinel",
	).Scan(&private); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-received:
		if time.Since(before) > time.Second {
			t.Fatal("local event delivery exceeded one second")
		}

		mac := hmac.New(sha256.New, []byte(key))
		_, _ = mac.Write([]byte(got.timestamp + "."))
		_, _ = mac.Write(got.body)
		if !hmac.Equal(
			[]byte(got.signature),
			[]byte("sha256="+hex.EncodeToString(mac.Sum(nil))),
		) {
			t.Fatal("invalid HMAC")
		}

		var event core.Event
		if err := json.Unmarshal(got.body, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type != core.SlowQuery || !event.Slow ||
			event.BackendDuration < 40*time.Millisecond || event.Fingerprint == "" {
			t.Fatalf("wrong classification: %+v", event)
		}

		for _, secret := range []string{key, "private-webhook-sentinel", "SELECT", "parameters", "password"} {
			if strings.Contains(string(got.body), secret) {
				t.Fatal("payload contains sensitive query data")
			}
		}
	case <-time.After(time.Second):
		t.Fatal("no webhook within one second")
	}
}
