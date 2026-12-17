package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
)

// TestExampleConfigurationLoads guards the operator example against schema and
// validation drift, and keeps every configurable YAML field represented there.
func TestExampleConfigurationLoads(t *testing.T) {
	//nolint:gosec // disposable local fixture, not a real credential
	//nolint:gosec // disposable local fixture, not a real credential
	const dsn = "postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable"
	t.Setenv("LOOM_BACKEND_DSN", dsn)

	// Commented placeholders are still substituted before YAML decoding, so the
	// optional sections need values even though they stay commented out.
	t.Setenv("LOOM_ADMIN_HASH", "unused")
	t.Setenv("LOOM_PRIMARY_DSN", dsn)
	t.Setenv("LOOM_REPLICA_DSN", dsn)

	path := filepath.Join("..", "..", "config.example.yml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load example config: %v", err)
	}
	if cfg.Listen != "127.0.0.1:5433" {
		t.Fatalf("listen = %q", cfg.Listen)
	}
	if got := string(cfg.PrimaryBackend().DSN); got != dsn {
		t.Fatalf("backend dsn = %q", got)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	example := string(raw)

	var fields []string
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		if typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[config.Duration]() {
			return
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			tag := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if tag == "" || tag == "-" {
				continue
			}
			fields = append(fields, tag)
			walk(field.Type)
		}
	}
	walk(reflect.TypeFor[config.Config]())

	for _, field := range fields {
		if !strings.Contains(example, field+":") {
			t.Errorf("config.example.yml does not mention field %q", field)
		}
	}
}
