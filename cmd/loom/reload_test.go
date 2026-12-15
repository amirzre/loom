package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
)

type reloadBackend struct {
	closed atomic.Bool
}

func (*reloadBackend) Exec(context.Context, string) error { return nil }
func (*reloadBackend) Reset(context.Context) error        { return nil }
func (*reloadBackend) Ping(context.Context) error         { return nil }
func (*reloadBackend) Addr() string                       { return "127.0.0.1:5432" }

func (b *reloadBackend) Close() error {
	b.closed.Store(true)
	return nil
}

type reloadDialer struct{}

func (reloadDialer) Dial(context.Context) (core.Backend, error) {
	return &reloadBackend{}, nil
}

type reloadFixture struct {
	path     string
	reloader *reloader
	pool     *core.Pool
	router   *core.Router
	registry *metrics.Registry
	level    *logging.Level
}

func writeReloadConfig(t *testing.T, path, level string, maxSize int, reject, eventual bool) {
	t.Helper()

	policy, readAfterWrite := "primary", "primary_until_disconnect"
	if reject {
		policy = "reject"
	}
	if eventual {
		readAfterWrite = "eventual"
	}

	//nolint:gosec // test fixture, not a real credential
	content := fmt.Sprintf(`listen: "127.0.0.1:5544"
backends:
  - {name: main, role: primary, dsn: "postgres://loom:loom@localhost:5432/loomdev"}
pool:
  enabled: true
  allow_unauthenticated_clients: true
  max_size: %d
routing:
  no_healthy_replicas: %s
  read_after_write: %s
log:
  level: %s
`, maxSize, policy, readAfterWrite, level)

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newReloadFixture(t *testing.T, level string, maxSize int) *reloadFixture {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	writeReloadConfig(t, path, level, maxSize, false, false)

	current, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	logger, logLevel := logging.NewWithLevel(logging.Config{Level: level})
	pool := core.NewPool(reloadDialer{}, core.PoolConfig{Name: "main", MaxSize: maxSize}, logger)
	t.Cleanup(func() { _ = pool.Close() })

	router, err := core.NewRouter(core.RouterConfig{Targets: []core.Target{
		{Name: "main", Role: core.Primary, Pool: pool},
	}})
	if err != nil {
		t.Fatal(err)
	}

	registry, err := metrics.NewWithTargets(logger, []string{"main"})
	if err != nil {
		t.Fatal(err)
	}

	return &reloadFixture{
		path: path,
		reloader: newReloader(
			path, logger, logLevel,
			map[string]*core.Pool{"main": pool},
			router, registry, current,
		),
		pool:     pool,
		router:   router,
		registry: registry,
		level:    logLevel,
	}
}

func (f *reloadFixture) metric(t *testing.T) string {
	t.Helper()

	recorder := httptest.NewRecorder()
	f.registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	return recorder.Body.String()
}

func TestReloadAppliesLiveValues(t *testing.T) {
	f := newReloadFixture(t, "info", 2)
	writeReloadConfig(t, f.path, "debug", 7, true, true)

	if err := f.reloader.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.level.Level() != slog.LevelDebug {
		t.Fatalf("log level = %v", f.level.Level())
	}
	if got := f.pool.Snapshot().MaxSize; got != 7 {
		t.Fatalf("pool max size = %d", got)
	}
	if !f.router.RejectsUnavailable() || !f.router.EventualReads() {
		t.Fatal("routing policy not applied")
	}
	if body := f.metric(t); !strings.Contains(body, `loom_config_reload_total{result="success"} 1`) {
		t.Fatalf("success metric missing:\n%s", body)
	}
}

func TestReloadRejectsRestartOnlyChangeAsAUnit(t *testing.T) {
	f := newReloadFixture(t, "info", 2)
	writeReloadConfig(t, f.path, "debug", 7, false, false)

	// Change a restart-only field and a reloadable one together.
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Replace(string(raw), `listen: "127.0.0.1:5544"`, `listen: "127.0.0.1:5545"`, 1)
	//nolint:gosec // test-owned temporary path
	if err := os.WriteFile(f.path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	err = f.reloader.Reload(context.Background())
	if err == nil || !strings.Contains(err.Error(), "listen") || !strings.Contains(err.Error(), "restart") {
		t.Fatalf("reload error = %v", err)
	}
	if strings.Contains(err.Error(), "loom:loom") {
		t.Fatal("reload error leaked a DSN")
	}
	if f.level.Level() != slog.LevelInfo || f.pool.Snapshot().MaxSize != 2 {
		t.Fatal("restart-only rejection partially applied reloadable fields")
	}
	if body := f.metric(t); !strings.Contains(body, `loom_config_reload_total{result="rejected"} 1`) {
		t.Fatalf("rejection metric missing:\n%s", body)
	}
}

func TestReloadRejectsMalformedFileWithoutChangingState(t *testing.T) {
	f := newReloadFixture(t, "info", 2)
	if err := os.WriteFile(f.path, []byte("listen: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := f.reloader.Reload(context.Background()); err == nil {
		t.Fatal("malformed config accepted")
	}
	if f.level.Level() != slog.LevelInfo || f.pool.Snapshot().MaxSize != 2 {
		t.Fatal("malformed reload changed running state")
	}
	if body := f.metric(t); !strings.Contains(body, `loom_config_reload_total{result="rejected"} 1`) {
		t.Fatalf("rejection metric missing:\n%s", body)
	}
}

func TestReloadShrinkRetiresOnlySurplusLeasesOnRelease(t *testing.T) {
	f := newReloadFixture(t, "info", 5)

	leases := make([]core.Backend, 3)
	for i := range leases {
		b, err := f.pool.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		leases[i] = b
	}

	writeReloadConfig(t, f.path, "info", 2, false, false)
	if err := f.reloader.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}

	if _, total := f.pool.Len(); total != 3 {
		t.Fatalf("reload interrupted checked-out leases: total=%d", total)
	}
	for _, b := range leases {
		if b.(*reloadBackend).closed.Load() {
			t.Fatal("checked-out connection force-closed by shrink")
		}
	}

	f.pool.Release(leases[0], nil)
	if idle, total := f.pool.Len(); idle != 0 || total != 2 {
		t.Fatalf("surplus lease not retired: idle=%d total=%d", idle, total)
	}
	if !leases[0].(*reloadBackend).closed.Load() {
		t.Fatal("surplus connection not closed after release")
	}

	f.pool.Release(leases[1], nil)
	if idle, total := f.pool.Len(); idle != 1 || total != 2 {
		t.Fatalf("retained lease state: idle=%d total=%d", idle, total)
	}
	if leases[1].(*reloadBackend).closed.Load() {
		t.Fatal("retained connection closed while under capacity")
	}

	f.pool.Release(leases[2], nil)
	if idle, total := f.pool.Len(); idle != 2 || total != 2 {
		t.Fatalf("final pool = %d idle/%d total, want 2/2", idle, total)
	}
}

// reviewCloseBackend fails Close so a shrink can be rolled back.
type reviewCloseBackend struct{ reloadBackend }

func (*reviewCloseBackend) Close() error { return fmt.Errorf("synthetic close failure") }

type reviewCloseDialer struct{}

func (reviewCloseDialer) Dial(context.Context) (core.Backend, error) {
	return &reviewCloseBackend{}, nil
}

func TestReviewRejectedShrinkRetainsOldLimit(t *testing.T) {
	f := newReloadFixture(t, "info", 2)

	logger := logging.New(logging.Config{Level: "error"})
	pool := core.NewPool(reviewCloseDialer{}, core.PoolConfig{Name: "main", MaxSize: 2}, logger)
	t.Cleanup(func() { _ = pool.Close() })

	f.reloader.pools["main"] = pool

	first, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pool.Release(first, nil)
	pool.Release(second, nil)

	writeReloadConfig(t, f.path, "info", 1, false, false)
	if err := f.reloader.Reload(context.Background()); err == nil {
		t.Fatal("expected close failure")
	}
	if got := pool.Snapshot().MaxSize; got != 2 {
		t.Fatalf("rejected reload changed live size: got %d, accepted config still %d",
			got, f.reloader.current.Pool.MaxSize)
	}
}

func TestReloadDiagnosticsDoNotContainExpandedValues(t *testing.T) {
	f := newReloadFixture(t, "info", 2)
	t.Setenv("REVIEW_SECRET", "synthetic_password_42")

	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), "level: info", "level: '${REVIEW_SECRET}'", 1))
	//nolint:gosec // test-owned temporary path
	if err := os.WriteFile(f.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	err = f.reloader.Reload(context.Background())
	if err == nil {
		t.Fatal("invalid log level accepted")
	}
	if strings.Contains(err.Error(), "synthetic_password_42") {
		t.Fatal("reload diagnostic includes an expanded secret")
	}
	if !strings.Contains(err.Error(), "log.level") {
		t.Fatal("diagnostic lost field context", err)
	}
}

func TestReloadClientTLSRequiresRestart(t *testing.T) {
	f := newReloadFixture(t, "info", 2)

	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\nclient_tls: {cert_file: cert.pem, key_file: key.pem}\n")...)
	//nolint:gosec // test-owned temporary path
	if err := os.WriteFile(f.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	err = f.reloader.Reload(context.Background())
	if err == nil || !strings.Contains(err.Error(), "restart") || !strings.Contains(err.Error(), "client_tls") {
		t.Fatalf("TLS change not explicitly restart-only: %v", err)
	}
}

func TestReloadCacheRequiresRestart(t *testing.T) {
	f := newReloadFixture(t, "info", 2)

	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // test-owned temporary path
	if err := os.WriteFile(f.path, append(raw, []byte("\ncache: {ttl: 2s}\n")...), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := f.reloader.Reload(context.Background()); err == nil || !strings.Contains(err.Error(), "cache") {
		t.Fatalf("cache change accepted: %v", err)
	}
}

func TestReloadPublishesAcceptedEventsAndRejectsWebhookChanges(t *testing.T) {
	f := newReloadFixture(t, "info", 2)

	bus := core.NewEventBus(nil)
	subscription, err := bus.Subscribe([]core.EventType{core.ConfigReloaded}, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	f.reloader.events = bus

	writeReloadConfig(t, f.path, "debug", 3, false, false)
	if err := f.reloader.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(subscription.Events()) != 1 {
		t.Fatal("accepted reload did not publish an event")
	}
	<-subscription.Events()

	file, err := os.OpenFile(f.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString("webhooks:\n  queue_size: 1\n")
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatal(writeErr, closeErr)
	}

	if err := f.reloader.Reload(context.Background()); err == nil || !strings.Contains(err.Error(), "webhooks") {
		t.Fatalf("restart-only change accepted: %v", err)
	}
	if len(subscription.Events()) != 0 {
		t.Fatal("rejected reload emitted a success event")
	}

	//nolint:gosec // test-owned temporary path
	if err := os.WriteFile(f.path, []byte("[broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.reloader.Reload(context.Background()); err == nil {
		t.Fatal("invalid YAML accepted")
	}
	if len(subscription.Events()) != 0 {
		t.Fatal("invalid reload emitted a success event")
	}
}
