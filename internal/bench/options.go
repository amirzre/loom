// Package bench runs a bounded, closed-loop PostgreSQL benchmark client.
package bench

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Options defines the workload and its bounded resource/time limits. DSNEnv
// names an environment variable; credentials are never command arguments.
type Options struct {
	// Target is the required single host:port, including brackets for IPv6.
	Target string

	// DSNEnv names the environment variable containing a PostgreSQL URL.
	DSNEnv string

	// Concurrency is the persistent worker count, from 1 to 256.
	Concurrency int

	// Duration is the measurement admission window, from 100ms to 1h.
	Duration time.Duration

	// Warmup is the excluded admission window, from zero to one minute.
	Warmup time.Duration

	// ConnectTimeout bounds each connection's complete setup, from 1ms to 1m.
	ConnectTimeout time.Duration

	// QueryTimeout bounds dispatch and complete response consumption, from 1ms
	// to 1m.
	QueryTimeout time.Duration

	// QueryFile selects one SQL statement in a regular file of at most 1MiB.
	// Empty uses SELECT 1. The frozen SQL may write and is never logged.
	QueryFile string
}

// DefaultOptions returns the documented workload defaults; Target is required.
func DefaultOptions() Options {
	return Options{
		DSNEnv:         "LOOM_BENCH_DSN",
		Concurrency:    4,
		Duration:       10 * time.Second,
		Warmup:         2 * time.Second,
		ConnectTimeout: 5 * time.Second,
		QueryTimeout:   5 * time.Second,
	}
}

// LogValue redacts operator-supplied fields, including paths and environment
// names.
func (o Options) LogValue() slog.Value {
	return slog.StringValue("[REDACTED benchmark options]")
}

// Format prevents reflection formatting from disclosing operator-supplied
// fields.
func (o Options) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[REDACTED benchmark options]")
}

func (o Options) validate() error {
	if err := validateTarget(o.Target); err != nil {
		return err
	}
	if o.Concurrency < 1 || o.Concurrency > 256 {
		return safeError("concurrency must be 1–256", "configuration", nil)
	}
	if o.Duration < 100*time.Millisecond || o.Duration > time.Hour {
		return safeError("duration must be 100ms–1h", "configuration", nil)
	}
	if o.Warmup < 0 || o.Warmup > time.Minute {
		return safeError("warmup must be 0–1m", "configuration", nil)
	}
	if o.ConnectTimeout < time.Millisecond || o.ConnectTimeout > time.Minute {
		return safeError("connect-timeout must be 1ms–1m", "configuration", nil)
	}
	if o.QueryTimeout < time.Millisecond || o.QueryTimeout > time.Minute {
		return safeError("query-timeout must be 1ms–1m", "configuration", nil)
	}
	if o.DSNEnv == "" || strings.ContainsAny(o.DSNEnv, "=\x00") {
		return safeError("dsn-env name invalid", "configuration", nil)
	}
	return nil
}

// validateTarget accepts only one literal host:port target and rejects values
// that could smuggle a URL, credentials, multiple hosts or control characters.
func validateTarget(target string) error {
	host, port, err := net.SplitHostPort(target)
	number, parseErr := strconv.Atoi(port)
	if err != nil ||
		host == "" ||
		parseErr != nil ||
		number < 1 ||
		number > 65535 ||
		strings.Trim(port, "0123456789") != "" {
		return safeError("target must be one host:port", "configuration", nil)
	}

	for _, r := range host {
		if r <= 32 || r >= 127 || strings.ContainsRune("/\\@?#,=", r) {
			return safeError("target host invalid", "configuration", nil)
		}
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return safeError("target IPv6 address invalid", "configuration", nil)
	}
	return nil
}

// Error describes a safe stage/class without rendering a possibly secret
// cause. Unwrap retains error identity for internal branching and tests.
type Error struct {
	stage string
	class string
	cause error
}

func safeError(stage, class string, cause error) *Error {
	return &Error{stage: stage, class: class, cause: cause}
}

// Error returns only trusted stage and class strings.
func (e *Error) Error() string {
	return "bench: " + e.stage + ": " + e.class
}

// Unwrap returns the underlying cause, which must never be logged directly.
func (e *Error) Unwrap() error {
	return e.cause
}

// Format redacts causes even when formatted with reflection or debug verbs.
func (e *Error) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, e.Error())
}

// LogValue prevents structured loggers from traversing the secret cause.
func (e *Error) LogValue() slog.Value {
	return slog.StringValue(e.Error())
}

// connectionConfig validates the DSN and builds a pgx configuration pinned to
// the explicit target. Only TLS-related URLs parameters are accepted, and the
// target host always replaces whatever host the DSN originally contained.
func connectionConfig(target, dsn string) (*pgx.ConnConfig, error) {
	if err := validateTarget(target); err != nil {
		return nil, err
	}

	fail := func(err error) (*pgx.ConnConfig, error) {
		return nil, safeError("DSN configuration invalid", "configuration", err)
	}

	parsed, err := url.Parse(dsn)
	if err != nil {
		return fail(err)
	}
	if (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") ||
		parsed.User == nil ||
		parsed.User.Username() == "" ||
		strings.Trim(parsed.Path, "/") == "" ||
		parsed.Host == "" ||
		strings.Contains(parsed.Host, ",") ||
		parsed.Fragment != "" ||
		parsed.Opaque != "" {
		return fail(nil)
	}
	if os.Getenv("PGSERVICE") != "" {
		return fail(nil)
	}

	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return fail(err)
	}
	for key, values := range query {
		switch key {
		case "sslmode", "sslrootcert", "sslcert", "sslkey", "sslpassword", "passfile", "application_name":
		default:
			return fail(nil)
		}
		if len(values) != 1 || values[0] == "" {
			return fail(nil)
		}
	}

	mode := query.Get("sslmode")
	if mode == "" {
		mode = "verify-full"
		query.Set("sslmode", mode)
	}
	switch mode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return fail(nil)
	}

	// pgx treats the system trust-store sentinel as an instruction to force
	// verify-full, even when sslmode explicitly requests something else.
	root := query.Get("sslrootcert")
	if root == "" {
		root = os.Getenv("PGSSLROOTCERT")
	}
	if root == "system" && mode != "verify-full" {
		return nil, safeError("sslrootcert system requires verify-full", "configuration", nil)
	}

	parsed.Host = target
	parsed.RawQuery = query.Encode()
	config, err := pgx.ParseConfig(parsed.String())
	if err != nil {
		return fail(err)
	}

	// Explicit worker deadlines own connection setup, not inherited PGCONNECT_TIMEOUT.
	config.ConnectTimeout = 0
	config.DialFunc = (&net.Dialer{KeepAlive: 5 * time.Minute}).DialContext
	config.DefaultQueryExecMode = pgx.QueryExecModeExec
	config.StatementCacheCapacity = 0
	config.DescriptionCacheCapacity = 0
	config.RuntimeParams = map[string]string{"application_name": "loom-bench"}
	if app := query.Get("application_name"); app != "" {
		config.RuntimeParams["application_name"] = app
	}

	// No alternate endpoint, opportunistic TLS fallback, validation query or service.
	config.Fallbacks = nil
	config.ValidateConnect = nil
	return config, nil
}

// readQuery loads the bounded SQL statement from a regular file, defaulting to
// SELECT 1 when path is empty.
func readQuery(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", safeError("read query canceled", "canceled", err)
	}
	if path == "" {
		return "SELECT 1", nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", safeError("query-file stat failed", "configuration", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", safeError("query-file must be regular and at most 1MiB", "configuration", nil)
	}

	file, err := os.Open(path) // #nosec G304 -- operator-selected bounded regular SQL file.
	if err != nil {
		return "", safeError("query-file open failed", "configuration", err)
	}
	defer func() { _ = file.Close() }()

	actual, err := file.Stat()
	if err != nil || !actual.Mode().IsRegular() {
		return "", safeError("query-file changed or stat failed", "configuration", err)
	}

	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", safeError("query-file read failed", "configuration", err)
	}
	if err = ctx.Err(); err != nil {
		return "", safeError("read query canceled", "canceled", err)
	}
	if len(data) > 1<<20 || strings.TrimSpace(string(data)) == "" {
		return "", safeError("query-file empty or oversized", "configuration", nil)
	}
	return string(data), nil
}
