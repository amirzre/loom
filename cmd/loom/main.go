package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
)

// version is the build version string.
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

// run is the real entry point, separated from main so the exit code is
// deterministic and testable without calling os.Exit directly.
func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 1
	}

	switch args[0] {
	case "version":
		fmt.Printf("loom %s\n", version)
		return 0

	case "run":
		return cmdRun(args[1:])

	case "validate-config":
		return cmdValidateConfig(args[1:])

	default:
		fmt.Fprintf(os.Stderr, "loom: unknown subcommand %q\n\n", args[0])
		printUsage()
		return 1
	}
}

// cmdRun implements `loom run -config <path>`.
func cmdRun(args []string) int {
	fs := flag.NewFlagSet("loom run", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to YAML config file (required)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: loom run -config <path>")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "loom run: -config is required")
		fs.Usage()
		return 1
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "loom: %v\n", err)
		return 1
	}

	logger := logging.New(logging.Config{
		Level:  cfg.Log.Level,
		Format: logging.Format(cfg.Log.Format),
	})

	backendAddr, err := cfg.Backend.Addr()
	if err != nil {
		logger.Error("invalid backend address", "err", err)
		return 1
	}

	dialTimeout := cfg.Proxy.DialTimeout.Duration
	if dialTimeout == 0 {
		dialTimeout = 5 * time.Second
	}
	shutdownTimeout := cfg.Proxy.ShutdownTimeout.Duration
	if shutdownTimeout == 0 {
		shutdownTimeout = 30 * time.Second
	}

	adapter := postgres.NewAdapter(postgres.AdapterConfig{})

	srv := core.NewServer(core.ServerConfig{
		ListenAddr:      cfg.Listen,
		BackendAddr:     backendAddr,
		DialTimeout:     dialTimeout,
		ShutdownTimeout: shutdownTimeout,
		Adapter:         adapter,
	}, logger)

	logger.Info("loom starting", "version", version, "listen", cfg.Listen, "backend", backendAddr)

	serveErrC := make(chan error, 1)
	listenCtx, stopListening := context.WithCancel(context.Background())

	go func() { serveErrC <- srv.ListenAndServe(listenCtx) }()

	sigC := make(chan os.Signal, 2)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-serveErrC:
		stopListening()
		if err != nil {
			logger.Error("server exited unexpectedly", "err", err)
			return 1
		}
		return 0

	case sig := <-sigC:
		logger.Info("signal received, shutting down",
			"signal", sig,
			"shutdown_timeout", shutdownTimeout,
		)
		stopListening()
	}

	shutCtx, cancelShut := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShut()

	go func() {
		select {
		case sig := <-sigC:
			logger.Warn("second signal received, forcing immediate shutdown", "signal", sig)
			cancelShut()
		case <-shutCtx.Done():
		}
	}()

	if err := srv.Shutdown(shutCtx); err != nil {
		logger.Warn("shutdown did not complete cleanly", "err", err)
	}

	logger.Info("loom stopped")
	return 0
}

// cmdValidateConfig implements `loom validate-config -config <path>`.
func cmdValidateConfig(args []string) int {
	fs := flag.NewFlagSet("loom validate-config", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to YAML config file (required)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: loom validate-config -config <path>")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "loom validate-config: -config is required")
		fs.Usage()
		return 1
	}

	if _, err := config.Load(*configPath); err != nil {
		fmt.Fprintf(os.Stderr, "loom: config invalid: %v\n", err)
		return 1
	}

	fmt.Println("config OK")
	return 0
}

// printUsage prints the top-level usage message to stderr.
func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage: loom <subcommand> [flags]

Subcommands:
  run              -config <path>   Start the proxy
  validate-config  -config <path>   Validate config file and exit
  version                           Print version and exit`)
}
