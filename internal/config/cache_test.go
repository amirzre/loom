package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/config"
)

func TestCacheConfig(t *testing.T) {
	base := "listen: '127.0.0.1:5432'\nbackend:\n  dsn: postgres://user@localhost/db\n"

	cfg, err := config.Load(writeTemp(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cache.Enabled ||
		cfg.Cache.TTL.Duration != time.Second ||
		cfg.Cache.MaxEntries != 1024 ||
		cfg.Cache.MaxBytes != 16<<20 ||
		cfg.Cache.MaxEntryBytes != 1<<20 {
		t.Fatalf("unexpected cache defaults: %+v", cfg.Cache)
	}

	for _, setting := range []string{
		"enabled: true",
		"ttl: 0s",
		"max_entries: 1000000000",
		"max_entry_bytes: 999999999",
		"allow_tables: [unqualified]",
		"allow_patterns: ['[']",
	} {
		if _, err := config.Load(writeTemp(t, base+"cache:\n  "+setting+"\n")); err == nil {
			t.Errorf("invalid cache setting accepted: %s", setting)
		}
	}
}

func TestCacheConfigRejectsUnbalancedPattern(t *testing.T) {
	const base = "listen: '127.0.0.1:5432'\nbackend:\n  dsn: postgres://user@localhost/db\n"

	for _, field := range []string{"allow_patterns", "deny_patterns"} {
		t.Run(field, func(t *testing.T) {
			_, err := config.Load(writeTemp(t, base+"cache:\n  "+field+": ['private_marker)|(?:b']\n"))
			if err == nil || !strings.Contains(err.Error(), "cache") || strings.Contains(err.Error(), "private_marker") {
				t.Fatalf("expected a cache error without pattern contents: %v", err)
			}
		})
	}
}
