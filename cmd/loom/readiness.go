package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
)

// cmdReadiness implements `loom readiness -config <path>` using standard
// process streams.
func cmdReadiness(args []string) int {
	return runReadiness(context.Background(), args, os.Stderr)
}

// runReadiness is an exec probe: it authenticates and completes a real ping
// against the configured primary, rather than trusting a live process or a
// listening TCP port. Probe output stays static because driver and
// configuration errors may contain credentials.
func runReadiness(parent context.Context, args []string, diagnostic io.Writer) int {
	fs := flag.NewFlagSet("loom readiness", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	path := fs.String("config", "", "path to Loom configuration (required)")
	timeout := fs.Duration("timeout", 2*time.Second, "complete probe budget (1ms-30s)")

	fs.Usage = func() {
		_, _ = fmt.Fprintln(diagnostic, "Usage: loom readiness -config <path> [-timeout 2s]")
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		_, _ = fmt.Fprintln(diagnostic, "loom readiness: invalid flags")
		return 1
	}

	logger := logging.NewWithWriter(logging.Config{}, diagnostic)

	if fs.NArg() != 0 || *path == "" || *timeout < time.Millisecond || *timeout > 30*time.Second {
		logger.Error("readiness: config path and valid timeout required")
		return 1
	}

	ctx, cancel := context.WithTimeout(parent, *timeout)
	defer cancel()

	cfg, err := config.LoadContext(ctx, *path)
	if err != nil {
		logger.Error("readiness: configuration invalid")
		return 1
	}

	primary := cfg.PrimaryBackend()
	addr, err := primary.Addr()
	if err != nil {
		logger.Error("readiness: primary configuration invalid")
		return 1
	}

	dialer, err := postgres.NewDialerWithOptions(
		string(primary.DSN),
		addr,
		0,
		postgres.DialerOptions{Logger: logger},
	)
	if err != nil {
		logger.Error("readiness: primary TLS configuration invalid")
		return 1
	}

	if err := checkBackendReady(ctx, dialer); err != nil {
		logger.Error("readiness: primary authentication, query or transport failed")
		return 1
	}

	return 0
}

// checkBackendReady dials the primary, verifies it answers a ping, and always
// closes the connection it opened. Close failures are joined into the result
// so a probe cannot silently leak a backend.
func checkBackendReady(ctx context.Context, dialer core.BackendDialer) (result error) {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("readiness: canceled before dial: %w", err)
	}

	backend, err := dialer.Dial(ctx)
	if err != nil {
		return fmt.Errorf("readiness: dial primary: %w", err)
	}

	defer func() {
		if err := backend.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("readiness: close primary: %w", err))
		}
	}()

	if err := backend.Ping(ctx); err != nil {
		return fmt.Errorf("readiness: query primary: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("readiness: probe budget exceeded: %w", err)
	}

	return nil
}
