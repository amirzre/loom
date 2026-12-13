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
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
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
// returns the plain postgres URL clients should dial.
func startTLSProxy(t *testing.T, serverTLS *tls.Config, upstream string, pooled bool) string {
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
		pool := core.NewPool(
			postgres.NewDialer(upstream, cfg.BackendAddr, 0),
			core.PoolConfig{MaxSize: 2, MaxWait: time.Second},
			logger,
		)
		t.Cleanup(func() { _ = pool.Close() })

		cfg.Pool = pool
		cfg.User = parsed.User
		cfg.Database = parsed.Database
		cfg.AllowUnauthenticatedClients = true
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
			dsn := startTLSProxy(t, cfg, upstream, pooled)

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
