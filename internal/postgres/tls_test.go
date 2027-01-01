package postgres

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/metrics"
	"github.com/jackc/pgx/v5/pgproto3"
)

// serverCert writes a self-signed localhost certificate and key to temp files.
func serverCert(t *testing.T, expiry time.Time) (certPath, keyPath string) {
	t.Helper()
	return serverCertWithUnknownUsage(t, expiry, nil)
}

func serverCertWithUnknownUsage(
	t *testing.T,
	expiry time.Time,
	unknown []asn1.ObjectIdentifier,
) (certPath, keyPath string) {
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
		NotAfter:     expiry,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if len(unknown) > 0 {
		template.ExtKeyUsage = nil
		template.UnknownExtKeyUsage = unknown
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	certPath = filepath.Join(dir, "server.pem")
	keyPath = filepath.Join(dir, "key.pem")

	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestServerTLSCertificateValidation(t *testing.T) {
	good, key := serverCert(t, time.Now().Add(time.Hour))

	cfg, err := LoadServerTLS(good, key)
	if err != nil || cfg.MinVersion < tls.VersionTLS12 {
		t.Fatal(cfg, err)
	}

	expired, expiredKey := serverCert(t, time.Now().Add(-time.Minute))
	if _, err := LoadServerTLS(expired, expiredKey); err == nil {
		t.Fatal("expired certificate accepted")
	}

	_, otherKey := serverCert(t, time.Now().Add(time.Hour))
	if _, err := LoadServerTLS(good, otherKey); err == nil {
		t.Fatal("mismatched certificate/key accepted")
	}

	if _, err := LoadServerTLS("missing", key); err == nil {
		t.Fatal("missing certificate accepted")
	}
}

func TestServerTLSRejectsUnknownOnlyUsage(t *testing.T) {
	cert, key := serverCertWithUnknownUsage(
		t,
		time.Now().Add(time.Hour),
		[]asn1.ObjectIdentifier{{1, 3, 6, 1, 4, 1, 99999, 1}},
	)
	if _, err := LoadServerTLS(cert, key); err == nil {
		t.Fatal("unknown-only certificate usage accepted at startup")
	}
}

func TestClientTLSUpgradeAndGSSOrdering(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	cfg, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}

	for _, gss := range []bool{false, true} {
		name := map[bool]string{false: "SSL", true: "GSS_then_SSL"}[gss]
		t.Run(name, func(t *testing.T) {
			adapter, _, _ := pooledFixture(t, 1, 0)
			adapter.cfg.ClientTLS = cfg

			server, client := net.Pipe()
			t.Cleanup(func() {
				_ = server.Close()
				_ = client.Close()
			})

			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			done := make(chan error, 1)
			go func() {
				session, err := adapter.Accept(ctx, server)
				if err == nil {
					err = session.Close()
				}
				done <- err
			}()

			if gss {
				wire, _ := (&pgproto3.GSSEncRequest{}).Encode(nil)
				if _, err := client.Write(wire); err != nil {
					t.Fatal(err)
				}
				var reply [1]byte
				if _, err := io.ReadFull(client, reply[:]); err != nil || reply[0] != 'N' {
					t.Fatal(reply, err)
				}
			}

			wire, _ := (&pgproto3.SSLRequest{}).Encode(nil)
			if _, err := client.Write(wire); err != nil {
				t.Fatal(err)
			}
			var reply [1]byte
			if _, err := io.ReadFull(client, reply[:]); err != nil || reply[0] != 'S' {
				t.Fatal(reply, err)
			}

			roots := x509.NewCertPool()
			raw, _ := os.ReadFile(cert)
			roots.AppendCertsFromPEM(raw)

			secure := tls.Client(client, &tls.Config{
				RootCAs:    roots,
				ServerName: "localhost",
				MinVersion: tls.VersionTLS12,
			})
			if err := secure.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}

			fe := pgproto3.NewFrontend(secure, secure)
			fe.Send(&pgproto3.StartupMessage{
				ProtocolVersion: 196608,
				Parameters:      map[string]string{"user": "loom", "database": "loomdev"},
			})
			if err := fe.Flush(); err != nil {
				t.Fatal(err)
			}
			if err := authenticateTestClient(fe, testPoolPassword); err != nil {
				t.Fatal(err)
			}

			for {
				msg, err := fe.Receive()
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
					break
				}
			}

			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConfiguredClientTLSRejectsPlaintext(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	cfg, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}

	adapter, _, _ := pooledFixture(t, 1, 0)
	adapter.cfg.ClientTLS = cfg

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		session, err := adapter.Accept(ctx, server)
		if err == nil {
			_ = session.Close()
		}
		done <- err
	}()

	fe := pgproto3.NewFrontend(client, client)
	fe.Send(&pgproto3.StartupMessage{
		ProtocolVersion: 196608,
		Parameters:      map[string]string{"user": "loom", "database": "loomdev"},
	})
	if err := fe.Flush(); err != nil {
		t.Fatal(err)
	}

	if err := <-done; err == nil {
		t.Fatal("plaintext accepted while certificates are configured")
	}
}

func TestClientTLSRejectsObsoleteProtocolAndStalledHandshake(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	cfg, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}

	for _, stall := range []bool{false, true} {
		name := map[bool]string{false: "obsolete_protocol", true: "stalled_handshake"}[stall]
		t.Run(name, func(t *testing.T) {
			adapter, _, _ := pooledFixture(t, 1, 0)
			adapter.cfg.ClientTLS = cfg
			adapter.cfg.DialTimeout = 50 * time.Millisecond

			registry := metrics.New(adapter.log)
			adapter.cfg.Metrics = registry

			server, client := net.Pipe()
			defer server.Close()
			defer client.Close()

			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			done := make(chan error, 1)
			go func() {
				_, err := adapter.Accept(ctx, server)
				_ = server.Close()
				done <- err
			}()

			wire, _ := (&pgproto3.SSLRequest{}).Encode(nil)
			if _, err := client.Write(wire); err != nil {
				t.Fatal(err)
			}
			var reply [1]byte
			if _, err := io.ReadFull(client, reply[:]); err != nil || reply[0] != 'S' {
				t.Fatal(reply, err)
			}

			if !stall {
				//nolint:gosec // deliberately obsolete client verifies server rejection
				old := tls.Client(client, &tls.Config{
					MinVersion: tls.VersionTLS11,
					MaxVersion: tls.VersionTLS11,
					ServerName: "localhost",
				})
				if err := old.HandshakeContext(ctx); err == nil {
					t.Fatal("obsolete TLS accepted")
				}
			}

			if err := <-done; err == nil {
				t.Fatal("failed TLS handshake accepted")
			}

			recorder := httptest.NewRecorder()
			registry.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
			if !strings.Contains(recorder.Body.String(), `loom_tls_handshake_failures_total{leg="client"} 1`) {
				t.Fatalf("TLS failure metric missing:\n%s", recorder.Body.String())
			}
		})
	}
}

func TestClientTLSExplicitPlaintextOptOut(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	cfg, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}

	adapter, _, _ := pooledFixture(t, 1, 0)
	adapter.cfg.ClientTLS = cfg
	adapter.cfg.AllowPlaintext = true

	client := pooledClient(t, adapter)
	if err := client.query("SELECT 1"); err != nil {
		t.Fatal(err)
	}
}
