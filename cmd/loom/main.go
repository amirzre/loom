package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/amirzre/loom/internal/api"
	"github.com/amirzre/loom/internal/auth"
	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/dashboard"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/metrics"
	"github.com/amirzre/loom/internal/postgres"
	"github.com/amirzre/loom/internal/webhook"
)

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
	case "hash-admin-token":
		if len(args) != 1 {
			return 1
		}
		if err := auth.HashToken(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "loom: token hashing failed; supply one 1-72 byte token on stdin")
			return 1
		}
		return 0

	case "version":
		if err := writeVersion(
			os.Stdout,
			currentBuildIdentity(),
			runtime.Version(),
			runtime.GOOS+"/"+runtime.GOARCH,
		); err != nil {
			fmt.Fprintln(os.Stderr, "loom: version output failed")
			return 1
		}
		return 0
	case "readiness":
		return cmdReadiness(args[1:])
	case "bench":
		return cmdBench(args[1:])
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

	build := currentBuildIdentity()

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "loom: %v\n", safeConfigLoadError(err))
		return 1
	}

	logger, logLevel := logging.NewWithLevel(logging.Config{
		Level:  cfg.Log.Level,
		Format: logging.Format(cfg.Log.Format),
	})

	names := []string{"primary"}
	if len(cfg.Backends) > 0 {
		names = nil
		for _, target := range cfg.Backends {
			names = append(names, target.Name)
		}
	}
	registry, registryErr := metrics.NewWithTargets(logger, names)
	if registryErr != nil {
		logger.Error("metrics target configuration invalid")
		return 1
	}

	var events *core.EventBus
	if len(cfg.Webhooks.Endpoints) > 0 {
		events = core.NewEventBus(registry)
		dispatcher, deliveryErr := webhook.Start(
			context.Background(), events, cfg.Webhooks.Delivery(), registry, logger,
		)
		if deliveryErr != nil {
			logger.Error("webhook initialization failed", "err", deliveryErr)
			return 1
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := dispatcher.Close(ctx); err != nil {
				logger.Warn("webhook shutdown timed out")
			}
		}()
	}

	primaryBackend := cfg.PrimaryBackend()
	backendAddr, err := primaryBackend.Addr()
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

	adapterCfg := postgres.AdapterConfig{
		Metrics:           registry,
		CaptureParameters: cfg.Queries.CaptureParameters,
		BackendAddr:       backendAddr,
		DialTimeout:       dialTimeout,
	}

	// Validate TLS material before any listener starts so bad certificates fail
	// fast instead of during client handshakes.
	if cfg.ClientTLS.CertFile != "" {
		adapterCfg.ClientTLS, err = postgres.LoadServerTLS(cfg.ClientTLS.CertFile, cfg.ClientTLS.KeyFile)
		if err != nil {
			logger.Error("client TLS configuration invalid", "err", err)
			return 1
		}
		adapterCfg.AllowPlaintext = cfg.ClientTLS.AllowPlaintext
	}

	// Direct relay negotiates upstream TLS inside the adapter; pooled mode freezes
	// each target's TLS policy into its dialer below.
	if !cfg.Pool.Enabled {
		adapterCfg.BackendTLS, err = postgres.LoadBackendTLS(string(primaryBackend.DSN))
		if err != nil {
			logger.Error("backend TLS configuration invalid", "err", err)
			return 1
		}
	}

	var pool *core.Pool
	var router *core.Router
	var ownedPools []*core.Pool
	poolsByName := make(map[string]*core.Pool)

	defer func() {
		for _, owned := range ownedPools {
			if err := owned.Close(); err != nil {
				logger.Warn("pool close failed")
			}
		}
	}()

	if cfg.Pool.Enabled {
		configured := cfg.Backends
		if len(configured) == 0 {
			configured = []config.TargetConfig{{
				Name: "primary",
				Role: "primary",
				DSN:  primaryBackend.DSN,
			}}
		}

		targets := make([]core.Target, 0, len(configured))
		for _, target := range configured {
			address, addressErr := (&config.BackendConfig{DSN: target.DSN}).Addr()
			if addressErr != nil {
				logger.Error("invalid target address", "target", target.Name)
				return 1
			}

			// Snapshot each target's TLS policy before the pool starts; a later
			// certificate replacement requires a restart.
			dialer, tlsErr := postgres.NewDialerWithOptions(
				string(target.DSN), address, 0,
				postgres.DialerOptions{Metrics: registry, Logger: logger},
			)
			if tlsErr != nil {
				logger.Error("backend TLS configuration invalid", "target", target.Name, "err", tlsErr)
				return 1
			}

			targetPool := core.NewPool(
				dialer,
				core.PoolConfig{
					Name:             target.Name,
					MaxSize:          cfg.Pool.MaxSize,
					MaxWait:          cfg.Pool.MaxWait.Duration,
					MaxWaiters:       cfg.Pool.MaxWaiters,
					OperationTimeout: dialTimeout,
					Metrics:          registry,
				},
				logger,
			)

			ownedPools = append(ownedPools, targetPool)
			poolsByName[target.Name] = targetPool
			targets = append(targets, core.Target{
				Name: target.Name,
				Role: core.Role(target.Role),
				Pool: targetPool,
			})

			if target.Role == "primary" {
				pool = targetPool
			}
		}

		if len(cfg.Backends) > 0 {
			router, err = core.NewRouter(core.RouterConfig{
				Targets:           targets,
				RejectUnavailable: cfg.Routing.NoHealthyReplicas == "reject",
				EventualReads:     cfg.Routing.ReadAfterWrite == "eventual",
			})
			if err != nil {
				logger.Error("router initialization failed", "err", err)
				return 1
			}
		}

		identity, parseErr := url.Parse(string(primaryBackend.DSN))
		if parseErr != nil {
			logger.Error("invalid backend DSN")
			return 1
		}

		adapterCfg.Pool = pool
		adapterCfg.Router = router

		if v := cfg.Cache; v.Enabled {
			policy, policyErr := postgres.NewCachePolicy(
				v.AllowTables, v.DenyTables, v.AllowPatterns, v.DenyPatterns,
			)
			if policyErr != nil {
				logger.Error("invalid cache policy", "err", policyErr)
				return 1
			}

			store := core.NewMemoryCache(
				v.TTL.Duration, v.MaxEntries, v.MaxBytes, v.MaxEntryBytes, registry,
			)
			adapterCfg.Cache = postgres.NewResultCache(store, policy, v.MaxBytes, v.MaxEntryBytes)
			logger.Info("query result cache enabled",
				"ttl", v.TTL.Duration,
				"max_entries", v.MaxEntries,
				"max_bytes", v.MaxBytes,
			)
		}

		password, passwordOK := identity.User.Password()
		if !passwordOK || password == "" {
			logger.Error("pooled backend DSN requires a password for client authentication")
			return 1
		}
		adapterCfg.User = identity.User.Username()
		adapterCfg.Database = identity.Path[1:]
		adapterCfg.Password = password
		adapterCfg.Session = core.SessionConfig{
			IdleInTransactionTimeout: cfg.Pool.IdleInTransactionTimeout.Duration,
		}
		logger.Info("pooled client authentication enabled",
			"user", adapterCfg.User,
			"database", adapterCfg.Database,
		)
	}

	adapter := postgres.NewAdapter(adapterCfg, logger)

	// The health owner starts before listeners and is joined before pool teardown.
	healthRouter := router
	if pool != nil {
		if healthRouter == nil {
			healthRouter, err = core.NewRouter(core.RouterConfig{
				Targets: []core.Target{{Name: "primary", Role: core.Primary, Pool: pool}},
			})
			if err != nil {
				logger.Error("health router initialization failed", "err", err)
				return 1
			}
		}

		manager, healthErr := core.NewHealthManager(
			healthRouter,
			core.HealthConfig{
				Events:            events,
				Interval:          cfg.Health.Interval.Duration,
				Timeout:           cfg.Health.Timeout.Duration,
				RecoverySuccesses: cfg.Health.RecoverySuccesses,
			},
			logger,
		)
		if healthErr != nil {
			logger.Error("health manager initialization failed", "err", healthErr)
			return 1
		}
		if healthErr = manager.Start(context.Background()); healthErr != nil {
			logger.Error("health manager startup failed", "err", healthErr)
			return 1
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := manager.Close(ctx); err != nil {
				logger.Warn("health manager shutdown timed out")
			}
		}()
	}

	configReloader := newReloader(*configPath, logger, logLevel, poolsByName, router, registry, cfg)
	configReloader.events = events

	monitor, err := core.NewQueryMonitor(core.QueryMonitorConfig{
		Events:            events,
		Metrics:           registry,
		HistorySize:       cfg.Queries.HistorySize,
		CaptureParameters: cfg.Queries.CaptureParameters,
		SlowThreshold:     cfg.Queries.SlowThreshold.Duration,
		AnomalyMultiplier: cfg.Queries.AnomalyMultiplier,
		MinSamples:        cfg.Queries.MinSamples,
		Window:            cfg.Queries.Window,
		MaxKeys:           cfg.Queries.MaxKeys,
	})
	if err != nil {
		logger.Error("query monitor configuration invalid", "err", err)
		return 1
	}

	srv := core.NewServer(core.ServerConfig{
		Metrics:         registry,
		QueryMonitor:    monitor,
		ListenAddr:      cfg.Listen,
		BackendAddr:     backendAddr,
		DialTimeout:     dialTimeout,
		ShutdownTimeout: shutdownTimeout,
		Adapter:         adapter,
	}, logger)

	var admin *api.Server
	var adminErrC <-chan struct{}
	if cfg.Admin.Enabled {
		var verifier *auth.Store
		if cfg.Admin.CredentialsFile != "" {
			verifier, err = auth.LoadFile(cfg.Admin.CredentialsFile)
		} else {
			verifier, err = auth.New(string(cfg.Admin.TokenHash))
		}
		if err != nil {
			logger.Error("admin credentials invalid")
			return 1
		}

		handler, err := api.New(api.Config{
			Dashboard:      dashboard.Handler(),
			Version:        build.Version,
			Server:         srv,
			Pool:           pool,
			Router:         healthRouter,
			Monitor:        monitor,
			Auth:           verifier,
			MetricsHandler: registry.Handler(),
			Metrics:        registry,
		}, logger)
		if err != nil {
			logger.Error("admin API initialization failed", "err", err)
			return 1
		}

		if cfg.Admin.AllowInsecureLocalHTTP {
			admin, err = api.Start(cfg.Admin.Listen, handler, logger)
		} else {
			admin, err = api.StartTLS(
				cfg.Admin.Listen,
				handler,
				logger,
				cfg.Admin.TLSCertFile,
				cfg.Admin.TLSKeyFile,
			)
		}
		if err != nil {
			logger.Error("admin API listener failed", "err", err)
			return 1
		}
		adminErrC = admin.Done()

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := handler.Shutdown(ctx); err != nil {
				logger.Warn("admin query stream shutdown did not complete cleanly", "err", err)
			}
			if err := admin.Shutdown(ctx); err != nil {
				logger.Warn("admin API shutdown did not complete cleanly", "err", err)
			}
		}()
	}

	logger.Info("loom starting",
		"version", build.Version,
		"commit", build.Commit,
		"build_date", build.Date,
		"listen", cfg.Listen,
		"backend", backendAddr,
	)

	serveErrC := make(chan error, 1)

	listenCtx, stopListening := context.WithCancel(context.Background())
	defer stopListening()

	go func() { serveErrC <- srv.ListenAndServe(listenCtx) }()

	sigC := make(chan os.Signal, 2)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigC)

	// SIGHUP reloads the config file; one buffered slot coalesces duplicates.
	reloadC := make(chan os.Signal, 1)
	signal.Notify(reloadC, syscall.SIGHUP)
	defer signal.Stop(reloadC)

serving:
	for {
		select {
		case err := <-serveErrC:
			stopListening()
			drainCtx, cancelDrain := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancelDrain()
			if shutdownErr := srv.Shutdown(drainCtx); shutdownErr != nil {
				logger.Warn("shutdown did not complete cleanly", "err", shutdownErr)
			}
			if err != nil {
				logger.Error("server exited unexpectedly", "err", err)
				return 1
			}
			return 0

		case <-adminErrC:
			logger.Error("admin API exited unexpectedly", "err", admin.Err())
			stopListening()

			drainCtx, cancelDrain := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancelDrain()
			if shutdownErr := srv.Shutdown(drainCtx); shutdownErr != nil {
				logger.Warn("shutdown did not complete cleanly", "err", shutdownErr)
			}
			return 1

		case sig := <-sigC:
			logger.Info("signal received, shutting down",
				"signal", sig,
				"shutdown_timeout", shutdownTimeout,
			)
			stopListening()
			break serving

		case <-reloadC:
			reloadCtx, cancelReload := context.WithTimeout(context.Background(), 5*time.Second)
			reloadErr := configReloader.Reload(reloadCtx)
			cancelReload()
			if reloadErr != nil {
				logger.Error("configuration reload rejected", "err", reloadErr)
			}
		}
	}

	shutCtx, cancelShut := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShut()

	signalDone := make(chan struct{})
	go func() {
		defer close(signalDone)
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

	cancelShut()
	<-signalDone
	if err := <-serveErrC; err != nil {
		logger.Error("server exited during shutdown", "err", err)
		return 1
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
		fmt.Fprintf(os.Stderr, "loom: config invalid: %v\n", safeConfigLoadError(err))
		return 1
	}

	fmt.Println("config OK")
	return 0
}

// printUsage prints the top-level usage message to stderr.
func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage: loom <subcommand> [flags]

Subcommands:
  readiness        -config <path>   Authenticate and SELECT 1 on the primary
  bench            -target <host:port>  Measure direct/PostgreSQL or Loom latency
  run              -config <path>   Start the proxy
  validate-config  -config <path>   Validate config file and exit
  hash-admin-token                  Read one token from stdin; write bcrypt hash
  version                           Print version and exit`)
}
