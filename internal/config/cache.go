package config

import (
	"fmt"
	"time"

	"github.com/amirzre/loom/internal/postgres"
)

// CacheConfig enables TTL-based result reuse for explicitly opted-in pooled
// reads. Cached results can be stale after writes until their TTL expires.
type CacheConfig struct {
	// Enabled turns on pooled result caching. Requires pooling and a nonempty
	// allowlist of tables or patterns.
	Enabled bool `yaml:"enabled"`

	// TTL bounds how long an entry stays resident after insertion. Defaults to
	// 1s; valid range is (0, 24h].
	TTL Duration `yaml:"ttl"`

	// MaxEntries limits resident keys and their metadata. Defaults to 1024;
	// valid range is [1, 65536].
	MaxEntries int `yaml:"max_entries"`

	// MaxBytes bounds resident response payloads and separately limits active
	// cache work. Defaults to 16 MiB; valid range is [1, 256 MiB].
	MaxBytes int `yaml:"max_bytes"`

	// MaxEntryBytes bounds one encoded result. Defaults to 1 MiB; must be at
	// most MaxBytes.
	MaxEntryBytes int `yaml:"max_entry_bytes"`

	// AllowTables lists eligible schema-qualified relations.
	AllowTables []string `yaml:"allow_tables"`

	// DenyTables excludes qualified relations even when allowed by a pattern.
	DenyTables []string `yaml:"deny_tables"`

	// AllowPatterns lists whole-query RE2 expressions for eligible reads.
	AllowPatterns []string `yaml:"allow_patterns"`

	// DenyPatterns excludes matching whole-query reads.
	DenyPatterns []string `yaml:"deny_patterns"`
}

// validateCache checks capacity bounds and compiles the policy so invalid
// patterns fail at load time rather than at startup.
func validateCache(c *Config) error {
	v := c.Cache

	if v.Enabled && (!c.Pool.Enabled || len(v.AllowTables)+len(v.AllowPatterns) == 0) {
		return fmt.Errorf("cache.enabled requires pooling and a nonempty allowlist")
	}
	if v.TTL.Duration <= 0 ||
		v.TTL.Duration > 24*time.Hour ||
		v.MaxEntries < 1 || v.MaxEntries > 65536 ||
		v.MaxBytes < 1 || v.MaxBytes > 256<<20 ||
		v.MaxEntryBytes < 1 || v.MaxEntryBytes > 16<<20 ||
		v.MaxEntryBytes > v.MaxBytes {
		return fmt.Errorf("cache: ttl or capacity outside supported bounds")
	}

	_, err := postgres.NewCachePolicy(
		v.AllowTables, v.DenyTables, v.AllowPatterns, v.DenyPatterns,
	)
	return err
}
