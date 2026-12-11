package config_test

import (
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
)

func TestAdminConfigDefaultsAndValidation(t *testing.T) {
	base := "listen: '127.0.0.1:5432'\nbackend:\n  dsn: 'postgres://localhost/db'\n"

	cfg, err := config.Load(writeTemp(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.Enabled || cfg.Admin.Listen != "127.0.0.1:8080" {
		t.Fatalf("defaults: %+v", cfg.Admin)
	}

	if _, err := config.Load(writeTemp(t, base+"admin:\n  enabled: true\n  listen: '127.0.0.1:8080'\n")); err != nil {
		t.Fatalf("valid admin config: %v", err)
	}

	for _, listen := range []string{"bad", ":8080", "127.0.0.1:not-a-port"} {
		_, err := config.Load(writeTemp(t, base+"admin:\n  enabled: true\n  listen: '"+listen+"'\n"))
		if err == nil || !strings.Contains(err.Error(), "admin") {
			t.Errorf("invalid listen %q: %v", listen, err)
		}
	}
}
