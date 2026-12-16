//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/bench"
	"github.com/amirzre/loom/internal/logging"
)

func benchmarkOptions(t *testing.T, dsn, sql string) bench.Options {
	t.Helper()

	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid benchmark test DSN")
	}
	t.Setenv("PGSERVICE", "")
	t.Setenv("LOOM_BENCH_DSN", dsn)

	options := bench.DefaultOptions()
	options.Target = parsed.Host
	options.Duration = 100 * time.Millisecond
	options.Warmup = 0
	options.Concurrency = 2
	if sql != "" {
		options.QueryFile = filepath.Join(t.TempDir(), "query.sql")
		if err := os.WriteFile(options.QueryFile, []byte(sql), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return options
}

func runBenchmark(t *testing.T, options bench.Options) (bench.Result, string, error) {
	t.Helper()

	var logs bytes.Buffer
	runner, err := bench.Prepare(
		t.Context(),
		options,
		logging.NewWithWriter(logging.Config{}, &logs),
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runner.Run(t.Context())
	return result, logs.String(), err
}

func TestBenchmarkDirectAndThroughLoomDrainRows(t *testing.T) {
	proxy, direct := startProxy(t, 2, 0)
	for _, target := range []struct {
		name string
		dsn  string
	}{
		{"direct", direct},
		{"loom", proxy},
	} {
		t.Run(target.name, func(t *testing.T) {
			options := benchmarkOptions(t, target.dsn, "SELECT generate_series(1,1024)")
			options.Warmup = 20 * time.Millisecond
			result, _, err := runBenchmark(t, options)
			if err != nil ||
				result.Partial ||
				!result.Valid ||
				result.Successes <= 2 ||
				result.Failures != 0 ||
				result.SuccessLatency == nil {
				t.Fatalf("multi-row workload did not drain/reuse connections: %+v %v", result, err)
			}
		})
	}
}

func TestBenchmarkRealSQLFailuresAndFatalAbort(t *testing.T) {
	dsn := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN")
	}

	for _, testCase := range []struct {
		name  string
		sql   string
		fatal bool
	}{
		{"SQL error", "SELECT private_benchmark_secret", false},
		{"multiple statements", "SELECT 1; SELECT 2", false},
		{"timeout", "SELECT pg_sleep(2)", true},
		{"backend disappears", "SELECT pg_terminate_backend(pg_backend_pid())", true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			options := benchmarkOptions(t, dsn, testCase.sql)
			if testCase.name == "timeout" {
				options.QueryTimeout = 20 * time.Millisecond
			}

			result, logs, err := runBenchmark(t, options)
			if err == nil ||
				!result.Valid ||
				result.Successes != 0 ||
				result.SuccessLatency != nil ||
				result.Failures == 0 ||
				result.Partial != testCase.fatal {
				t.Fatalf("failure hidden: %+v %v", result, err)
			}
			if strings.Contains(
				fmt.Sprintf("%+v %#v", err, err)+logs,
				"private_benchmark_secret",
			) {
				t.Fatal("server SQL text escaped redaction")
			}
			if testCase.name == "backend disappears" && result.Errors.Connection == 0 {
				t.Fatal("connection loss not classified")
			}
			if testCase.name == "timeout" && result.Errors.Timeout == 0 {
				t.Fatal("timeout not classified")
			}
		})
	}
}

func TestBenchmarkTLSUsesActualTarget(t *testing.T) {
	dsn := os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN")
	}

	// Fixture verification mode/root certificate survive replacing the URL host.
	options := benchmarkOptions(t, dsn, "")
	result, _, err := runBenchmark(t, options)
	if err != nil || result.Successes == 0 {
		t.Fatal("verified TLS failed", err)
	}

	parsed, _ := url.Parse(dsn)
	options.Target = "127.0.0.2:" + parsed.Port()
	result, _, err = runBenchmark(t, options)
	if err == nil || result.Valid {
		t.Fatal("hostname mismatch accepted or measured")
	}
}

func TestBenchmarkCancellationClosesRealConnections(t *testing.T) {
	dsn := os.Getenv("LOOM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set LOOM_TEST_POSTGRES_DSN")
	}

	parsed, _ := url.Parse(dsn)
	query := parsed.Query()
	applicationName := fmt.Sprintf("bench_cleanup_%d", time.Now().UnixNano())
	query.Set("application_name", applicationName)
	parsed.RawQuery = query.Encode()

	options := benchmarkOptions(t, parsed.String(), "SELECT pg_sleep(2)")
	options.Duration = time.Second

	monitor := client(t, dsn)
	runner, err := bench.Prepare(
		t.Context(),
		options,
		logging.NewWithWriter(logging.Config{}, &bytes.Buffer{}),
	)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		result bench.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runner.Run(ctx)
		done <- outcome{result: result, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		var active int
		if err := monitor.QueryRow(
			t.Context(),
			"SELECT count(*) FROM pg_stat_activity WHERE application_name=$1 AND state='active'",
			applicationName,
		).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("benchmark workers never active")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case result := <-done:
		if result.err == nil || !result.result.Partial || result.result.Canceled != 2 {
			t.Fatalf("cancellation report %+v %v", result.result, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("benchmark did not join")
	}

	deadline = time.Now().Add(time.Second)
	for {
		var remaining int
		if err := monitor.QueryRow(
			t.Context(),
			"SELECT count(*) FROM pg_stat_activity WHERE application_name=$1",
			applicationName,
		).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("benchmark leaked real connections")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
