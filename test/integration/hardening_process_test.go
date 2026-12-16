//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// hardeningProcess owns a real Loom subprocess launched against the integration
// database for process-level failure scenarios.
type hardeningProcess struct {
	cmd      *exec.Cmd
	path     string
	dsn      string
	logs     bytes.Buffer
	stopOnce sync.Once
}

// startHardeningProcess builds a minimal pooled config with optional extra YAML
// (for example client TLS), starts the binary and waits until it accepts a query.
func startHardeningProcess(t *testing.T, extra string) *hardeningProcess {
	t.Helper()

	binary := os.Getenv("LOOM_TEST_BINARY")
	if binary == "" {
		t.Skip("set LOOM_TEST_BINARY to the built loom executable")
	}
	upstream := hardeningDSN(t)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	process := &hardeningProcess{path: filepath.Join(t.TempDir(), "loom.yaml")}
	config := fmt.Sprintf(
		"listen: %q\n"+
			"backend:\n  dsn: '${LOOM_HARDENING_DSN}'\n"+
			"log: {level: info, format: json}\n"+
			"proxy: {dial_timeout: 1s, shutdown_timeout: 200ms}\n"+
			"pool: {enabled: true, allow_unauthenticated_clients: true, max_size: 2, max_wait: 1s}\n"+
			"%s",
		addr,
		extra,
	)
	if err := os.WriteFile(process.path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	process.cmd = exec.Command(binary, "run", "-config", process.path) // #nosec G204 G702 -- explicitly selected local integration binary.
	process.cmd.Env = append(os.Environ(), "LOOM_HARDENING_DSN="+upstream)
	process.cmd.Stdout = &process.logs
	process.cmd.Stderr = &process.logs
	if err := process.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { process.stop(t) })

	parsed, _ := url.Parse(upstream)
	parsed.Host = addr
	parsed.RawQuery = "sslmode=disable"
	process.dsn = parsed.String()

	// TLS listeners are tested below with their own explicit trust root.
	probeDSN := process.dsn
	if extra != "" {
		query := parsed.Query()
		query.Set("sslmode", "require")
		parsed.RawQuery = query.Encode()
		probeDSN = parsed.String()
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		conn, err := pgx.Connect(ctx, probeDSN)
		cancel()
		if err == nil {
			_ = conn.Close(context.Background())
			break
		}
		if time.Now().After(deadline) {
			process.stop(t)
			t.Fatalf("binary failed to start: %s", process.logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return process
}

// stop sends SIGTERM and waits for a clean, joined shutdown.
func (p *hardeningProcess) stop(t *testing.T) {
	t.Helper()

	p.stopOnce.Do(func() {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- p.cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("hardening process exit: %v logs=%s", err, p.logs.String())
			}
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			if err := <-done; err == nil {
				t.Error("killed fixture unexpectedly exited cleanly")
			}
			t.Error("hardening process did not join")
		}
	})
}

// TestHardeningReloadStormKeepsTransactionPinned fires repeated SIGHUP reloads
// while a transaction is open and verifies the pinned backend PID never moves.
func TestHardeningReloadStormKeepsTransactionPinned(t *testing.T) {
	process := startHardeningProcess(t, "")
	conn := client(t, process.dsn)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	var originalPID int
	if err := conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&originalPID); err != nil {
		t.Fatal(err)
	}

	initial, err := os.ReadFile(process.path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		next := strings.Replace(
			string(initial),
			"max_size: 2",
			fmt.Sprintf("max_size: %d", 1+i%3),
			1,
		)
		temp := process.path + ".new"
		if err := os.WriteFile(temp, []byte(next), 0o600); err != nil { // #nosec G703 -- test-owned temporary config path.
			t.Fatal(err)
		}
		if err := os.Rename(temp, process.path); err != nil {
			t.Fatal(err)
		}
		if err := process.cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}

		var currentPID int
		if err := conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&currentPID); err != nil ||
			currentPID != originalPID {
			t.Fatalf("reload moved transaction: %d -> %d %v", originalPID, currentPID, err)
		}
	}

	if _, err := conn.Exec(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT 42"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(ctx)
	process.stop(t)

	if !strings.Contains(process.logs.String(), "configuration reloaded") ||
		strings.Contains(process.logs.String(), "DATA RACE") {
		t.Fatal("reload not observed or raced")
	}
}

// TestHardeningTLSRotationRequiresRestart verifies that loaded certificate
// material stays frozen across SIGHUP and a restart picks up rotated files.
func TestHardeningTLSRotationRequiresRestart(t *testing.T) {
	_, firstCert := tlsFixture(t)
	_, nextCert := tlsFixture(t)
	firstKey := filepath.Join(filepath.Dir(firstCert), "key.pem")
	nextKey := filepath.Join(filepath.Dir(nextCert), "key.pem")

	certPath := filepath.Join(t.TempDir(), "server.pem")
	keyPath := filepath.Join(t.TempDir(), "server-key.pem")
	copyFile := func(to, from string) {
		t.Helper()
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, data, 0o600); err != nil { // #nosec G703 -- destination belongs to this test fixture.
			t.Fatal(err)
		}
	}
	copyFile(certPath, firstCert)
	copyFile(keyPath, firstKey)

	extra := fmt.Sprintf("client_tls: {cert_file: %q, key_file: %q}\n", certPath, keyPath)
	process := startHardeningProcess(t, extra)

	trusted := func(dsn, root string) string {
		parsed, _ := url.Parse(dsn)
		query := parsed.Query()
		query.Set("sslmode", "verify-full")
		query.Set("sslrootcert", root)
		parsed.RawQuery = query.Encode()
		return parsed.String()
	}
	check := func(dsn string, wantOK bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, dsn)
		if conn != nil {
			_ = conn.Close(ctx)
		}
		if (err == nil) != wantOK {
			t.Fatalf("certificate trust success=%v want=%v: %v", err == nil, wantOK, err)
		}
	}

	check(trusted(process.dsn, firstCert), true)
	copyFile(certPath, nextCert)
	copyFile(keyPath, nextKey)
	if err := process.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	check(trusted(process.dsn, firstCert), true)
	check(trusted(process.dsn, nextCert), false)

	process.stop(t)
	restarted := startHardeningProcess(t, extra)
	check(trusted(restarted.dsn, nextCert), true)
	check(trusted(restarted.dsn, firstCert), false)
}
