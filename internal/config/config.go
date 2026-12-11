package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"go.yaml.in/yaml/v3"
)

// reEnvVar matches ${VAR_NAME} placeholders in the config file.
var reEnvVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Duration is a [time.Duration] that unmarshals from a human-readable YAML
// string such as "30s", "5m", "1h30m". It satisfies [yaml.Unmarshaler].
type Duration struct{ time.Duration }

// UnmarshalYAML implements [yaml.Unmarshaler] for Duration.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	parsed, err := time.ParseDuration(value.Value)
	if err != nil {
		return fmt.Errorf("config: invalid duration %q: %w", value.Value, err)
	}
	d.Duration = parsed
	return nil
}

// BackendConfig holds connection settings for a single upstream database.
type BackendConfig struct {
	// DSN is the PostgreSQL connection string
	DSN logging.Secret `yaml:"dsn"`
}

// LogValue structurally redacts backend credentials when the entire config is logged.
func (b BackendConfig) LogValue() slog.Value { return slog.GroupValue(slog.Any("dsn", b.DSN)) }

// Addr parses the DSN and returns the backend's TCP address as "host:port".
func (b *BackendConfig) Addr() (string, error) {
	u, err := url.Parse(string(b.DSN))
	if err != nil {
		return "", fmt.Errorf("config: invalid backend DSN URL")
	}

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	if host == "" {
		return "", fmt.Errorf("config: backend DSN missing host")
	}
	return net.JoinHostPort(host, port), nil
}

// ProxyConfig holds tunables for the proxy server itself.
type ProxyConfig struct {
	// ShutdownTimeout is how long Loom waits for in-flight client connections
	// to finish naturally before force-closing them on SIGTERM.
	// Defaults to 30s when zero or omitted.
	ShutdownTimeout Duration `yaml:"shutdown_timeout"`
	// DialTimeout is the maximum time to spend connecting to the backend
	// for each new client connection. Defaults to 5s when zero or omitted.
	DialTimeout Duration `yaml:"dial_timeout"`
}

// LogConfig controls structured log output.
type LogConfig struct {
	// Level is the minimum log level: debug | info | warn | error.
	// Defaults to "info".
	Level string `yaml:"level"`
	// Format controls the output format: json (default) or text.
	Format string `yaml:"format"`
}

// PoolConfig controls opt-in transaction pooling for one fixed backend identity.
type PoolConfig struct {
	// Enabled enables transaction pooling; false preserves backend-authenticated relay.
	Enabled bool `yaml:"enabled"`
	// AllowUnauthenticatedClients explicitly disables client auth for pooled mode.
	// False is the default; enabling pooling without this opt-out is rejected.
	AllowUnauthenticatedClients bool `yaml:"allow_unauthenticated_clients"`
	// MaxSize bounds established and dialing connections; zero defaults to 10.
	MaxSize int `yaml:"max_size"`
	// MaxWait bounds an acquisition. Zero rejects immediately if exhausted.
	MaxWait Duration `yaml:"max_wait"`
	// MaxWaiters bounds waiting callers; zero defaults to 128.
	MaxWaiters int `yaml:"max_waiters"`
	// IdleInTransactionTimeout bounds idle open transactions; zero disables it.
	IdleInTransactionTimeout Duration `yaml:"idle_in_transaction_timeout"`
}

// QueryInsightsConfig controls bounded backend-latency classification.
type QueryInsightsConfig struct {
	// HistorySize defaults to 1000 retained observations and must be in
	// [1,10000].
	HistorySize int `yaml:"history_size"`

	// CaptureParameters defaults to false. Opt-in history values are capped to
	// 32 parameters and 4096 bytes total.
	CaptureParameters bool `yaml:"capture_parameters"`

	// SlowThreshold defaults to 1s; only backend duration is compared.
	SlowThreshold Duration `yaml:"slow_threshold"`
	// AnomalyMultiplier defaults to 3 and must be finite, greater than 1, and at
	// most 1000.
	AnomalyMultiplier float64 `yaml:"anomaly_multiplier"`
	// MinSamples defaults to 20 prior successful samples, at most Window.
	MinSamples int `yaml:"min_samples"`
	// Window defaults to 128 recent samples and is bounded to 1024.
	Window int `yaml:"window"`
	// MaxKeys defaults to 4096 backend/fingerprint keys. Total sample slots are
	// bounded to 1048576.
	MaxKeys int `yaml:"max_keys"`
}

// AdminConfig controls the optional read-only HTTP API.
//
// The API has no authentication by design: it is intended for a locally
// installed Loom. Bind it to loopback unless the surrounding network is trusted.
type AdminConfig struct {
	// Enabled starts the admin listener. Defaults to false.
	Enabled bool `yaml:"enabled"`

	// Listen defaults to 127.0.0.1:8080.
	Listen string `yaml:"listen"`
}

// Config is Loom's single source of truth for runtime configuration.
type Config struct {
	// Admin controls the optional read-only HTTP API.
	Admin AdminConfig `yaml:"admin"`
	// Listen is the address Loom binds for client connections,
	Listen string `yaml:"listen"`
	// Backend configures the single upstream database server.
	Backend BackendConfig `yaml:"backend"`
	// Queries configures query latency baselines and classification.
	Queries QueryInsightsConfig `yaml:"queries"`
	// Log controls structured log output.
	Log LogConfig `yaml:"log"`
	// Proxy holds proxy-level tunables (timeouts, etc.).
	Proxy ProxyConfig `yaml:"proxy"`
	// Pool configures opt-in transaction pooling.
	Pool PoolConfig `yaml:"pool"`
}

// LogValue keeps secret-bearing nested configuration out of reflected log output.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("admin", c.Admin),
		slog.String("listen", c.Listen),
		slog.Any("backend", c.Backend),
		slog.Any("queries", c.Queries),
		slog.Any("log", c.Log),
		slog.Any("proxy", c.Proxy),
		slog.Any("pool", c.Pool),
	)
}

// Load reads the YAML file at path, performs ${ENV_VAR} interpolation,
// decodes with strict key validation (unknown keys return an error), and
// validates required fields.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read file %q: %w", path, err)
	}

	expanded, err := expandEnvVars(string(raw))
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	dec := yaml.NewDecoder(bytes.NewReader([]byte(expanded)))
	dec.KnownFields(true)

	cfg := Config{
		Admin: AdminConfig{Listen: "127.0.0.1:8080"},
		Queries: QueryInsightsConfig{
			HistorySize:       1000,
			SlowThreshold:     Duration{time.Second},
			AnomalyMultiplier: 3,
			MinSamples:        20,
			Window:            128,
			MaxKeys:           4096,
		}}
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("config: parse %q: %w", path, err)
	}

	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	return &cfg, nil
}

// expandEnvVars replaces every ${VAR} occurrence in s with the value of
// the corresponding environment variable.
func expandEnvVars(s string) (string, error) {
	var errs []string

	result := reEnvVar.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		val, ok := os.LookupEnv(name)
		if !ok {
			errs = append(errs, name)
			return match
		}
		return val
	})

	if len(errs) > 0 {
		return "", fmt.Errorf("environment variable(s) not set: %s", strings.Join(errs, ", "))
	}

	return result, nil
}

// validate checks that all required fields are present and that
// optional fields, when specified, hold valid values.
func validate(cfg *Config) error {
	var errs []string

	if cfg.Admin.Enabled {
		host, port, err := net.SplitHostPort(cfg.Admin.Listen)
		n, parseErr := strconv.Atoi(port)
		if err != nil || host == "" || parseErr != nil || n < 0 || n > 65535 {
			errs = append(errs, `"admin.listen" must be host:port`)
		}
	}

	monitorCfg := core.QueryMonitorConfig{
		HistorySize:       cfg.Queries.HistorySize,
		SlowThreshold:     cfg.Queries.SlowThreshold.Duration,
		AnomalyMultiplier: cfg.Queries.AnomalyMultiplier,
		MinSamples:        cfg.Queries.MinSamples,
		Window:            cfg.Queries.Window,
		MaxKeys:           cfg.Queries.MaxKeys,
	}
	if err := monitorCfg.Validate(); err != nil {
		errs = append(errs, "queries: "+err.Error())
	}

	if strings.TrimSpace(cfg.Listen) == "" {
		errs = append(errs, `"listen" is required`)
	}
	if strings.TrimSpace(string(cfg.Backend.DSN)) == "" {
		errs = append(errs, `"backend.dsn" is required`)
	}

	if cfg.Log.Level != "" {
		switch strings.ToLower(cfg.Log.Level) {
		case "debug", "info", "warn", "error":
		default:
			errs = append(errs, fmt.Sprintf(`"log.level" must be one of debug/info/warn/error, got %q`, cfg.Log.Level))
		}
	}

	if cfg.Log.Format != "" {
		switch strings.ToLower(cfg.Log.Format) {
		case "json", "text":
		default:
			errs = append(errs, fmt.Sprintf(`"log.format" must be "json" or "text", got %q`, cfg.Log.Format))
		}
	}

	if cfg.Proxy.DialTimeout.Duration < 0 {
		errs = append(errs, `"proxy.dial_timeout" must not be negative`)
	}
	if cfg.Proxy.ShutdownTimeout.Duration < 0 {
		errs = append(errs, `"proxy.shutdown_timeout" must not be negative`)
	}
	if cfg.Pool.MaxSize < 0 {
		errs = append(errs, `"pool.max_size" must not be negative`)
	}
	if cfg.Pool.MaxWait.Duration < 0 {
		errs = append(errs, `"pool.max_wait" must not be negative`)
	}
	if cfg.Pool.MaxWaiters < 0 {
		errs = append(errs, `"pool.max_waiters" must not be negative`)
	}
	if cfg.Pool.IdleInTransactionTimeout.Duration < 0 {
		errs = append(errs, `"pool.idle_in_transaction_timeout" must not be negative`)
	}
	if cfg.Pool.Enabled {
		if !cfg.Pool.AllowUnauthenticatedClients {
			errs = append(errs,
				`"pool.enabled" requires explicit `+
					`"pool.allow_unauthenticated_clients: true" until client authentication is available`,
			)
		}

		u, err := url.Parse(string(cfg.Backend.DSN))
		if err != nil ||
			u.Scheme != "postgres" && u.Scheme != "postgresql" ||
			u.Hostname() == "" ||
			u.User.Username() == "" ||
			strings.Trim(u.Path, "/") == "" {
			errs = append(errs, `"backend.dsn" must be a postgres URL with host, user, and database for pooling`)
		} else {
			for _, key := range []string{"user", "dbname", "database", "host", "port", "service", "servicefile"} {
				if u.Query().Has(key) {
					errs = append(errs, `"backend.dsn" must not override pooled identity/address through query parameters`)
					break
				}
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}

	return nil
}
