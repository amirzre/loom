package config

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/auth"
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

// ClientTLSConfig enables PostgreSQL SSLRequest termination for clients.
type ClientTLSConfig struct {
	// CertFile is the PEM server certificate chain. Empty disables client TLS.
	CertFile string `yaml:"cert_file"`

	// KeyFile is the matching PEM private key path, normally mounted from
	// secret storage rather than committed.
	KeyFile string `yaml:"key_file"`

	// AllowPlaintext explicitly permits unencrypted clients alongside configured
	// TLS. False is the safe default; enabling it without certificates is rejected.
	AllowPlaintext bool `yaml:"allow_plaintext"`
}

// validateBackendTLS rejects backend URL policies that cannot be verified
// consistently at dial time. An empty or non-URL DSN keeps the legacy path.
func validateBackendTLS(b BackendConfig) error {
	if b.DSN == "" {
		return nil
	}

	u, err := url.Parse(string(b.DSN))
	if err != nil {
		return nil
	}
	q, queryErr := url.ParseQuery(u.RawQuery)
	if queryErr != nil {
		return fmt.Errorf("backend URL contains a malformed query")
	}
	if strings.Contains(u.Hostname(), ",") {
		return fmt.Errorf("backend URL must contain one host; use named backends")
	}
	if q.Has("service") || q.Has("servicefile") || os.Getenv("PGSERVICE") != "" {
		return fmt.Errorf("backend service policy is unsupported; use explicit URL TLS settings")
	}

	switch q.Get("sslmode") {
	case "", "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf(
			"backend sslmode must be disable, allow, prefer, require, verify-ca or verify-full",
		)
	}

	if (q.Get("sslcert") == "") != (q.Get("sslkey") == "") {
		return fmt.Errorf("backend sslcert and sslkey must be paired")
	}
	if v := q.Get("sslnegotiation"); v != "" && v != "postgres" && v != "direct" {
		return fmt.Errorf("backend sslnegotiation must be postgres or direct")
	}
	return nil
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

// AdminConfig controls the optional authenticated administration listener.
type AdminConfig struct {
	// Enabled defaults to false. Enabled listeners always require credentials.
	Enabled bool `yaml:"enabled"`

	// Listen defaults to 127.0.0.1:8080.
	Listen string `yaml:"listen"`

	// TLSCertFile names the server certificate chain.
	TLSCertFile string `yaml:"tls_cert_file"`

	// TLSKeyFile names the private key file.
	TLSKeyFile string `yaml:"tls_key_file"`

	// AllowInsecureLocalHTTP explicitly allows plaintext only on loopback.
	AllowInsecureLocalHTTP bool `yaml:"allow_insecure_local_http"`

	// TokenHash is a bcrypt hash supplied through an environment-variable
	// reference such as ${LOOM_ADMIN_HASH}. Never inline the hash in YAML.
	TokenHash logging.Secret `yaml:"token_hash"`

	// CredentialsFile names a private file containing a bcrypt hash. It is
	// mutually exclusive with TokenHash.
	CredentialsFile string `yaml:"credentials_file"`
}

// LogValue structurally hides credentials.
func (a AdminConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("enabled", a.Enabled),
		slog.String("listen", a.Listen),
		slog.Any("token_hash", a.TokenHash),
	)
}

// Config is Loom's single source of truth for runtime configuration.
type Config struct {
	// Webhooks configures restart-only signed event delivery; empty endpoints
	// disables it.
	Webhooks WebhooksConfig `yaml:"webhooks"`
	// Cache configures restart-only pooled query-result caching. Cached reads
	// can be stale after writes until their TTL expires.
	Cache CacheConfig `yaml:"cache"`
	// ClientTLS controls PostgreSQL client encryption. Certificate and key
	// changes require a restart; plaintext opt-out is explicit.
	ClientTLS ClientTLSConfig `yaml:"client_tls"`
	// Backends is the optional named target list. It is exclusive with
	// Backend and requires pooling.
	Backends []TargetConfig `yaml:"backends"`
	// Routing sets read consistency and replica availability policy.
	Routing RoutingConfig `yaml:"routing"`
	// Health controls periodic probes for pooled backends.
	Health HealthConfig `yaml:"health"`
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
		slog.Any("backends", c.Backends),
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
func Load(path string) (*Config, error) { return LoadContext(context.Background(), path) }

// LoadContext loads a regular configuration file of at most 1 MiB. Cancellation
// is checked around bounded filesystem reads and validation. No reader worker is
// spawned; special files are opened nonblocking and rejected before reading.
func LoadContext(ctx context.Context, path string) (*Config, error) {
	raw, err := readConfig(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("config: read file %q: %w", path, err)
	}

	var source struct {
		Admin struct {
			TokenHash string `yaml:"token_hash"`
		} `yaml:"admin"`
	}
	// Substitute safe scalars for provenance inspection; legacy placeholders may
	// occur in flow collections where unexpanded ${VAR} is not valid YAML.
	provenance := reEnvVar.ReplaceAllString(string(raw), "__LOOM_ENV_REFERENCE__")
	sourceErr := yaml.Unmarshal([]byte(provenance), &source)
	if sourceErr == nil && source.Admin.TokenHash != "" && source.Admin.TokenHash != "__LOOM_ENV_REFERENCE__" {
		return nil, fmt.Errorf("config: admin.token_hash must reference an environment variable")
	}

	expanded, err := expandEnvVars(string(raw))
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	dec := yaml.NewDecoder(bytes.NewReader([]byte(expanded)))
	dec.KnownFields(true)

	cfg := Config{
		Webhooks: defaultWebhooks(),
		Cache: CacheConfig{
			TTL:           Duration{time.Second},
			MaxEntries:    1024,
			MaxBytes:      16 << 20,
			MaxEntryBytes: 1 << 20,
		},
		Routing: RoutingConfig{
			NoHealthyReplicas: "primary",
			ReadAfterWrite:    "primary_until_disconnect",
		},
		Health: HealthConfig{
			Interval:          Duration{time.Second},
			Timeout:           Duration{500 * time.Millisecond},
			RecoverySuccesses: 2,
		},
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

	if sourceErr != nil && cfg.Admin.TokenHash != "" {
		return nil, fmt.Errorf("config: cannot verify admin.token_hash environment source")
	}

	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("config: load: %w", err)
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

	if err := validateWebhooks(&cfg.Webhooks); err != nil {
		return err
	}

	if err := validateBackendTLS(cfg.Backend); err != nil {
		errs = append(errs, err.Error())
	}
	for _, target := range cfg.Backends {
		if err := validateBackendTLS(BackendConfig{DSN: target.DSN}); err != nil {
			errs = append(errs, err.Error())
		}
	}

	if (cfg.ClientTLS.CertFile == "") != (cfg.ClientTLS.KeyFile == "") {
		errs = append(errs, `"client_tls" requires cert_file and key_file together`)
	}
	if cfg.ClientTLS.AllowPlaintext && cfg.ClientTLS.CertFile == "" {
		errs = append(errs, `"client_tls.allow_plaintext" requires configured certificate files`)
	}

	if err := validateHealth(cfg.Health); err != nil {
		errs = append(errs, err.Error())
	}
	if err := validateCache(cfg); err != nil {
		errs = append(errs, err.Error())
	}
	if err := validateRouting(cfg); err != nil {
		errs = append(errs, err.Error())
	}

	if cfg.Admin.Enabled {
		host, port, err := net.SplitHostPort(cfg.Admin.Listen)
		n, parseErr := strconv.Atoi(port)
		if err != nil || parseErr != nil || n < 0 || n > 65535 {
			errs = append(errs, `"admin.listen" must be host:port`)
		}

		if (cfg.Admin.TokenHash != "") == (cfg.Admin.CredentialsFile != "") {
			errs = append(errs, `"admin" requires exactly one credential source`)
		}
		if cfg.Admin.TokenHash != "" {
			if _, err := auth.New(string(cfg.Admin.TokenHash)); err != nil {
				errs = append(errs, `"admin.token_hash" must be a valid bcrypt hash with cost 10-12`)
			}
		}
		if cfg.Admin.CredentialsFile != "" {
			if _, err := auth.LoadFile(cfg.Admin.CredentialsFile); err != nil {
				errs = append(errs, `"admin.credentials_file" must be a private regular file containing a valid bcrypt hash`)
			}
		}

		if cfg.Admin.AllowInsecureLocalHTTP {
			ip := net.ParseIP(host)
			if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
				errs = append(errs, `"admin" plaintext HTTP requires a loopback listen address`)
			}
			if cfg.Admin.TLSCertFile != "" || cfg.Admin.TLSKeyFile != "" {
				errs = append(errs, `"admin" plaintext opt-in cannot be combined with TLS files`)
			}
		} else if cfg.Admin.TLSCertFile == "" || cfg.Admin.TLSKeyFile == "" {
			errs = append(errs, `"admin" TLS certificate and key are required`)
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
	if len(cfg.Backends) == 0 && strings.TrimSpace(string(cfg.Backend.DSN)) == "" {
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

		u, err := url.Parse(string(cfg.PrimaryBackend().DSN))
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
