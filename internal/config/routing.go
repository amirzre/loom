package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
)

// TargetConfig describes one named pooled upstream database.
//
// Targets are fixed at startup: names identify the target in metrics,
// query history, and the admin API, and roles decide routing eligibility.
type TargetConfig struct {
	// Name is a unique lowercase identity used by metrics and history.
	Name string `yaml:"name"`

	// Role is either "primary" or "replica". Exactly one primary is required.
	Role string `yaml:"role"`

	// DSN is the PostgreSQL connection string, normally supplied through an
	// environment reference rather than written inline.
	DSN logging.Secret `yaml:"dsn"`
}

// LogValue structurally redacts target credentials.
func (t TargetConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", t.Name),
		slog.String("role", t.Role),
		slog.Any("dsn", t.DSN),
	)
}

// RoutingConfig controls read consistency and replica availability policy.
type RoutingConfig struct {
	// NoHealthyReplicas is "primary" (fall back to primary) or "reject"
	// (refuse eligible reads) when every configured replica is unavailable.
	NoHealthyReplicas string `yaml:"no_healthy_replicas"`

	// ReadAfterWrite is "primary_until_disconnect" (send this client's later
	// reads to the primary until it disconnects) or "eventual" (keep routing
	// reads to replicas immediately).
	ReadAfterWrite string `yaml:"read_after_write"`
}

// validateRouting checks the optional multi-target configuration. The legacy
// single backend path is valid on its own; once "backends" is present, the
// whole target list is validated as one atomic unit.
func validateRouting(c *Config) error {
	if c.Routing.NoHealthyReplicas != "primary" && c.Routing.NoHealthyReplicas != "reject" {
		return fmt.Errorf(`routing: "no_healthy_replicas" must be "primary" or "reject"`)
	}
	if c.Routing.ReadAfterWrite != "primary_until_disconnect" && c.Routing.ReadAfterWrite != "eventual" {
		return fmt.Errorf(`routing: "read_after_write" must be "primary_until_disconnect" or "eventual"`)
	}

	if len(c.Backends) == 0 {
		return nil
	}
	if c.Backend.DSN != "" || !c.Pool.Enabled {
		return fmt.Errorf(`"backends" requires pooling and excludes "backend.dsn"`)
	}
	if len(c.Backends) > 16 {
		return fmt.Errorf(`"backends" permits at most 16 targets`)
	}

	names := make(map[string]bool, len(c.Backends))
	addresses := make(map[string]bool, len(c.Backends))
	database := ""
	username := ""
	primaries := 0

	for _, target := range c.Backends {
		if !core.ValidTargetName(target.Name) || names[target.Name] {
			return fmt.Errorf(`"backends": invalid or duplicate target name %q`, target.Name)
		}
		names[target.Name] = true

		if target.Role != "primary" && target.Role != "replica" {
			return fmt.Errorf(`"backends": target %q role must be "primary" or "replica"`, target.Name)
		}
		if target.Role == "primary" {
			primaries++
		}

		u, err := url.Parse(string(target.DSN))
		if err != nil ||
			(u.Scheme != "postgres" && u.Scheme != "postgresql") ||
			u.Hostname() == "" ||
			u.User.Username() == "" ||
			strings.Trim(u.Path, "/") == "" {
			return fmt.Errorf(`"backends": target %q requires a postgres URL with host, user, and database`, target.Name)
		}
		for _, key := range []string{"user", "password", "passfile", "dbname", "database", "host", "port", "service", "servicefile"} {
			if u.Query().Has(key) {
				return fmt.Errorf(`"backends": target %q must not override identity or address through query parameters`, target.Name)
			}
		}

		address, err := (&BackendConfig{DSN: target.DSN}).Addr()
		if err != nil {
			return fmt.Errorf(`"backends": target %q has an invalid address`, target.Name)
		}
		if addresses[address] {
			return fmt.Errorf(`"backends": duplicate address %q`, address)
		}
		addresses[address] = true

		if database == "" {
			database = u.Path
		} else if database != u.Path {
			return fmt.Errorf(`"backends": all targets must use the same database`)
		}
		if username == "" {
			username = u.User.Username()
		} else if username != u.User.Username() {
			return fmt.Errorf(`"backends": all targets must use the same user`)
		}
	}

	if primaries != 1 {
		return fmt.Errorf(`"backends" requires exactly one primary target`)
	}
	return nil
}

// PrimaryBackend returns the configured primary target DSN, or the legacy
// single backend when no target list is configured.
func (c Config) PrimaryBackend() BackendConfig {
	for _, target := range c.Backends {
		if target.Role == "primary" {
			return BackendConfig{DSN: target.DSN}
		}
	}
	return c.Backend
}

// HealthConfig bounds the real-query health probes run against each pooled
// backend.
type HealthConfig struct {
	// Interval between probes. Defaults to 1s; valid range is 10ms through 1m.
	Interval Duration `yaml:"interval"`

	// Timeout bounds one probe. Defaults to 500ms; valid range is 1ms through
	// Interval.
	Timeout Duration `yaml:"timeout"`

	// RecoverySuccesses is the number of consecutive successes needed before a
	// target becomes eligible again. Defaults to 2; valid range is 1 through 10.
	RecoverySuccesses int `yaml:"recovery_successes"`
}

// validateHealth checks the periodic probe limits.
func validateHealth(c HealthConfig) error {
	if c.Interval.Duration < 10*time.Millisecond ||
		c.Interval.Duration > time.Minute ||
		c.Timeout.Duration < time.Millisecond ||
		c.Timeout.Duration > c.Interval.Duration ||
		c.RecoverySuccesses < 1 ||
		c.RecoverySuccesses > 10 {
		return fmt.Errorf(`"health": interval must be 10ms..1m, timeout 1ms..interval, recovery_successes 1..10`)
	}
	return nil
}
