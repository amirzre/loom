package config_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
)

func TestWebhooksConfigDefaultsAndValidation(t *testing.T) {
	base := "listen: '127.0.0.1:5432'\nbackend: {dsn: 'postgres://localhost/db'}\n"
	t.Setenv("WEBHOOK_KEY", strings.Repeat("k", 32))

	for _, tc := range []struct {
		name, extra string
		ok          bool
	}{
		{"disabled", "", true},
		{
			"https",
			"webhooks:\n  endpoints:\n    - {url: 'https://example.com/events', secret_env: WEBHOOK_KEY, events: [slow_query, config_reloaded]}\n",
			true,
		},
		{
			"loopback opt in",
			"webhooks:\n  endpoints:\n    - {url: 'http://127.0.0.1:1234', secret_env: WEBHOOK_KEY, events: [slow_query], allow_insecure_local_http: true}\n",
			true,
		},
		{
			"insecure",
			"webhooks:\n  endpoints:\n    - {url: 'http://example.com', secret_env: WEBHOOK_KEY, events: [slow_query]}\n",
			false,
		},
		{
			"inline key",
			"webhooks:\n  endpoints:\n    - {url: 'https://example.com', secret: 'private-secret', events: [slow_query]}\n",
			false,
		},
		{
			"missing env",
			"webhooks:\n  endpoints:\n    - {url: 'https://example.com', secret_env: UNSET_WEBHOOK_KEY, events: [slow_query]}\n",
			false,
		},
		{
			"unknown event",
			"webhooks:\n  endpoints:\n    - {url: 'https://example.com', secret_env: WEBHOOK_KEY, events: [private-secret]}\n",
			false,
		},
		{"zero queue", "webhooks: {queue_size: 0}", false},
		{"zero attempts", "webhooks: {max_attempts: 0}", false},
		{"negative timeout", "webhooks: {timeout: -1s}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(writeTemp(t, base+tc.extra))
			if (err == nil) != tc.ok {
				t.Fatalf("ok=%v err=%v", tc.ok, err)
			}
			if err == nil {
				if cfg.Webhooks.Timeout.Duration <= 0 {
					t.Fatal("missing defaults")
				}
				if len(cfg.Webhooks.Endpoints) > 0 &&
					len(cfg.Webhooks.Delivery().Endpoints[0].Secret) != 32 {
					t.Fatal("secret not resolved")
				}
			}
		})
	}
}

func TestWebhookEnvironmentKeyIsFrozenPerLoad(t *testing.T) {
	t.Setenv("WEBHOOK_FROZEN_KEY", strings.Repeat("a", 32))

	cfg, err := config.Load(writeTemp(t,
		"listen: ':5432'\nbackend: {dsn: 'postgres://localhost/db'}\n"+
			"webhooks:\n  endpoints:\n    - {url: 'https://example.com/events', secret_env: WEBHOOK_FROZEN_KEY, events: [slow_query]}\n",
	))
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("WEBHOOK_FROZEN_KEY", strings.Repeat("b", 32))
	if string(cfg.Webhooks.Delivery().Endpoints[0].Secret) != strings.Repeat("a", 32) {
		t.Fatal("key reread after validation")
	}
	if strings.Contains(fmt.Sprint(cfg.Webhooks.LogValue()), strings.Repeat("a", 32)) {
		t.Fatal("key logged")
	}
}
