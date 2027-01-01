package config_test

import (
	"testing"
	"time"

	"github.com/amirzre/loom/internal/config"
)

func TestMultiBackendValidation(t *testing.T) {
	t.Setenv("PRIMARY_DSN", "postgres://loom:loom@127.0.0.1:5432/loomdev")
	t.Setenv("REPLICA_DSN", "postgres://loom:loom@127.0.0.1:5433/loomdev")

	const head = `
listen: "127.0.0.1:15432"
pool:
  enabled: true
`

	const validTargets = `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
  - {name: read1, role: replica, dsn: "${REPLICA_DSN}"}
`

	cfg, err := config.Load(writeTemp(t, head+validTargets))
	if err != nil {
		t.Fatal(err)
	}

	if len(cfg.Backends) != 2 {
		t.Fatalf("got %d backends", len(cfg.Backends))
	}
	if cfg.Routing.NoHealthyReplicas != "primary" ||
		cfg.Routing.ReadAfterWrite != "primary_until_disconnect" {
		t.Fatalf("unexpected routing defaults: %+v", cfg.Routing)
	}

	// The legacy single backend stays empty; the primary target supplies it.
	primary := cfg.PrimaryBackend()
	//nolint:gosec // test fixture, not a real credential
	if string(primary.DSN) != "postgres://loom:loom@127.0.0.1:5432/loomdev" {
		t.Fatalf("primary target not selected: %q", primary.DSN)
	}

	appended := map[string]string{
		"legacy backend alongside targets": "backend: {dsn: '${PRIMARY_DSN}'}\n",
		"unknown fallback policy":          "routing: {no_healthy_replicas: mystery}\n",
		"unknown consistency policy":       "routing: {read_after_write: mystery}\n",
	}
	for name, extra := range appended {
		if _, err := config.Load(writeTemp(t, head+validTargets+extra)); err == nil {
			t.Errorf("%s: invalid configuration accepted", name)
		}
	}

	replaced := map[string]string{ //nolint:gosec // test fixtures, not real credentials
		"duplicate address": `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
  - {name: read1, role: replica, dsn: "${PRIMARY_DSN}"}
`,
		"mismatched database": `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
  - {name: read1, role: replica, dsn: "postgres://loom:loom@127.0.0.1:5433/other"}
`,
		"mismatched user": `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
  - {name: read1, role: replica, dsn: "postgres://reader:reader@127.0.0.1:5433/loomdev"}
`,
		"invalid name": `
backends:
  - {name: Bad-Name, role: primary, dsn: "${PRIMARY_DSN}"}
`,
		"two primaries": `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
  - {name: read1, role: primary, dsn: "${REPLICA_DSN}"}
`,
		"missing primary": `
backends:
  - {name: read1, role: replica, dsn: "${REPLICA_DSN}"}
`,
		"targets without pooling": `
backends:
  - {name: main, role: primary, dsn: "${PRIMARY_DSN}"}
`,
	}
	for name, body := range replaced {
		withPool := head + body
		if name == "targets without pooling" {
			withPool = `
listen: "127.0.0.1:15432"` + body
		}
		if _, err := config.Load(writeTemp(t, withPool)); err == nil {
			t.Errorf("%s: invalid configuration accepted", name)
		}
	}
}

func TestHealthConfigValidation(t *testing.T) {
	t.Setenv("PRIMARY_DSN", "postgres://loom:loom@127.0.0.1:5432/loomdev")

	base := `
listen: "127.0.0.1:15432"
backend: {dsn: "${PRIMARY_DSN}"}
`

	cfg, err := config.Load(writeTemp(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Health.Interval.Duration != time.Second ||
		cfg.Health.Timeout.Duration != 500*time.Millisecond ||
		cfg.Health.RecoverySuccesses != 2 {
		t.Fatalf("unexpected health defaults: %+v", cfg.Health)
	}

	for _, value := range []string{
		"{interval: 0s}",
		"{interval: 2ms}",
		"{timeout: 2s}",
		"{recovery_successes: 0}",
		"{recovery_successes: 11}",
	} {
		if _, err := config.Load(writeTemp(t, base+"health: "+value+"\n")); err == nil {
			t.Errorf("invalid health limits accepted: %s", value)
		}
	}
}

func TestClientTLSConfiguration(t *testing.T) {
	t.Setenv("TLS_DSN", "postgres://loom@localhost/loomdev")

	base := "listen: 127.0.0.1:15432\nbackend: {dsn: '${TLS_DSN}'}\n"

	for _, extra := range []string{
		"client_tls: {cert_file: cert.pem}\n",
		"client_tls: {key_file: key.pem}\n",
		"client_tls: {allow_plaintext: true}\n",
	} {
		if _, err := config.Load(writeTemp(t, base+extra)); err == nil {
			t.Errorf("invalid TLS configuration accepted: %s", extra)
		}
	}

	cfg, err := config.Load(writeTemp(t, base+"client_tls: {cert_file: cert.pem, key_file: key.pem}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientTLS.AllowPlaintext {
		t.Fatal("TLS enabled with an insecure plaintext default")
	}
}

func TestBackendTLSModeValidation(t *testing.T) {
	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full", "bad"} {
		t.Setenv("TLS_MODE_DSN", "postgres://loom@localhost/loomdev?sslmode="+mode)

		_, err := config.Load(writeTemp(t,
			"listen: 127.0.0.1:15432\nbackend: {dsn: '${TLS_MODE_DSN}'}\n",
		))
		if mode == "bad" && err == nil {
			t.Fatalf("unknown backend sslmode %q accepted at load time", mode)
		}
		if mode != "bad" && err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func TestMalformedBackendTLSQueryRejected(t *testing.T) {
	t.Setenv("MALFORMED_TLS_DSN", "postgres://loom@localhost/db?sslmode=verify-full;sslrootcert=/ca.pem")

	_, err := config.Load(writeTemp(t,
		"listen: 127.0.0.1:15432\nbackend: {dsn: '${MALFORMED_TLS_DSN}'}\n",
	))
	if err == nil {
		t.Fatal("malformed strict-mode query accepted")
	}
}
