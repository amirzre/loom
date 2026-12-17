package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
)

// defaultPoolSize mirrors core's documented default for pool.max_size: 0.
const defaultPoolSize = 10

// reloader applies the reloadable subset of a validated configuration to the
// running process. It owns no goroutines and is only called from the main
// goroutine, which also serialises graceful shutdown.
type reloader struct {
	events  *core.EventBus
	path    string
	logger  *slog.Logger
	level   *logging.Level
	pools   map[string]*core.Pool
	router  *core.Router
	metrics core.Metrics
	current *config.Config
}

// newReloader constructs a reloader from the already-applied startup state.
// A nil logger, level, or current config is a programmer error.
func newReloader(
	path string,
	logger *slog.Logger,
	level *logging.Level,
	pools map[string]*core.Pool,
	router *core.Router,
	metrics core.Metrics,
	current *config.Config,
) *reloader {
	if logger == nil || level == nil || current == nil {
		panic("loom: invalid reloader dependencies")
	}
	if metrics == nil {
		metrics = core.NoopMetrics{}
	}

	return &reloader{
		path:    path,
		logger:  logger,
		level:   level,
		pools:   pools,
		router:  router,
		metrics: metrics,
		current: current,
	}
}

// Reload re-reads path and applies reloadable changes. The whole file is
// validated before any value changes. Invalid files and restart-only changes
// leave the running configuration untouched and count as rejected.
func (r *reloader) Reload(ctx context.Context) error {
	next, err := config.LoadContext(ctx, r.path)
	if err != nil {
		r.metrics.Counter("loom_config_reload_total").With("rejected").Add(1)
		return safeReloadLoadError(err)
	}

	if fields := restartOnlyChanges(r.current, next); len(fields) > 0 {
		r.metrics.Counter("loom_config_reload_total").With("rejected").Add(1)
		return fmt.Errorf(
			"reload: configuration changes require a restart: %s",
			strings.Join(fields, ", "),
		)
	}

	applied, err := r.apply(ctx, next)
	if err != nil {
		r.metrics.Counter("loom_config_reload_total").With("rejected").Add(1)
		return err
	}

	r.current = next
	r.metrics.Counter("loom_config_reload_total").With("success").Add(1)
	r.logger.Info("configuration reloaded", "changed", applied)
	r.events.Publish(core.Event{Type: core.ConfigReloaded})
	return nil
}

// apply changes live values in a fixed order. Pools are resized first; a
// failure restores earlier pools and prevents policy or level application, so
// the accepted snapshot stays unchanged.
func (r *reloader) apply(ctx context.Context, next *config.Config) ([]string, error) {
	var applied []string

	oldSize := effectivePoolSize(r.current.Pool.MaxSize)
	newSize := effectivePoolSize(next.Pool.MaxSize)

	if oldSize != newSize {
		if err := r.resizePools(ctx, oldSize, newSize); err != nil {
			return nil, err
		}
		applied = append(applied, "pool.max_size")
	}

	if r.router != nil &&
		(r.current.Routing.NoHealthyReplicas != next.Routing.NoHealthyReplicas ||
			r.current.Routing.ReadAfterWrite != next.Routing.ReadAfterWrite) {
		r.router.SetPolicy(
			next.Routing.NoHealthyReplicas == "reject",
			next.Routing.ReadAfterWrite == "eventual",
		)
		applied = append(applied, "routing")
	}

	if effectiveLevel(r.current.Log.Level) != effectiveLevel(next.Log.Level) {
		if err := r.level.Set(next.Log.Level); err != nil {
			// config.Load validated the level; this is unreachable for a valid file.
			return nil, fmt.Errorf("reload: set log level: %w", err)
		}
		applied = append(applied, "log.level")
	}

	slices.Sort(applied)
	return applied, nil
}

// resizePools changes every configured pool. Surplus idle connections close
// immediately; checked-out connections retire on release. On failure, pools
// already resized in this attempt are restored outside the failed context.
func (r *reloader) resizePools(ctx context.Context, oldSize, newSize int) error {
	names := make([]string, 0, len(r.pools))
	for name := range r.pools {
		names = append(names, name)
	}
	slices.Sort(names)

	resized := make([]string, 0, len(names))
	for _, name := range names {
		// Resize can change capacity before returning a close error.
		resized = append(resized, name)

		if err := r.pools[name].Resize(ctx, newSize); err != nil {
			rollbackCtx := context.WithoutCancel(ctx)

			var rollback []error
			for _, previous := range resized {
				if rollbackErr := r.pools[previous].Resize(rollbackCtx, oldSize); rollbackErr != nil {
					rollback = append(rollback,
						fmt.Errorf("pool %q rollback: %w", previous, rollbackErr),
					)
				}
			}

			return fmt.Errorf(
				"reload: resize pool %q to %d: %w",
				name, newSize, errors.Join(append([]error{err}, rollback...)...),
			)
		}
	}
	return nil
}

// restartOnlyChanges lists fields that differ and cannot be applied to a
// running process. Routing, pool.max_size, and log.level are deliberately
// excluded. Only field names are returned, never values that may hold secrets.
func restartOnlyChanges(current, next *config.Config) []string {
	var fields []string

	changed := func(name string, different bool) {
		if different {
			fields = append(fields, name)
		}
	}

	changed("listen", current.Listen != next.Listen)
	changed("client_tls", !reflect.DeepEqual(current.ClientTLS, next.ClientTLS))
	changed("backend", !reflect.DeepEqual(current.Backend, next.Backend))
	changed("backends", !reflect.DeepEqual(current.Backends, next.Backends))
	changed("admin", !reflect.DeepEqual(current.Admin, next.Admin))
	changed("health", !reflect.DeepEqual(current.Health, next.Health))
	changed("webhooks", !reflect.DeepEqual(current.Webhooks, next.Webhooks))
	changed("cache", !reflect.DeepEqual(current.Cache, next.Cache))
	changed("queries", !reflect.DeepEqual(current.Queries, next.Queries))
	changed("log.format", effectiveFormat(current.Log.Format) != effectiveFormat(next.Log.Format))
	changed("proxy", !reflect.DeepEqual(current.Proxy, next.Proxy))
	changed("pool.enabled", current.Pool.Enabled != next.Pool.Enabled)
	changed("pool.allow_unauthenticated_clients",
		current.Pool.AllowUnauthenticatedClients != next.Pool.AllowUnauthenticatedClients,
	)
	changed("pool.max_wait", current.Pool.MaxWait != next.Pool.MaxWait)
	changed("pool.max_waiters", current.Pool.MaxWaiters != next.Pool.MaxWaiters)
	changed("pool.idle_in_transaction_timeout",
		current.Pool.IdleInTransactionTimeout != next.Pool.IdleInTransactionTimeout,
	)
	return fields
}

// effectivePoolSize mirrors core.NewPool's default for a zero max_size.
func effectivePoolSize(size int) int {
	if size == 0 {
		return defaultPoolSize
	}
	return size
}

// effectiveLevel treats an omitted level as the documented info default.
func effectiveLevel(level string) string {
	if strings.TrimSpace(level) == "" {
		return "info"
	}
	return strings.ToLower(level)
}

// effectiveFormat treats an omitted format as the documented json default.
func effectiveFormat(format string) string {
	if strings.TrimSpace(format) == "" {
		return string(logging.FormatJSON)
	}
	return strings.ToLower(format)
}

// safeReloadLoadError prefixes the shared configuration diagnostic for the
// reload path.
func safeReloadLoadError(err error) error {
	return fmt.Errorf("reload: %w", safeConfigLoadError(err))
}

// safeConfigLoadError rebuilds a configuration diagnostic from static field
// names and a trusted parser line number. YAML and validation errors can
// contain expanded secrets, so arbitrary causes are never rendered.
func safeConfigLoadError(err error) error {
	suffix := ""

	var parserError *yaml.TypeError
	if errors.As(err, &parserError) {
		for _, message := range parserError.Errors {
			var line int
			if _, scanErr := fmt.Sscanf(message, "line %d:", &line); scanErr == nil && line > 0 {
				suffix = fmt.Sprintf("; line %d", line)
				break
			}
		}
	} else {
		// Syntax errors are leaf parser errors. Inspect only their trusted
		// leading prefix, never arbitrary substrings of expanded values or
		// wrapper paths.
		leaf := err
		for errors.Unwrap(leaf) != nil {
			leaf = errors.Unwrap(leaf)
		}

		var line int
		if _, scanErr := fmt.Sscanf(leaf.Error(), "yaml: line %d:", &line); scanErr == nil && line > 0 {
			suffix = fmt.Sprintf("; line %d", line)
		}
	}

	known := []string{
		"listen", "client_tls", "backend", "backends", "admin", "health", "cache", "webhooks",
		"queries", "log.level", "log.format", "proxy", "pool", "metrics", "pprof", "tracing",
		"routing",
	}

	fields := make([]string, 0, len(known))
	for _, field := range known {
		if strings.Contains(err.Error(), field) {
			fields = append(fields, field)
		}
	}

	if len(fields) > 0 {
		return fmt.Errorf(
			"config: cannot read or validate configuration; check fields: %s%s",
			strings.Join(fields, ", "),
			suffix,
		)
	}
	return fmt.Errorf(
		"config: cannot read or validate configuration; "+
			"check regular file, YAML syntax, field types and environment references%s",
		suffix,
	)
}
