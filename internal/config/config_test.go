package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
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

func TestLoad_LogDefaults_WhenOmitted(t *testing.T) {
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
