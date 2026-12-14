//go:build integration

package integration

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
)

// observedAdapter forwards query records to a test channel without adding a
// production hook.
type observedAdapter struct {
	core.Adapter
	observe func(core.QueryRecord)
}

func (a observedAdapter) Accept(ctx context.Context, conn net.Conn) (core.AdapterSession, error) {
	session, err := a.Adapter.Accept(ctx, conn)
	if err != nil {
		return nil, err
	}
	return observedSession{session, a.observe}, nil
}

type observedSession struct {
	core.AdapterSession
	observe func(core.QueryRecord)
}

func (s observedSession) RunLoop(ctx context.Context, onQuery func(core.QueryRecord)) error {
	return s.AdapterSession.RunLoop(ctx, func(record core.QueryRecord) {
		if s.observe != nil {
			s.observe(record)
		}
		if onQuery != nil {
			onQuery(record)
		}
	})
}

// startCacheProxy starts a pooled proxy with the given result cache attached.
// It returns the proxy DSN, the direct upstream DSN, and the record channel.
func startCacheProxy(
	t *testing.T,
	cache *postgres.ResultCache,
) (proxyDSN, directDSN string, records chan core.QueryRecord) {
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
		core.PoolConfig{MaxSize: 2, MaxWait: 5 * time.Second},
		logger,
	)
	t.Cleanup(func() { _ = pool.Close() })

	adapter := postgres.NewAdapter(postgres.AdapterConfig{
		Cache:                       cache,
		Pool:                        pool,
		AllowUnauthenticatedClients: true,
		User:                        parsed.User,
		Database:                    parsed.Database,
		DialTimeout:                 5 * time.Second,
	}, logger)

	records = make(chan core.QueryRecord, 64)
	server := core.NewServer(core.ServerConfig{
		Adapter: observedAdapter{adapter, func(q core.QueryRecord) { records <- q }},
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

	return proxy.String(), dsn, records
}

// takeCacheRecord waits for one query record, ignoring unrelated ones.
func takeCacheRecord(t *testing.T, records chan core.QueryRecord, sql string) core.QueryRecord {
	t.Helper()

	deadline := time.After(2 * time.Second)
	for {
		select {
		case record := <-records:
			if record.SQL == sql {
				return record
			}
		case <-deadline:
			t.Fatalf("query record for %q missing", sql)
		}
	}
}

func TestPooledResultCache(t *testing.T) {
	const ttl = time.Second

	policy, err := postgres.NewCachePolicy([]string{"public.loom_cache_test"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := postgres.NewResultCache(
		core.NewMemoryCache(ttl, 64, 65536, 8192, nil),
		policy,
		65536, 8192,
	)

	proxy, direct, records := startCacheProxy(t, cache)
	ctx := t.Context()

	admin := client(t, direct)
	exec := func(conn *pgx.Conn, sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	exec(admin, "CREATE TABLE public.loom_cache_test (id integer PRIMARY KEY, v text)")
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP TABLE public.loom_cache_test") })
	exec(admin, "INSERT INTO public.loom_cache_test VALUES (1,'old'),(2,'other')")

	conn := client(t, proxy)
	const simple = "SELECT v FROM public.loom_cache_test WHERE id = 1"
	const param = "SELECT v FROM public.loom_cache_test WHERE id = $1"

	read := func(sql, want string, hit, miss bool, args ...any) {
		t.Helper()

		var got string
		if err := conn.QueryRow(ctx, sql, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("read %q got %q, want %q (err %v)", sql, got, want, err)
		}

		record := takeCacheRecord(t, records, sql)
		if record.CacheHit != hit || record.CacheMiss != miss {
			t.Fatalf("record hit=%v miss=%v, want hit=%v miss=%v",
				record.CacheHit, record.CacheMiss, hit, miss)
		}
		if hit && (record.BackendID != "" || record.BackendDuration != 0 || record.QueueDuration != 0) {
			t.Fatalf("cache hit claimed backend execution: %+v", record)
		}
	}

	read(simple, "old", false, true, pgx.QueryExecModeSimpleProtocol)
	read(simple, "old", true, false, pgx.QueryExecModeSimpleProtocol)

	// pgx Exec mode sends one unnamed Parse/Bind/Describe-Portal/Execute/Sync batch.
	read(param, "old", false, true, pgx.QueryExecModeExec, 1)
	read(param, "old", true, false, pgx.QueryExecModeExec, 1)
	read(param, "other", false, true, pgx.QueryExecModeExec, 2)

	// The cache is TTL-based: an UPDATE does not invalidate existing entries.
	exec(conn, "UPDATE public.loom_cache_test SET v='updated' WHERE id=1")
	read(simple, "old", true, false, pgx.QueryExecModeSimpleProtocol)

	// A transaction must see its own writes, so it bypasses the cache.
	exec(conn, "BEGIN")
	exec(conn, "UPDATE public.loom_cache_test SET v='own' WHERE id=1")
	read(simple, "own", false, false, pgx.QueryExecModeSimpleProtocol)
	exec(conn, "ROLLBACK")

	time.Sleep(ttl + 100*time.Millisecond)
	read(simple, "updated", false, true, pgx.QueryExecModeSimpleProtocol)
}

func TestCachedParseEstablishesLogicalPreparedStatement(t *testing.T) {
	const sql = "SELECT 55"

	policy, err := postgres.NewCachePolicy(nil, nil, []string{sql}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := postgres.NewResultCache(
		core.NewMemoryCache(time.Minute, 16, 8192, 1024, nil),
		policy,
		8192, 1024,
	)

	proxy, _, records := startCacheProxy(t, cache)
	first := client(t, proxy)
	second := client(t, proxy)

	for i, conn := range []*pgx.Conn{first, second} {
		fe := conn.PgConn().Frontend()
		fe.Send(&pgproto3.Parse{Name: "saved", Query: sql})
		fe.Send(&pgproto3.Bind{PreparedStatement: "saved"})
		fe.Send(&pgproto3.Describe{ObjectType: 'P'})
		fe.Send(&pgproto3.Execute{})
		fe.Send(&pgproto3.Sync{})
		if err := fe.Flush(); err != nil {
			t.Fatal(err)
		}

		for _, want := range []pgproto3.BackendMessage{
			&pgproto3.ParseComplete{},
			&pgproto3.BindComplete{},
			&pgproto3.RowDescription{},
			&pgproto3.DataRow{},
			&pgproto3.CommandComplete{},
			&pgproto3.ReadyForQuery{},
		} {
			msg, err := fe.Receive()
			if err != nil || reflect.TypeOf(msg) != reflect.TypeOf(want) {
				t.Fatalf("replay frame %T, want %T: %v", msg, want, err)
			}
		}

		record := takeCacheRecord(t, records, sql)
		if record.CacheHit != (i == 1) {
			t.Fatalf("connection %d cache hit = %v", i, record.CacheHit)
		}
	}

	if _, err := second.PgConn().Prepare(t.Context(), "saved", sql, nil); err == nil {
		t.Fatal("accepted duplicate parse after a cached replay")
	}

	result := second.PgConn().ExecPrepared(t.Context(), "saved", nil, nil, nil).Read()
	if result.Err != nil || string(result.Rows[0][0]) != "55" {
		t.Fatalf("lost logical named definition: %v", result.Err)
	}
}

func TestSimpleCacheHitInvalidatesUnnamedStatement(t *testing.T) {
	policy, err := postgres.NewCachePolicy(nil, nil, []string{"SELECT 78"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := postgres.NewResultCache(
		core.NewMemoryCache(time.Minute, 16, 8192, 1024, nil),
		policy,
		8192, 1024,
	)

	proxy, _, _ := startCacheProxy(t, cache)
	conn := client(t, proxy)
	ctx := t.Context()

	var n int
	read := func() {
		t.Helper()
		if err := conn.QueryRow(ctx, "SELECT 78", pgx.QueryExecModeSimpleProtocol).Scan(&n); err != nil {
			t.Fatal(err)
		}
	}

	read()
	if _, err := conn.PgConn().Prepare(ctx, "", "SELECT 79", nil); err != nil {
		t.Fatal(err)
	}
	read()

	result := conn.PgConn().ExecPrepared(ctx, "", nil, nil, nil).Read()
	if result.Err == nil {
		t.Fatal("simple cache hit retained the previous unnamed statement")
	}
}
