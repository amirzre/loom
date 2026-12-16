//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// hardeningDSN returns the integration PostgreSQL URL or skips the scenario.
func hardeningDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN")
	}
	return dsn
}

// TestHardeningBackendDisappearsMidQuery verifies that terminating the backend
// behind an active pinned transaction surfaces an error, discards the failed
// lease, and lets a later session succeed on a replacement connection.
func TestHardeningBackendDisappearsMidQuery(t *testing.T) {
	proxy, direct := startProxyWithDialTimeout(t, 1, 0, 500*time.Millisecond)
	conn := client(t, proxy)
	monitor := client(t, direct)

	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := conn.Exec(ctx, "SELECT pg_sleep(3)")
		done <- err
	}()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Log("query worker joined after expected backend failure")
		}
	})

	// Observe execution on the pinned backend before terminating just that
	// session.
	for {
		var active bool
		if err := monitor.QueryRow(
			ctx,
			"SELECT state='active' AND wait_event='PgSleep' FROM pg_stat_activity WHERE pid=$1",
			pid,
		).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}

	if _, err := monitor.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("lost backend query succeeded")
		}
	case <-ctx.Done():
		t.Fatal("lost backend did not unblock client")
	}

	next := client(t, proxy)
	var result int
	if err := next.QueryRow(ctx, "SELECT 42").Scan(&result); err != nil || result != 42 {
		t.Fatalf("pool failed to replace lost backend: %v", err)
	}
}

// partitionBridge owns its listener, all sockets and relay workers. It discards
// bytes after partition=true rather than using host firewall or network edits.
func partitionBridge(t *testing.T, target string) (string, *atomic.Bool) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	partition := &atomic.Bool{}
	var mu sync.Mutex
	var sockets []net.Conn
	var workers sync.WaitGroup
	accepted := make(chan struct{})

	go func() {
		defer close(accepted)
		for {
			clientConn, err := listener.Accept()
			if err != nil {
				return
			}
			serverConn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
			if err != nil {
				_ = clientConn.Close()
				continue
			}

			mu.Lock()
			sockets = append(sockets, clientConn, serverConn)
			mu.Unlock()

			for _, pair := range [][2]net.Conn{
				{clientConn, serverConn},
				{serverConn, clientConn},
			} {
				workers.Go(func() {
					defer func() {
						_ = pair[0].Close()
						_ = pair[1].Close()
					}()

					buf := make([]byte, 32768)
					for {
						read, err := pair[0].Read(buf)
						if read > 0 && !partition.Load() {
							if _, writeErr := io.Copy(
								pair[1],
								bytes.NewReader(buf[:read]),
							); writeErr != nil {
								return
							}
						}
						if err != nil {
							return
						}
					}
				})
			}
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		<-accepted
		mu.Lock()
		for _, conn := range sockets {
			_ = conn.Close()
		}
		mu.Unlock()
		workers.Wait()
	})

	return listener.Addr().String(), partition
}

// TestHardeningNetworkPartitionTimeoutAndRecovery verifies that a blackholed
// transport is bounded by the proxy's I/O budget and recovers once traffic
// flows again.
func TestHardeningNetworkPartitionTimeoutAndRecovery(t *testing.T) {
	dsn := hardeningDSN(t)
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}

	bridge, partition := partitionBridge(t, parsed.Host)
	parsed.Host = bridge
	t.Setenv("LOOM_TEST_POSTGRES_DSN", parsed.String())

	proxy, _ := startProxyWithDialTimeout(t, 1, 0, 200*time.Millisecond)
	conn := client(t, proxy)
	partition.Store(true)

	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	if _, err := conn.Exec(ctx, "SELECT 1"); err == nil {
		t.Fatal("blackholed query succeeded")
	}
	if ctx.Err() != nil {
		t.Fatal("proxy did not bound partition with its own I/O budget")
	}

	partition.Store(false)
	next := client(t, proxy)
	var result int
	if err := next.QueryRow(ctx, "SELECT 2").Scan(&result); err != nil || result != 2 {
		t.Fatal("partition recovery failed", err)
	}
}

// TestHardeningSustainedPoolExhaustion verifies capacity and waiter bounds under
// repeated overload and recovery after the held lease is released.
func TestHardeningSustainedPoolExhaustion(t *testing.T) {
	dsn := hardeningDSN(t)
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}

	logger := logging.NewWithWriter(logging.Config{Level: "error"}, io.Discard)
	pool := core.NewPool(
		postgres.NewDialer(dsn, net.JoinHostPort(config.Host, fmt.Sprint(config.Port)), 0),
		core.PoolConfig{MaxSize: 1, MaxWait: 500 * time.Millisecond, MaxWaiters: 4},
		logger,
	)
	defer func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	}()

	held, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for wave := 0; wave < 5; wave++ {
		var workers sync.WaitGroup
		errs := make(chan error, 20)
		for range 20 {
			workers.Go(func() {
				ctx, stop := context.WithTimeout(t.Context(), time.Second)
				defer stop()
				backend, err := pool.Acquire(ctx)
				if backend != nil {
					pool.Release(backend, nil)
				}
				errs <- err
			})
		}

		finished := make(chan struct{})
		go func() {
			workers.Wait()
			close(finished)
		}()

		ticker := time.NewTicker(time.Millisecond)
	waitWave:
		for {
			select {
			case <-finished:
				break waitWave
			case <-ticker.C:
				state := pool.Snapshot()
				if state.Established+state.Reservations+state.Closing > 1 ||
					state.Waiters > 4 {
					t.Errorf("pool/waiter bounds exceeded: %+v", state)
				}
			}
		}
		ticker.Stop()
		close(errs)
		for err := range errs {
			if !errors.Is(err, core.ErrExhausted) {
				t.Errorf("exhausted pool returned unexpected result: %v", err)
			}
		}
	}

	pool.Release(held, nil)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	recovered, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("pool did not recover", err)
	}
	pool.Release(recovered, nil)
}
