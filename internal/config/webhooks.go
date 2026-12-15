package config

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/webhook"
)

// WebhookEndpointConfig defines a restart-only destination and secret source.
type WebhookEndpointConfig struct {
	// URL is an HTTPS destination without credentials, query or fragment.
	URL logging.Secret `yaml:"url"`

	// SecretEnv names an environment variable containing a 32–4096 byte HMAC key.
	SecretEnv string `yaml:"secret_env"`

	// Events is a nonempty list of the four supported event names.
	Events []core.EventType `yaml:"events"`

	// AllowInsecureLocalHTTP explicitly permits HTTP to a numeric loopback IP.
	AllowInsecureLocalHTTP bool `yaml:"allow_insecure_local_http"`

	// Secret is resolved at load time and never decoded from YAML or logged.
	Secret logging.Secret `yaml:"-"`
}

// LogValue hides destination and secret material, including environment names.
func (c WebhookEndpointConfig) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }

// WebhooksConfig bounds optional, restart-only asynchronous notifications.
type WebhooksConfig struct {
	// Endpoints defaults to empty (disabled), with at most 16 destinations.
	Endpoints []WebhookEndpointConfig `yaml:"endpoints"`

	// QueueSize defaults to 128 pending notifications per endpoint, maximum 4096.
	QueueSize int `yaml:"queue_size"`

	// Timeout defaults to 2s per attempt, bounded to 1ms–30s.
	Timeout Duration `yaml:"timeout"`

	// MaxAttempts defaults to 3 total attempts, bounded to 1–8.
	MaxAttempts int `yaml:"max_attempts"`

	// Backoff defaults to 100ms, bounded to 1ms–1m.
	Backoff Duration `yaml:"backoff"`

	// MaxBackoff defaults to 2s, bounded to Backoff–1m.
	MaxBackoff Duration `yaml:"max_backoff"`
}

// LogValue structurally hides all endpoint configuration.
func (c WebhooksConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("endpoints", len(c.Endpoints)),
		slog.Int("queue_size", c.QueueSize),
	)
}

// Delivery returns a frozen-at-startup runtime configuration with resolved keys.
func (c WebhooksConfig) Delivery() webhook.Config {
	result := webhook.Config{
		QueueSize:   c.QueueSize,
		Timeout:     c.Timeout.Duration,
		MaxAttempts: c.MaxAttempts,
		Backoff:     c.Backoff.Duration,
		MaxBackoff:  c.MaxBackoff.Duration,
	}

	for _, endpoint := range c.Endpoints {
		result.Endpoints = append(result.Endpoints, webhook.Endpoint{
			URL:                    string(endpoint.URL),
			Secret:                 endpoint.Secret,
			Events:                 append([]core.EventType(nil), endpoint.Events...),
			AllowInsecureLocalHTTP: endpoint.AllowInsecureLocalHTTP,
		})
	}
	return result
}

// defaultWebhooks mirrors webhook.DefaultConfig for YAML decoding.
func defaultWebhooks() WebhooksConfig {
	c := webhook.DefaultConfig()
	return WebhooksConfig{
		QueueSize:   c.QueueSize,
		Timeout:     Duration{c.Timeout},
		MaxAttempts: c.MaxAttempts,
		Backoff:     Duration{c.Backoff},
		MaxBackoff:  Duration{c.MaxBackoff},
	}
}

// validateWebhooks resolves each endpoint's signing key from its named
// environment variable and validates destinations and delivery bounds.
func validateWebhooks(c *WebhooksConfig) error {
	if len(c.Endpoints) > 16 {
		return fmt.Errorf("webhooks: at most 16 endpoints allowed")
	}

	for i := range c.Endpoints {
		endpoint := &c.Endpoints[i]
		key, ok := os.LookupEnv(endpoint.SecretEnv)
		if !ok || endpoint.SecretEnv == "" {
			return fmt.Errorf(
				"webhooks: endpoint %d secret_env must name a set environment variable", i,
			)
		}
		endpoint.Secret = logging.Secret(key)
	}
	return c.Delivery().Validate()
}
