//go:build integration

package integration

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
)

func startProxy(t *testing.T, max int, idle time.Duration) (string, string) {
	t.Helper()
	return startProxyWithDialTimeout(t, max, idle, 5*time.Second)
}

func startProxyWithDialTimeout(t *testing.T, max int, idle, dialTimeout time.Duration) (string, string) {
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

	pool := core.NewPool(postgres.NewDialer(dsn, net.JoinHostPort(parsed.Host, fmt.Sprint(parsed.Port)), 0), core.PoolConfig{MaxSize: max, MaxWait: 10 * time.Second, OperationTimeout: dialTimeout}, logger)

	adapter := postgres.NewAdapter(postgres.AdapterConfig{Pool: pool, User: parsed.User, Database: parsed.Database, Password: parsed.Password, DialTimeout: dialTimeout, Session: core.SessionConfig{IdleInTransactionTimeout: idle}}, logger)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	server := core.NewServer(core.ServerConfig{Adapter: adapter}, logger)

	listenCtx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)

	go func() { done <- server.Serve(listenCtx, listener) }()

	t.Cleanup(func() {
		cancel()
		ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = server.Shutdown(ctx)
		if err := <-done; err != nil {
			t.Error(err)
		}
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})

	proxy := &url.URL{Scheme: "postgres", Host: listener.Addr().String(), User: url.UserPassword(parsed.User, parsed.Password), Path: "/" + parsed.Database}

	query := proxy.Query()
	query.Set("sslmode", "disable")
	proxy.RawQuery = query.Encode()

	return proxy.String(), dsn
}

func client(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(ctx)
	})
	return conn
}

func TestPoolBoundUnderConcurrentLoad(t *testing.T) {
	// Other fixtures can be disconnecting concurrently at PostgreSQL even after
	// their local sockets close. Count only this test's tagged backend cohort.
	rawDSN := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if rawDSN == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN")
	}

	applicationName := fmt.Sprintf("loom_pool_bound_%d", time.Now().UnixNano())
	parsed, parseErr := url.Parse(rawDSN)
	if parseErr == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		query := parsed.Query()
		query.Set("application_name", applicationName)
		parsed.RawQuery = query.Encode()
		rawDSN = parsed.String()
	} else {
		rawDSN += " application_name=" + applicationName
	}
	t.Setenv("LOOM_TEST_POSTGRES_DSN", rawDSN)

	proxy, dsn := startProxy(t, 2, 0)
	monitor := client(t, dsn)

	// Complete startup before loading the pool: client count must not equal
	// backend count.
	clients := make([]*pgx.Conn, 5)
	for i := range clients {
		clients[i] = client(t, proxy)
	}
	for _, conn := range clients {
		var name string
		if err := conn.QueryRow(
			context.Background(),
			"SHOW application_name",
		).Scan(&name); err != nil || name != applicationName {
			t.Fatalf("backend cohort tag was not retained: %v", err)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(clients))
	start := make(chan struct{})
	before := time.Now()

	for _, c := range clients {
		wg.Add(1)
		go func(c *pgx.Conn) {
			defer wg.Done()
			<-start
			_, err := c.Exec(context.Background(), "SELECT pg_sleep(0.15)")
			errs <- err
		}(c)
	}
	close(start)
	defer wg.Wait() // Join clients before test cleanup, including assertion failures.

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	for {
		var count int
		// Include idle pooled connections, excluding unrelated fixture sessions and
		// this monitor, which uses the same startup application_name.
		if err := monitor.QueryRow(
			context.Background(),
			"SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() "+
				"AND backend_type='client backend' AND application_name=$1 "+
				"AND pid<>pg_backend_pid()",
			applicationName,
		).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count > 2 {
			t.Fatalf("pool exceeded max=2: %d backends", count)
		}

		select {
		case <-done:
			goto finished
		case <-time.After(10 * time.Millisecond):
		}
	}
finished:
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if time.Since(before) < 400*time.Millisecond {
		t.Fatal("five queries did not run in three bounded waves")
	}
}

func TestPooledClientWrongPasswordRejected(t *testing.T) {
	proxy, _ := startProxy(t, 2, 0)

	u, err := url.Parse(proxy)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "wrong-integration-password")

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, u.String())
	if err == nil {
		_ = conn.Close(ctx)
		t.Fatal("pooled proxy accepted a wrong password")
	}
}

func TestConcurrentStartupUsesPoolWaitLimit(t *testing.T) {
	proxy, _ := startProxyWithDialTimeout(t, 1, 0, time.Second)
	first := client(t, proxy)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := first.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() {
		conn, err := pgx.Connect(ctx, proxy)
		if err == nil {
			err = conn.Close(ctx)
		}
		done <- err
	}()

	time.Sleep(1250 * time.Millisecond)
	var early error
	returned := false

	select {
	case early = <-done:
		returned = true
	default:
	}

	_, commitErr := first.Exec(ctx, "COMMIT")
	if !returned {
		early = <-done
	}
	if returned || early != nil || commitErr != nil {
		t.Fatalf("queued startup returned early=%v: startup=%v commit=%v", returned, early, commitErr)
	}
}

func TestTransactionPinningAndDisconnect(t *testing.T) {
	proxy, _ := startProxy(t, 1, 0)
	first := client(t, proxy)
	second := client(t, proxy)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := first.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}

	var original, current int
	if err := first.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&original); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal("nested BEGIN changed PostgreSQL semantics", err)
	}
	if err := first.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&current); err != nil || original != current {
		t.Fatal("transaction moved backend", err)
	}

	done := make(chan error, 1)

	go func() { _, err := second.Exec(ctx, "SELECT 1"); done <- err }()

	select {
	case err := <-done:
		t.Fatal("second session was not blocked", err)
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := first.Exec(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, "SELECT 1/0"); err == nil {
		t.Fatal("expected failed transaction")
	}
	if err := first.PgConn().Conn().Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatal("failed transaction leaked after disconnect", err)
	}
}

func TestIdleTransactionTimeoutExcludesActiveQueries(t *testing.T) {
	proxy, _ := startProxy(t, 1, 100*time.Millisecond)
	conn := client(t, proxy)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_sleep(0.25)"); err != nil {
		t.Fatal("idle timeout interrupted active query", err)
	}

	time.Sleep(200 * time.Millisecond)
	if _, err := conn.Exec(ctx, "SELECT 1"); err == nil {
		t.Fatal("idle transaction was not terminated")
	}

	recovery := client(t, proxy)
	if _, err := recovery.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedStatementsAndSessionReset(t *testing.T) {
	proxy, _ := startProxy(t, 1, 0)
	first := client(t, proxy)
	second := client(t, proxy)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for i := 0; i < 3; i++ {
		var got int
		if err := first.QueryRow(ctx, "SELECT $1::int", i).Scan(&got); err != nil || got != i {
			t.Fatalf("prepared execution %d: got=%d err=%v", i, got, err)
		}
	}

	var baseline, after string
	if err := second.QueryRow(ctx, "SHOW application_name").Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, "SET application_name='must_not_leak'"); err != nil {
		t.Fatal(err)
	}
	if err := second.QueryRow(ctx, "SHOW application_name").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != baseline || strings.Contains(after, "must_not_leak") {
		t.Fatal("client state leaked", after)
	}
}
