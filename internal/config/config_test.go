package config_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/logging"
)

// writeTemp writes content to a temp file and returns its path.
func writeTemp(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "loom-config-*.yaml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	f.Close()
	return f.Name()
}

func TestLoadValidMinimal(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${TEST_DSN}"
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Listen != "127.0.0.1:5432" {
		t.Errorf("Listen = %q; want 127.0.0.1:5432", cfg.Listen)
	}
	//nolint:gosec // test fixture, not a real credential
	if string(cfg.Backend.DSN) != "postgres://loom:loom@localhost:5432/loomdev" {
		t.Errorf("Backend.DSN not expanded correctly; got %q", cfg.Backend.DSN)
	}
}

func TestLoadMissingListen(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
backend:
  dsn: "${TEST_DSN}"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for missing listen field")
	}
	if !strings.Contains(err.Error(), "listen") {
		t.Errorf("error should mention the missing field; got: %v", err)
	}
}

func TestLoadMissingDSN(t *testing.T) {
	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: ""
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for empty backend.dsn")
	}
	if !strings.Contains(err.Error(), "backend.dsn") {
		t.Errorf("error should mention backend.dsn; got: %v", err)
	}
}

func TestLoadUnknownKey(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${TEST_DSN}"
unknownkey: "oops"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for unknown YAML key")
	}
}

func TestLoadUnsetEnvVar(t *testing.T) {
	os.Unsetenv("LOOM_DEFINITELY_NOT_SET_XYZ")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${LOOM_DEFINITELY_NOT_SET_XYZ}"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for unset env var")
	}
	if !strings.Contains(err.Error(), "LOOM_DEFINITELY_NOT_SET_XYZ") {
		t.Errorf("error should name the unset variable; got: %v", err)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	path := writeTemp(t, `
		listen: [this is: not: valid
	`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for malformed YAML")
	}
}

func TestLoadInvalidLogLevel(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${TEST_DSN}"
log:
  level: "verbose"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for invalid log level")
	}
	if !strings.Contains(err.Error(), "log.level") {
		t.Errorf("error should mention log.level; got: %v", err)
	}
}

func TestLoadInvalidLogFormat(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${TEST_DSN}"
log:
  format: "xml"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for invalid log format")
	}
	if !strings.Contains(err.Error(), "log.format") {
		t.Errorf("error should mention log.format; got: %v", err)
	}
}

func TestLoadFileNotFound(t *testing.T) {
	_, err := config.Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err == nil {
		t.Fatal("expected error for missing config file")
	}
}

func TestLoadLogDefaultsWhenOmitted(t *testing.T) {
	t.Setenv("TEST_DSN", "postgres://loom:loom@localhost:5432/loomdev")

	path := writeTemp(t, `
listen: "127.0.0.1:5432"
backend:
  dsn: "${TEST_DSN}"
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Log.Level != "" {
		t.Errorf("expected empty log.level (caller applies default); got %q", cfg.Log.Level)
	}
	if cfg.Log.Format != "" {
		t.Errorf("expected empty log.format (caller applies default); got %q", cfg.Log.Format)
	}
}

func TestLoadPoolValidation(t *testing.T) {
	for _, tc := range []struct{ name, yaml, want string }{
		{"secure default", "", ""},
		{"pool requires auth opt out", "pool:\n  enabled: true\n", "pool.allow_unauthenticated_clients"},
		{"valid explicit opt out", "pool:\n  enabled: true\n  allow_unauthenticated_clients: true\n  max_size: 2\n  max_wait: 2s\n  max_waiters: 4\n  idle_in_transaction_timeout: 30s\n", ""},
		{"negative size", "pool:\n  max_size: -1\n", "pool.max_size"},
		{"negative waiter limit", "pool:\n  max_waiters: -1\n", "pool.max_waiters"},
		{"negative wait", "pool:\n  max_wait: -1s\n", "pool.max_wait"},
		{"negative idle timeout", "pool:\n  idle_in_transaction_timeout: -1s\n", "pool.idle_in_transaction_timeout"},
		{"negative dial timeout", "proxy:\n  dial_timeout: -1s\n", "proxy.dial_timeout"},
		{"negative shutdown timeout", "proxy:\n  shutdown_timeout: -1s\n", "proxy.shutdown_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTemp(t, "listen: 127.0.0.1:5433\nbackend:\n  dsn: postgres://loom@127.0.0.1:5432/loomdev\n"+tc.yaml)
			cfg, err := config.Load(path)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.yaml == "" && (cfg.Pool.Enabled || cfg.Pool.AllowUnauthenticatedClients) {
				t.Fatal("insecure default")
			}
			if tc.name == "valid explicit opt out" && (cfg.Pool.MaxSize != 2 || cfg.Pool.MaxWait.String() != "2s" || cfg.Pool.MaxWaiters != 4 || cfg.Pool.IdleInTransactionTimeout.String() != "30s") {
				t.Fatalf("pool config %+v", cfg.Pool)
			}
		})
	}
}

func TestLoadPooledDSNRequiresIdentity(t *testing.T) {
	for _, dsn := range []string{"postgres://localhost/db", "postgres://loom@localhost", "not-a-dsn", "postgres://loom@localhost/%zz", "postgres://loom@localhost/db?user=other", "postgres://loom@localhost/db?dbname=other", "postgres://loom@localhost/db?service=other"} {
		path := writeTemp(t, "listen: 127.0.0.1:5433\nbackend:\n  dsn: "+dsn+"\npool:\n  enabled: true\n  allow_unauthenticated_clients: true\n")
		if _, err := config.Load(path); err == nil {
			t.Fatalf("accepted incomplete identity %q", dsn)
		}
	}
}

func TestConfigStructuralRedaction(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	cfg := config.Config{Backend: config.BackendConfig{DSN: logging.Secret("postgres://user:do-not-leak@host/db")}}
	logger.Info("config", "config", cfg, "backend", cfg.Backend)
	if strings.Contains(output.String(), "do-not-leak") || !strings.Contains(output.String(), "REDACTED") {
		t.Fatal(output.String())
	}
}
