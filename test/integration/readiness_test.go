//go:build integration

package integration

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReadinessCLIAuthenticatesAndRejectsBadPrimary runs the compiled readiness
// probe against the configured Postgres fixture and checks that only a real
// authenticated ping succeeds and no credential reaches the output.
func TestReadinessCLIAuthenticatesAndRejectsBadPrimary(t *testing.T) {
	binary := os.Getenv("LOOM_TEST_BINARY")
	if binary == "" {
		t.Skip("set LOOM_TEST_BINARY")
	}

	original := hardeningDSN(t)

	kinds := []string{"valid", "bad_password", "unreachable", "named_primary", "valid_tls", "bad_tls"}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			source := original
			if kind == "valid_tls" || kind == "bad_tls" {
				source = os.Getenv("LOOM_TEST_TLS_POSTGRES_DSN")
				if source == "" {
					t.Skip("set LOOM_TEST_TLS_POSTGRES_DSN")
				}
			}

			u, err := url.Parse(source)
			if err != nil {
				t.Fatal(err)
			}

			if kind == "bad_password" {
				u.User = url.UserPassword(u.User.Username(), "private-readiness-secret")
			}
			if kind == "bad_tls" {
				_, root := tlsFixture(t)
				q := u.Query()
				q.Set("sslrootcert", root)
				u.RawQuery = q.Encode()
			}
			if kind == "unreachable" {
				u.Host = "127.0.0.1:1"
			}

			text := "listen: 127.0.0.1:15432\nbackend:\n  dsn: '${LOOM_READINESS_DSN}'\n"
			if kind == "named_primary" {
				text = "" +
					"listen: 127.0.0.1:15432\n" +
					"backends:\n" +
					"  - {name: main, role: primary, dsn: '${LOOM_READINESS_DSN}'}\n" +
					"pool: {enabled: true, allow_unauthenticated_clients: true}\n"
			}

			p := filepath.Join(t.TempDir(), "probe.yaml")
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			//nolint:gosec // explicit local integration executable
			cmd := exec.CommandContext(ctx, binary, "readiness", "-config", p, "-timeout", "500ms")
			cmd.Env = append(os.Environ(), "LOOM_READINESS_DSN="+u.String())

			output, err := cmd.CombinedOutput()
			wantSuccess := kind == "valid" || kind == "named_primary" || kind == "valid_tls"
			if (err == nil) != wantSuccess {
				t.Fatalf("%s probe: %v output=%s", kind, err, output)
			}
			if strings.Contains(string(output), "private-readiness-secret") {
				t.Fatal("probe leaked driver credentials")
			}
			if ctx.Err() != nil {
				t.Fatal("probe exceeded its operation budget")
			}
		})
	}
}
