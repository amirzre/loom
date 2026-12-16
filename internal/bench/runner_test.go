package bench

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/logging"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeConnection struct {
	execute func(context.Context, string) error
	closed  atomic.Bool
}

func (c *fakeConnection) executeQuery(ctx context.Context, query string) error {
	return c.execute(ctx, query)
}

func (c *fakeConnection) isClosed() bool { return c.closed.Load() }

func (c *fakeConnection) close(context.Context) error {
	c.closed.Store(true)
	return nil
}

func testRunner(
	t *testing.T,
	options Options,
	dial func(context.Context) (connection, error),
) *Runner {
	t.Helper()

	runner, err := Prepare(context.Background(), options, logging.New(logging.Config{}))
	if err != nil {
		t.Fatal(err)
	}
	runner.dial = dial
	return runner
}

func runnerOptions(t *testing.T) Options {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("LOOM_BENCH_DSN", "postgres://bench@localhost/db?sslmode=disable")
	options := optionsForTest()
	options.Warmup = 0
	options.Concurrency = 2
	options.Duration = 100 * time.Millisecond
	return options
}

func TestRunnerConcurrentWorkersAndDrain(t *testing.T) {
	options := runnerOptions(t)
	var connected, executing atomic.Int32
	connections := make([]*fakeConnection, 2)
	var next atomic.Int32
	release := make(chan struct{})
	allExecuting := make(chan struct{})

	for i := range connections {
		connections[i] = &fakeConnection{execute: func(ctx context.Context, _ string) error {
			if connected.Load() != 2 {
				return errors.New("started before connections ready")
			}
			if executing.Add(1) == 2 {
				close(allExecuting)
			}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	}

	runner := testRunner(t, options, func(context.Context) (connection, error) {
		index := next.Add(1) - 1
		connected.Add(1)
		return connections[index], nil
	})

	done := make(chan struct{})
	var result Result
	var runErr error
	go func() {
		result, runErr = runner.Run(context.Background())
		close(done)
	}()

	select {
	case <-allExecuting:
	case <-time.After(time.Second):
		t.Fatal("workers did not run concurrently")
	}

	time.Sleep(150 * time.Millisecond)
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not join")
	}

	if runErr != nil ||
		!result.Valid ||
		result.Partial ||
		result.Successes != 2 ||
		result.ElapsedSeconds < 0.15 ||
		result.OperationsPerSecond > 14 {
		t.Fatalf("drain report: %+v err %v", result, runErr)
	}
	for _, conn := range connections {
		if !conn.closed.Load() {
			t.Fatal("connection leaked")
		}
	}
}

func TestRunnerSQLErrorsContinueWithoutSuccessPercentiles(t *testing.T) {
	options := runnerOptions(t)
	conn := &fakeConnection{execute: func(context.Context, string) error {
		return &pgconn.PgError{Code: "22012", Message: "private sql"}
	}}
	runner := testRunner(t, options, func(context.Context) (connection, error) {
		return conn, nil
	})

	result, err := runner.Run(context.Background())
	if err == nil ||
		!result.Valid ||
		result.Partial ||
		result.Failures < 2 ||
		result.Successes != 0 ||
		result.SuccessLatency != nil ||
		result.FailureLatency == nil ||
		result.Errors.SQL != result.Failures {
		t.Fatalf("SQL failures: %+v, %v", result, err)
	}
}

func TestRunnerFailureCancelsPeersAndJoins(t *testing.T) {
	for _, mode := range []string{"connection", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			options := runnerOptions(t)
			options.QueryTimeout = 25 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var entered atomic.Int32
			both := make(chan struct{})
			var exited atomic.Int32
			conn := &fakeConnection{execute: func(ctx context.Context, _ string) error {
				number := entered.Add(1)
				if number == 2 {
					close(both)
				}
				select {
				case <-both:
				case <-ctx.Done():
					exited.Add(1)
					return ctx.Err()
				}
				defer exited.Add(1)
				if number == 1 && mode == "connection" {
					return errors.New("lost socket password")
				}
				if number == 1 && mode == "cancel" {
					cancel()
				}
				<-ctx.Done()
				return ctx.Err()
			}}

			runner := testRunner(t, options, func(context.Context) (connection, error) {
				return conn, nil
			})
			result, err := runner.Run(ctx)
			if err == nil ||
				!result.Valid ||
				!result.Partial ||
				exited.Load() != 2 ||
				!conn.closed.Load() {
				t.Fatalf("abort not joined: %+v %v", result, err)
			}
			if mode == "cancel" && (!errors.Is(err, context.Canceled) || result.Canceled != 2) {
				t.Fatal("signal cancellation counted as failure")
			}
			if mode == "timeout" && result.Errors.Timeout == 0 {
				t.Fatal("operation timeout not classified")
			}
		})
	}
}

func TestRunnerSetupAndWarmupFailureHaveNoMeasurement(t *testing.T) {
	for _, phase := range []string{"setup", "warmup", "setup cancel", "warmup cancel"} {
		t.Run(phase, func(t *testing.T) {
			options := runnerOptions(t)
			if phase == "warmup" || phase == "warmup cancel" {
				options.Warmup = 10 * time.Millisecond
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var closed atomic.Int32
			conn := &fakeConnection{execute: func(ctx context.Context, _ string) error {
				if phase == "warmup cancel" {
					cancel()
					return ctx.Err()
				}
				return &pgconn.PgError{Code: "22012"}
			}}

			runner := testRunner(t, options, func(ctx context.Context) (connection, error) {
				if phase == "setup" {
					closed.Add(1)
					return nil, errors.New("connect failed")
				}
				if phase == "setup cancel" {
					cancel()
					return nil, ctx.Err()
				}
				return conn, nil
			})
			result, err := runner.Run(ctx)
			if err == nil || result.Valid {
				t.Fatalf("reported invalid measurement: %+v %v", result, err)
			}
			if phase == "warmup" || phase == "warmup cancel" {
				if !conn.closed.Load() {
					t.Fatal("warmup connection leaked")
				}
			}
		})
	}
}

func TestRunnerWarmupExcluded(t *testing.T) {
	options := runnerOptions(t)
	options.Concurrency = 1
	options.Warmup = 10 * time.Millisecond
	var calls atomic.Uint64
	conn := &fakeConnection{execute: func(ctx context.Context, _ string) error {
		number := calls.Add(1)
		if number == 1 {
			select {
			case <-time.After(30 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		time.Sleep(time.Millisecond)
		return nil
	}}
	runner := testRunner(t, options, func(context.Context) (connection, error) {
		return conn, nil
	})

	result, err := runner.Run(context.Background())
	if err != nil ||
		result.Successes+1 != calls.Load() ||
		result.SuccessLatency.MaxNS >= int64(30*time.Millisecond) {
		t.Fatalf("warmup leaked: %+v %v", result, err)
	}
}

func TestPrepareRejectsNilLoggerAndCanceledContext(t *testing.T) {
	options := runnerOptions(t)
	if _, err := Prepare(context.Background(), options, nil); err == nil {
		t.Fatal("accepted nil logger")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Prepare(
		ctx,
		options,
		logging.New(logging.Config{}),
	); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored canceled prepare")
	}
}

func TestRunnerFatalServerErrorCountsConnectionFailure(t *testing.T) {
	options := runnerOptions(t)
	options.Concurrency = 1
	conn := &fakeConnection{}
	conn.execute = func(context.Context, string) error {
		conn.closed.Store(true)
		return &pgconn.PgError{Severity: "FATAL", Code: "57P01"}
	}
	runner := testRunner(t, options, func(context.Context) (connection, error) {
		return conn, nil
	})

	result, err := runner.Run(context.Background())
	if err == nil ||
		!result.Partial ||
		result.Errors.Connection != 1 ||
		result.Errors.SQL != 0 {
		t.Fatalf("fatal server error misclassified: %+v %v", result, err)
	}
}

func TestRunnerSetupTimeoutKeepsItsClass(t *testing.T) {
	options := runnerOptions(t)
	options.ConnectTimeout = time.Millisecond
	runner := testRunner(t, options, func(ctx context.Context) (connection, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})

	_, err := runner.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("setup timeout classified as %s", errorClass(err))
	}
}
