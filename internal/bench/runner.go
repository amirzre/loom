package bench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// connection is the per-worker backend abstraction used by the runner.
type connection interface {
	executeQuery(context.Context, string) error
	isClosed() bool
	close(context.Context) error
}

// Runner freezes a validated workload and owns every worker started by Run.
// It must not be logged by reflection: its SQL and dial closure are private.
type Runner struct {
	options Options
	query   string
	logger  *slog.Logger
	dial    func(context.Context) (connection, error)
}

// Format redacts the frozen workload and credentials for all formatting verbs.
func (r *Runner) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[REDACTED benchmark runner]")
}

// LogValue structurally redacts the frozen workload.
func (r *Runner) LogValue() slog.Value {
	return slog.StringValue("[REDACTED benchmark runner]")
}

// Prepare validates all options and freezes SQL and environment configuration.
// It opens no network connections. logger must be constructed by
// internal/logging.
func Prepare(ctx context.Context, options Options, logger *slog.Logger) (*Runner, error) {
	if logger == nil {
		return nil, safeError("logger required", "configuration", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, safeError("prepare canceled", "canceled", err)
	}
	if err := options.validate(); err != nil {
		return nil, err
	}

	config, err := connectionConfig(options.Target, os.Getenv(options.DSNEnv))
	if err != nil {
		return nil, err
	}
	query, err := readQuery(ctx, options.QueryFile)
	if err != nil {
		return nil, err
	}

	return &Runner{
		options: options,
		query:   query,
		logger:  logger,
		dial: func(ctx context.Context) (connection, error) {
			return connectPostgres(ctx, config.Copy())
		},
	}, nil
}

// ErrorCounts groups completed failures without leaking server messages.
type ErrorCounts struct {
	SQL        uint64 `json:"sql"`
	Timeout    uint64 `json:"timeout"`
	Connection uint64 `json:"connection"`
}

// Result is one completed or explicitly partial measurement. Durations are
// seconds; latency fields are nanoseconds. A nil latency means there were no
// samples of that kind.
type Result struct {
	Valid           bool    `json:"valid"`
	Partial         bool    `json:"partial"`
	Target          string  `json:"target"`
	Concurrency     int     `json:"concurrency"`
	DurationSeconds float64 `json:"duration_seconds"`
	WarmupSeconds   float64 `json:"warmup_seconds"`

	// ElapsedSeconds includes the workers' drain time after the admission
	// window closes.
	ElapsedSeconds float64 `json:"elapsed_seconds"`

	Successes           uint64      `json:"successes"`
	Failures            uint64      `json:"failures"`
	Canceled            uint64      `json:"canceled"`
	OperationsPerSecond float64     `json:"operations_per_second"`
	Errors              ErrorCounts `json:"errors"`
	SuccessLatency      *Latency    `json:"success_latency"`
	FailureLatency      *Latency    `json:"failure_latency"`
}

// workerStats holds one worker's histogram samples and classification counts.
type workerStats struct {
	success  histogram
	failure  histogram
	errors   ErrorCounts
	canceled uint64
	end      time.Time
}

// Run establishes every connection, warms up, measures, closes and joins all
// owned work before returning. SQL failures return a valid report and a non-nil
// error; interrupted or fatal measurements are marked Partial. Setup failures
// have no valid result.
func (r *Runner) Run(ctx context.Context) (result Result, err error) {
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	conns := make([]connection, r.options.Concurrency)
	defer func() {
		var wg sync.WaitGroup
		var closeOnce sync.Once
		for _, conn := range conns {
			if conn == nil {
				continue
			}
			wg.Go(func() {
				closeCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
				defer stop()
				if closeErr := conn.close(closeCtx); closeErr != nil {
					closeOnce.Do(func() {
						if err == nil {
							err = safeError("close connection failed", "connection", closeErr)
							result.Partial = result.Valid
						}
					})
				}
			})
		}
		wg.Wait()

		if err != nil {
			r.logger.Warn("benchmark failed", "err", err)
		} else {
			r.logger.Info(
				"benchmark completed",
				"successes", result.Successes,
				"elapsed_seconds", result.ElapsedSeconds,
			)
		}
	}()

	r.logger.Info(
		"benchmark starting",
		"concurrency", r.options.Concurrency,
		"duration_seconds", r.options.Duration.Seconds(),
	)

	var setup sync.WaitGroup
	for i := range conns {
		setup.Go(func() {
			dialCtx, stop := context.WithTimeout(runCtx, r.options.ConnectTimeout)
			defer stop()
			conn, dialErr := r.dial(dialCtx)
			conns[i] = conn
			if dialErr != nil {
				cancel(safeError("connect failed", errorClass(dialErr), dialErr))
			}
		})
	}
	setup.Wait()
	if cause := context.Cause(runCtx); cause != nil {
		return result, safeError("setup failed", errorClass(cause), cause)
	}

	if r.options.Warmup > 0 {
		_, _, cause := r.phase(runCtx, cancel, conns, r.options.Warmup, true)
		if cause != nil {
			return result, safeError("warmup failed", errorClass(cause), cause)
		}
	}
	if cause := context.Cause(runCtx); cause != nil {
		return result, safeError("measurement canceled", "canceled", cause)
	}

	stats, elapsed, cause := r.phase(runCtx, cancel, conns, r.options.Duration, false)
	result = Result{
		Valid:           true,
		Partial:         cause != nil,
		Target:          r.options.Target,
		Concurrency:     r.options.Concurrency,
		DurationSeconds: r.options.Duration.Seconds(),
		WarmupSeconds:   r.options.Warmup.Seconds(),
		ElapsedSeconds:  elapsed.Seconds(),
	}

	var success, failure histogram
	for i := range stats {
		worker := &stats[i]
		success.merge(&worker.success)
		failure.merge(&worker.failure)
		result.Canceled += worker.canceled
		result.Errors.SQL += worker.errors.SQL
		result.Errors.Timeout += worker.errors.Timeout
		result.Errors.Connection += worker.errors.Connection
	}
	result.Successes = success.count
	result.Failures = failure.count
	result.SuccessLatency = success.summary()
	result.FailureLatency = failure.summary()
	if elapsed > 0 {
		result.OperationsPerSecond = float64(result.Successes) / elapsed.Seconds()
	}

	if cause != nil {
		return result, safeError("measurement aborted", errorClass(cause), cause)
	}
	if result.Failures > 0 {
		return result, safeError("measurement contains failures", "sql", nil)
	}
	return result, nil
}

// phase runs one bounded, synchronized workload window over all connections.
func (r *Runner) phase(
	ctx context.Context,
	cancel context.CancelCauseFunc,
	conns []connection,
	duration time.Duration,
	warmup bool,
) ([]workerStats, time.Duration, error) {
	stats := make([]workerStats, len(conns))
	var ready, workers sync.WaitGroup
	gate := make(chan struct{})
	var start, end time.Time

	ready.Add(len(conns))
	for i, conn := range conns {
		workers.Go(func() {
			ready.Done()
			<-gate

			worker := &stats[i]
			worker.end = start
			for ctx.Err() == nil && time.Now().Before(end) {
				opCtx, stop := context.WithTimeout(ctx, r.options.QueryTimeout)
				began := time.Now()
				queryErr := conn.executeQuery(opCtx, r.query)
				finished := time.Now()
				opErr := opCtx.Err()
				stop()
				worker.end = finished

				if queryErr == nil {
					worker.success.record(finished.Sub(began))
					continue
				}
				if ctx.Err() != nil {
					worker.canceled++
					break
				}

				class := errorClass(queryErr)
				if errors.Is(opErr, context.DeadlineExceeded) {
					class = "timeout"
				} else if conn.isClosed() {
					class = "connection"
				}
				worker.failure.record(finished.Sub(began))
				switch class {
				case "sql":
					worker.errors.SQL++
				case "timeout":
					worker.errors.Timeout++
				default:
					worker.errors.Connection++
				}

				if warmup || class != "sql" || conn.isClosed() {
					cancel(safeError("operation failed", class, queryErr))
					break
				}
			}
		})
	}

	ready.Wait()
	start = time.Now()
	end = start.Add(duration)
	close(gate)
	workers.Wait()

	last := start
	for i := range stats {
		if stats[i].end.After(last) {
			last = stats[i].end
		}
	}
	return stats, last.Sub(start), context.Cause(ctx)
}

// errorClass maps an execution error to a bounded, non-sensitive category.
func errorClass(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) {
		return "timeout"
	}
	var safe *Error
	if errors.As(err, &safe) {
		return safe.class
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "sql"
	}
	return "connection"
}
