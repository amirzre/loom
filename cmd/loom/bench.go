package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/amirzre/loom/internal/bench"
	"github.com/amirzre/loom/internal/logging"
)

// benchSignal carries the triggering OS signal as a context cancellation cause.
type benchSignal struct {
	signal syscall.Signal
}

// Error returns a fixed message; the signal number is in the exit code.
func (s benchSignal) Error() string {
	return "benchmark interrupted"
}

// cmdBench runs the benchmark subcommand, translating SIGINT/SIGTERM into
// cancellation causes so the process exits with the conventional 128+signal
// status.
func cmdBench(args []string) int {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)

	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case received := <-signals:
			cancel(benchSignal{signal: received.(syscall.Signal)})
		case <-ctx.Done():
		}
	}()
	defer func() {
		signal.Stop(signals)
		cancel(nil)
		<-done
	}()

	return runBench(ctx, args, os.Stdout, os.Stderr)
}

// runBench parses flags, prepares the runner and writes the report to out.
// Diagnostics go to diagnostic so structured logs never contaminate the report.
func runBench(ctx context.Context, args []string, out, diagnostic io.Writer) int {
	options := bench.DefaultOptions()
	format := "text"

	flags := flag.NewFlagSet("loom bench", flag.ContinueOnError)
	// Flag's default parse errors echo argument values, which may contain secrets.
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.Target, "target", "", "required single host:port (bracket IPv6)")
	flags.StringVar(
		&options.DSNEnv,
		"dsn-env",
		options.DSNEnv,
		"environment variable containing PostgreSQL URL and credentials",
	)
	flags.IntVar(&options.Concurrency, "concurrency", options.Concurrency, "persistent concurrent workers (1–256)")
	flags.DurationVar(&options.Duration, "duration", options.Duration, "measurement admission window (100ms–1h)")
	flags.DurationVar(&options.Warmup, "warmup", options.Warmup, "excluded warm-up window (0–1m)")
	flags.DurationVar(
		&options.ConnectTimeout,
		"connect-timeout",
		options.ConnectTimeout,
		"per-connection setup timeout (1ms–1m)",
	)
	flags.DurationVar(
		&options.QueryTimeout,
		"query-timeout",
		options.QueryTimeout,
		"per-operation timeout including complete response (1ms–1m)",
	)
	flags.StringVar(&options.QueryFile, "query-file", "", "regular SQL file <=1MiB; default SELECT 1")
	flags.StringVar(&format, "format", format, "report format: text or json")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(
			diagnostic,
			"Usage: loom bench -target <host:port> [flags]\n"+
				"Credentials: LOOM_BENCH_DSN (or -dsn-env); TLS defaults to verify-full.",
		)
		flags.SetOutput(diagnostic)
		flags.PrintDefaults()
		flags.SetOutput(io.Discard)
	}

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintln(diagnostic, "loom bench: invalid flags; use -help")
		return 1
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(
			diagnostic,
			"loom bench: positional arguments are not supported; use -help",
		)
		return 1
	}
	if format != "text" && format != "json" {
		_, _ = fmt.Fprintln(diagnostic, "loom bench: format must be text or json")
		return 1
	}

	logger := logging.NewWithWriter(logging.Config{}, diagnostic)

	runner, err := bench.Prepare(ctx, options, logger)
	if err != nil {
		logger.Error("benchmark configuration failed", "err", err)
		return benchExitCode(ctx, err)
	}

	result, runErr := runner.Run(ctx)
	if result.Valid {
		if err = bench.WriteReport(out, format, result); err != nil {
			logger.Error("benchmark report failed", "err", err)
			return benchExitCode(ctx, err)
		}
	}
	return benchExitCode(ctx, runErr)
}

// benchExitCode maps cancellation causes and ordinary errors to process exit
// codes. Signal-induced cancellation returns 128 + signal number.
func benchExitCode(ctx context.Context, err error) int {
	var signalCause benchSignal
	if errors.As(context.Cause(ctx), &signalCause) {
		return 128 + int(signalCause.signal)
	}
	if err != nil {
		return 1
	}
	return 0
}
