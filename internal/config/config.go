package config

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/amirzre/loom/internal/logging"
	"go.yaml.in/yaml/v3"
)

// reEnvVar matches ${VAR_NAME} placeholders in the config file.
var reEnvVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// BackendConfig holds connection settings for a single upstream database.
type BackendConfig struct {
	// DSN is the PostgreSQL connection string
	DSN logging.Secret `yaml:"dsn"`
}

// LogConfig controls structured log output.
type LogConfig struct {
	// Level is the minimum log level: debug | info | warn | error.
	// Defaults to "info".
	Level string `yaml:"level"`
	// Format controls the output format: json (default) or text.
	Format string `yaml:"format"`
}

// Config is Loom's single source of truth for runtime configuration.
type Config struct {
	// Listen is the address Loom binds for client connections,
	Listen string `yaml:"listen"`
	// Backend configures the single upstream database server.
	Backend BackendConfig `yaml:"backend"`
	// Log controls structured log output.
	Log LogConfig `yaml:"log"`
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

	var cfg Config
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

	if len(errs) > 0 {
		return fmt.Errorf("validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}

	return nil
}
