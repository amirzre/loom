package postgres

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

func TestBackendTLSSettings(t *testing.T) {
	cert, _ := serverCert(t, time.Now().Add(time.Hour))

	for _, mode := range []string{"disable", "require", "verify-ca", "verify-full", "prefer", "allow"} {
		dsn := "postgres://u:p@localhost/db?sslmode=" + mode + "&sslrootcert=" + url.QueryEscape(cert)
		settings, err := parseBackendSettings(dsn)
		if err != nil {
			t.Fatal(mode, err)
		}
		if mode != "disable" && settings.tlsConfig.MinVersion < tls.VersionTLS12 {
			t.Fatal("weak TLS", mode)
		}
	}

	if _, err := parseBackendSettings("postgres://u:secret@localhost/db?sslmode=unknown"); err == nil {
		t.Fatal("unknown mode accepted")
	}
	if _, err := parseBackendSettings("postgres://u:p@localhost/db?sslmode=verify-full&sslrootcert=/missing"); err == nil {
		t.Fatal("missing CA accepted")
	}

	legacy, err := LoadBackendTLS("postgres://u:p@localhost/db")
	if err != nil || legacy != nil {
		t.Fatal("legacy direct defaults changed", err)
	}
}

func TestBackendTLSRefusalIsTypedAndDoesNotSendStartup(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		var request [8]byte
		_, err := io.ReadFull(server, request[:])
		if err == nil {
			_, err = server.Write([]byte{'N'})
		}
		done <- err
	}()

	settings := &BackendTLS{Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "localhost"}}
	if _, err := settings.upgrade(ctx, client, core.NoopMetrics{}, nil); !errors.Is(err, ErrBackendTLS) {
		t.Fatalf("plaintext refusal: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBackendTLSStallPreservesCancellationCause(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		var request [8]byte
		if _, err := io.ReadFull(server, request[:]); err == nil {
			_, _ = server.Write([]byte{'S'})
			_, _ = io.Copy(io.Discard, server)
		}
	}()

	settings := &BackendTLS{Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "localhost"}}
	_, err := settings.upgrade(ctx, client, core.NoopMetrics{}, nil)
	_ = client.Close()
	<-done

	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrBackendTLS) {
		t.Fatalf("TLS timeout lost cancellation cause: %v", err)
	}
}

func TestBackendDirectTLSNegotiatesPostgresALPN(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	serverConfig, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig.NextProtos = []string{"postgresql"}

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- tls.Server(server, serverConfig).HandshakeContext(ctx) }()

	roots := x509.NewCertPool()
	roots.AddCert(serverConfig.Certificates[0].Leaf)

	settings := &BackendTLS{
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: "localhost",
			RootCAs:    roots,
			NextProtos: []string{"postgresql"},
		},
		Direct: true,
	}

	conn, err := settings.upgrade(ctx, client, core.NoopMetrics{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if conn.(*tls.Conn).ConnectionState().NegotiatedProtocol != "postgresql" {
		t.Fatal("PostgreSQL ALPN not negotiated")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBackendRejectsMalformedQueryAndUnsupportedPolicy(t *testing.T) {
	for _, dsn := range []string{
		"postgres://u@localhost/db?sslmode=verify-full;sslrootcert=/ca.pem",
		"postgres://u@db1,db2/db?sslmode=verify-full",
	} {
		if _, err := parseBackendSettings(dsn); err == nil {
			t.Fatalf("unsafe or unsupported query accepted: %s", dsn)
		}
		if _, err := LoadBackendTLS(dsn); err == nil {
			t.Fatalf("direct TLS ignored unsafe policy: %s", dsn)
		}
	}

	t.Setenv("PGSERVICE", "strict-service")
	if _, err := parseBackendSettings("postgres://u@localhost/db"); err == nil {
		t.Fatal("service TLS policy ignored")
	}
}

func TestSystemRootsOverrideDisable(t *testing.T) {
	settings, err := parseBackendSettings("postgres://u@localhost/db?sslmode=disable&sslrootcert=system")
	if err != nil {
		t.Fatal(err)
	}
	if settings.mode != "verify-full" || settings.tlsConfig == nil || settings.tlsConfig.InsecureSkipVerify {
		t.Fatal("system roots allowed plaintext")
	}
}

func TestBackendDefaultTrustAndIdentityFiles(t *testing.T) {
	dir := t.TempDir()
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	certPEM, _ := os.ReadFile(cert)
	keyPEM, _ := os.ReadFile(key)

	for name, data := range map[string][]byte{
		"root.crt":       certPEM,
		"postgresql.crt": certPEM,
		"postgresql.key": keyPEM,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	settings, err := parseBackendSettingsWithDefaults("postgres://u@localhost/db?sslmode=require", dir)
	if err != nil {
		t.Fatal(err)
	}
	if settings.tlsConfig.RootCAs == nil ||
		settings.tlsConfig.VerifyConnection == nil ||
		len(settings.tlsConfig.Certificates) != 1 {
		t.Fatal("legacy trust or identity dropped")
	}

	otherCert, otherKey := serverCert(t, time.Now().Add(time.Hour))
	otherConfig, err := LoadServerTLS(otherCert, otherKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.tlsConfig.VerifyConnection(tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{otherConfig.Certificates[0].Leaf},
	}); err == nil {
		t.Fatal("default CA did not reject an unrelated certificate")
	}
}

func TestBackendDirectTLSRequiresSelectedALPN(t *testing.T) {
	cert, key := serverCert(t, time.Now().Add(time.Hour))
	serverConfig, err := LoadServerTLS(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately offer no ALPN protocol.

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- tls.Server(server, serverConfig).HandshakeContext(ctx) }()

	roots := x509.NewCertPool()
	roots.AddCert(serverConfig.Certificates[0].Leaf)

	settings := &BackendTLS{
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: "localhost",
			RootCAs:    roots,
			NextProtos: []string{"postgresql"},
		},
		Direct: true,
	}

	_, err = settings.upgrade(ctx, client, core.NoopMetrics{}, nil)
	if serverErr := <-done; serverErr != nil {
		t.Fatal(serverErr)
	}
	if !errors.Is(err, ErrBackendTLS) {
		t.Fatalf("direct TLS accepted missing PostgreSQL ALPN: %v", err)
	}
}
