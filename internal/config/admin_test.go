package config_test

import (
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
	"golang.org/x/crypto/bcrypt"
)

const adminBase = "listen: '127.0.0.1:5432'\nbackend:\n  dsn: 'postgres://localhost/db'\n"

func TestAdminDefaults(t *testing.T) {
	cfg, err := config.Load(writeTemp(t, adminBase))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.Enabled || cfg.Admin.Listen != "127.0.0.1:8080" {
		t.Fatalf("defaults: %+v", cfg.Admin)
	}
}

func TestAdminTransportAndCredentialConfiguration(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("test-token"), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_HASH", string(hash))

	for _, tc := range []struct {
		name  string
		extra string
		ok    bool
	}{
		{
			name: "disabled",
			ok:   true,
		},
		{
			name: "no credentials or tls",
			extra: `admin:
  enabled: true
`,
		},
		{
			name: "loopback http",
			extra: `admin:
  enabled: true
  token_hash: '${ADMIN_HASH}'
  allow_insecure_local_http: true
`,
			ok: true,
		},
		{
			name: "plaintext remote",
			extra: `admin:
  enabled: true
  token_hash: '${ADMIN_HASH}'
  allow_insecure_local_http: true
  listen: '0.0.0.0:8080'
`,
		},
		{
			name: "inline hash",
			extra: `admin:
  enabled: true
  token_hash: 'inline-secret'
  allow_insecure_local_http: true
`,
		},
		{
			name: "missing transport",
			extra: `admin:
  enabled: true
  token_hash: '${ADMIN_HASH}'
`,
		},
		{
			name: "plaintext plus tls",
			extra: `admin:
  enabled: true
  token_hash: '${ADMIN_HASH}'
  allow_insecure_local_http: true
  tls_cert_file: '/tmp/cert'
  tls_key_file: '/tmp/key'
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(writeTemp(t, adminBase+tc.extra))
			if (err == nil) != tc.ok {
				t.Fatalf("success=%v error=%v", tc.ok, err)
			}
			if err != nil && strings.Contains(err.Error(), string(hash)) {
				t.Fatal("hash leaked through validation error")
			}
		})
	}
}

func TestAdminPreflightRejectsInvalidCredential(t *testing.T) {
	t.Setenv("BAD_ADMIN_HASH", "not-bcrypt")

	base := adminBase + `admin:
  enabled: true
  allow_insecure_local_http: true
`

	for _, field := range []string{
		"  token_hash: '${BAD_ADMIN_HASH}'\n",
		"  credentials_file: '/does/not/exist'\n",
	} {
		if _, err := config.Load(writeTemp(t, base+field)); err == nil {
			t.Fatalf("preflight accepted unusable credentials: %s", field)
		}
	}
}
