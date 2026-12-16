//go:build integration

package integration

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// tlsFixture writes a self-signed localhost certificate and returns settings
// plus the certificate path for the client's root pool.
func tlsFixture(t *testing.T) (*tls.Config, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")

	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := postgres.LoadServerTLS(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, certPath
}

// startTLSProxy serves the adapter with client TLS over a loopback listener and
// returns the plain postgres URL clients should dial. configure may adjust the
// adapter (for example, to attach backend TLS settings).
func startTLSProxy(
	t *testing.T,
	serverTLS *tls.Config,
	upstream string,
	pooled bool,
	configure func(*postgres.AdapterConfig),
) string {
	t.Helper()

	parsed, err := pgx.ParseConfig(upstream)
	if err != nil {
		t.Fatal("invalid integration database configuration")
	}

	logger := logging.New(logging.Config{Level: "error"})
	cfg := postgres.AdapterConfig{
		ClientTLS:   serverTLS,
		BackendAddr: net.JoinHostPort(parsed.Host, fmt.Sprint(parsed.Port)),
	}

	if pooled {
		dialer, tlsErr := postgres.NewDialerWithOptions(
			upstream, cfg.BackendAddr, 0,
			postgres.DialerOptions{Metrics: core.NoopMetrics{}, Logger: logger},
		)
		if tlsErr != nil {
			t.Fatal(tlsErr)
		}

		pool := core.NewPool(
			dialer,
			core.PoolConfig{MaxSize: 2, MaxWait: time.Second},
			logger,
		)
		t.Cleanup(func() { _ = pool.Close() })

		cfg.Pool = pool
		cfg.User = parsed.User
		cfg.Database = parsed.Database
		cfg.AllowUnauthenticatedClients = true
	}

	if configure != nil {
		configure(&cfg)
	}

	server := core.NewServer(core.ServerConfig{
		Adapter: postgres.NewAdapter(cfg, logger),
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
		shutdownCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = server.Shutdown(shutdownCtx)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	u := url.URL{
		Scheme: "postgres",
		Host:   listener.Addr().String(),
		User:   url.UserPassword(parsed.User, parsed.Password),
		Path:   "/" + parsed.Database,
	}
	return u.String()
}

func TestClientTLSWithRealPostgres(t *testing.T) {
	upstream := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if upstream == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN to the Compose PostgreSQL URL")
	}

	for _, pooled := range []bool{false, true} {
		t.Run(fmt.Sprint("pooled=", pooled), func(t *testing.T) {
			cfg, cert := tlsFixture(t)
			dsn := startTLSProxy(t, cfg, upstream, pooled, nil)

			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			query := u.Query()
			query.Set("sslmode", "verify-full")
			query.Set("sslrootcert", cert)
			u.RawQuery = query.Encode()

			conn := client(t, u.String())

			var got int
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := conn.QueryRow(ctx, "SELECT 91").Scan(&got); err != nil || got != 91 {
				t.Fatal(got, err)
			}
		})
	}
}

func TestBackendTLSWithRealPostgres(t *testing.T) {
	upstream := os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
	if upstream == "" {
		t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN to a TLS-enabled PostgreSQL URL")
	}

	for _, pooled := range []bool{false, true} {
		t.Run(fmt.Sprint("pooled=", pooled), func(t *testing.T) {
			cfg, cert := tlsFixture(t)
			dsn := startTLSProxy(t, cfg, upstream, pooled, func(a *postgres.AdapterConfig) {
				if pooled {
					return
				}
				settings, err := postgres.LoadBackendTLS(upstream)
				if err != nil {
					t.Fatal(err)
				}
				a.BackendTLS = settings
			})

			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			query := u.Query()
			query.Set("sslmode", "verify-full")
			query.Set("sslrootcert", cert)
			query.Set("channel_binding", "disable")
			u.RawQuery = query.Encode()

			conn := client(t, u.String())

			var encrypted bool
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := conn.QueryRow(ctx, "SELECT ssl FROM pg_stat_ssl WHERE pid=pg_backend_pid()").Scan(&encrypted); err != nil || !encrypted {
				t.Fatalf("backend not encrypted: %v %v", encrypted, err)
			}
		})
	}
}

func TestBackendTLSRejectsWrongTrustAndHostname(t *testing.T) {
	upstream := os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
	if upstream == "" {
		t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN to a TLS-enabled PostgreSQL URL")
	}

	_, wrongCA := tlsFixture(t)

	for _, kind := range []string{"CA", "hostname"} {
		t.Run(kind, func(t *testing.T) {
			u, err := url.Parse(upstream)
			if err != nil {
				t.Fatal(err)
			}
			query := u.Query()
			if kind == "CA" {
				query.Set("sslrootcert", wrongCA)
			} else {
				u.Host = net.JoinHostPort("127.0.0.2", u.Port())
			}
			u.RawQuery = query.Encode()

			parsed, err := pgx.ParseConfig(u.String())
			if err != nil {
				t.Fatal(err)
			}

			logger := logging.New(logging.Config{Level: "error"})
			registry := metrics.New(logger)

			dialer, tlsErr := postgres.NewDialerWithOptions(
				u.String(), net.JoinHostPort(parsed.Host, fmt.Sprint(parsed.Port)), 0,
				postgres.DialerOptions{Metrics: registry, Logger: logger},
			)
			if tlsErr != nil {
				t.Fatal(tlsErr)
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			backend, err := dialer.Dial(ctx)
			if backend != nil {
				_ = backend.Close()
			}
			if err == nil {
				t.Fatal("invalid TLS trust accepted")
			}
			if !errors.Is(err, postgres.ErrBackendTLS) {
				t.Fatalf("TLS cause lost: %v", err)
			}

			recorder := httptest.NewRecorder()
			registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
			if !strings.Contains(recorder.Body.String(), `loom_tls_handshake_failures_total{leg="backend"} 1`) {
				t.Fatalf("backend TLS metric missing:\n%s", recorder.Body.String())
			}
		})
	}
}

func TestDirectTLSRejectsUnsupportedSCRAMBinding(t *testing.T) {
	upstream := os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
	if upstream == "" {
		t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN to a TLS-enabled PostgreSQL URL")
	}

	cfg, cert := tlsFixture(t)
	dsn := startTLSProxy(t, cfg, upstream, false, func(a *postgres.AdapterConfig) {
		settings, err := postgres.LoadBackendTLS(upstream)
		if err != nil {
			t.Fatal(err)
		}
		a.BackendTLS = settings
	})

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("sslmode", "verify-full")
	query.Set("sslrootcert", cert)
	query.Set("channel_binding", "require")
	u.RawQuery = query.Encode()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, u.String())
	if conn != nil {
		_ = conn.Close(ctx)
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "0A000" {
		t.Fatalf("unsupported channel binding did not fail clearly: %v", err)
	}
}

func TestBackendTLSMaterialFrozenAtDialerConstruction(t *testing.T) {
	upstream := os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
	if upstream == "" {
		t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN to a TLS-enabled PostgreSQL URL")
	}

	u, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()

	ca, err := os.ReadFile(query.Get("sslrootcert")) //nolint:gosec // explicit test fixture CA path
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "startup-ca.pem")
	if err := os.WriteFile(path, ca, 0o600); err != nil { //nolint:gosec // test-owned temporary CA path
		t.Fatal(err)
	}

	query.Set("sslrootcert", path)
	u.RawQuery = query.Encode()

	dialer := postgres.NewDialer(u.String(), u.Host, 0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	backend, err := dialer.Dial(ctx)
	if err != nil {
		t.Fatalf("CA snapshot was reread after startup: %v", err)
	}
	defer backend.Close()

	if err := backend.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}
