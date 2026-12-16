//go:build integration

package integration

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// observingAdapter wraps an adapter and forwards each query record to observe
// before passing it to the server's own callback.
type observingAdapter struct {
	core.Adapter
	observe func(core.QueryRecord)
}

func (a observingAdapter) Accept(
	ctx context.Context,
	client net.Conn,
) (core.AdapterSession, error) {
	session, err := a.Adapter.Accept(ctx, client)
	if err != nil {
		return nil, err
	}
	return observingSession{AdapterSession: session, observe: a.observe}, nil
}

type observingSession struct {
	core.AdapterSession
	observe func(core.QueryRecord)
}

func (s observingSession) RunLoop(
	ctx context.Context,
	onQuery func(core.QueryRecord),
) error {
	return s.AdapterSession.RunLoop(ctx, func(record core.QueryRecord) {
		if s.observe != nil {
			s.observe(record)
		}
		if onQuery != nil {
			onQuery(record)
		}
	})
}

// startCompatibilityRoutingProxy builds a two-target proxy using the primary
// and independent read-only replica fixtures and returns its URL plus a stream
// of observed query records.
func startCompatibilityRoutingProxy(t *testing.T) (string, <-chan core.QueryRecord) {
	t.Helper()

	primaryDSN := hardeningDSN(t)
	replicaDSN := os.Getenv("LOOM_TEST_REPLICA_DSN")
	if replicaDSN == "" {
		t.Skip("set LOOM_TEST_REPLICA_DSN to run the routing compatibility scenario")
	}

	logger := logging.NewWithWriter(logging.Config{Level: "error"}, os.Stderr)
	targets := make([]core.Target, 0, 2)
	for index, dsn := range []string{primaryDSN, replicaDSN} {
		parsed, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal("invalid compatibility database configuration")
		}

		name, role := "main", core.Primary
		if index == 1 {
			name, role = "read1", core.Replica
		}
		pool := core.NewPool(
			postgres.NewDialer(dsn, net.JoinHostPort(parsed.Host, fmt.Sprint(parsed.Port)), 0),
			core.PoolConfig{Name: name, MaxSize: 2, MaxWait: time.Second},
			logger,
		)
		t.Cleanup(func() { _ = pool.Close() })
		targets = append(targets, core.Target{Name: name, Role: role, Pool: pool})
	}

	router, err := core.NewRouter(core.RouterConfig{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	primaryParsed, err := pgx.ParseConfig(primaryDSN)
	if err != nil {
		t.Fatal(err)
	}

	adapter := postgres.NewAdapter(
		postgres.AdapterConfig{
			Router:                      router,
			Pool:                        targets[0].Pool,
			AllowUnauthenticatedClients: true,
			User:                        primaryParsed.User,
			Database:                    primaryParsed.Database,
		},
		logger,
	)
	records := make(chan core.QueryRecord, 32)
	server := core.NewServer(
		core.ServerConfig{Adapter: observingAdapter{
			Adapter: adapter,
			observe: func(record core.QueryRecord) { records <- record },
		}},
		logger,
	)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		stopCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = server.Shutdown(stopCtx)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	proxy := url.URL{
		Scheme:   "postgres",
		Host:     listener.Addr().String(),
		User:     url.User(primaryParsed.User),
		Path:     "/" + primaryParsed.Database,
		RawQuery: "sslmode=disable",
	}
	return proxy.String(), records
}

func takeCompatibilityRecord(t *testing.T, records <-chan core.QueryRecord) core.QueryRecord {
	t.Helper()
	select {
	case record := <-records:
		return record
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a query observation")
		return core.QueryRecord{}
	}
}

// TestCompatibilityRoutingAcrossDistinctEndpoints verifies simple reads use the
// replica target while transaction work stays pinned to the primary.
func TestCompatibilityRoutingAcrossDistinctEndpoints(t *testing.T) {
	dsn, records := startCompatibilityRoutingProxy(t)
	conn := client(t, dsn)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var number int
	if err := conn.QueryRow(
		ctx,
		"SELECT 42",
		pgx.QueryExecModeSimpleProtocol,
	).Scan(&number); err != nil || number != 42 {
		t.Fatalf("replica read failed: %v", err)
	}
	if record := takeCompatibilityRecord(t, records); record.Pool != "read1" {
		t.Fatalf("simple read was not routed to the replica: %+v", record)
	}

	for _, sql := range []string{"BEGIN", "SELECT 44", "ROLLBACK"} {
		if _, err := conn.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("%s failed: %v", sql, err)
		}
		if record := takeCompatibilityRecord(t, records); record.Pool != "main" {
			t.Fatalf("transaction statement %q was not pinned to primary: %+v", sql, record)
		}
	}
}

// TestCompatibilityCoreScenarios verifies the core proxy behavior against each
// supported PostgreSQL major version selected by the compatibility fixture.
func TestCompatibilityCoreScenarios(t *testing.T) {
	dsn := hardeningDSN(t)
	direct := client(t, dsn)

	var version string
	var versionNumber int
	if err := direct.QueryRow(
		t.Context(),
		"SELECT version(), current_setting('server_version_num')::int",
	).Scan(&version, &versionNumber); err != nil {
		t.Fatal(err)
	}
	t.Log("actual server:", version)

	if wanted := os.Getenv("LOOM_COMPAT_MAJOR"); wanted != "" {
		major, err := strconv.Atoi(wanted)
		if err != nil || versionNumber/10000 != major {
			t.Fatalf("wrong fixture major: %d, expected %s", versionNumber/10000, wanted)
		}
	}

	t.Run("basic_simple_and_extended", func(t *testing.T) {
		proxy, _ := startProxy(t, 2, 0)
		conn := client(t, proxy)
		for _, mode := range []pgx.QueryExecMode{
			pgx.QueryExecModeSimpleProtocol,
			pgx.QueryExecModeExec,
		} {
			var number int
			var text string
			if err := conn.QueryRow(
				t.Context(),
				"SELECT $1::int, $2::text",
				mode,
				42,
				"compatibility",
			).Scan(&number, &text); err != nil || number != 42 || text != "compatibility" {
				t.Fatalf("%s query: %v", fmt.Sprint(mode), err)
			}
		}
	})

	t.Run("transaction_pinning_and_cleanup", TestTransactionPinningAndDisconnect)
	t.Run("bounded_pool_load", TestPoolBoundUnderConcurrentLoad)

	if os.Getenv("LOOM_TEST_REPLICA_DSN") == "" {
		t.Run("routing_and_pinning", func(t *testing.T) {
			t.Skip("set LOOM_TEST_REPLICA_DSN to run the routing compatibility scenario")
		})
	} else {
		t.Run("routing_and_pinning", TestCompatibilityRoutingAcrossDistinctEndpoints)
	}
}
