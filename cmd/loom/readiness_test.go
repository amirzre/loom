package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/config"
	"github.com/amirzre/loom/internal/core"
)

// readinessBackend extends reloadBackend with controllable ping and close
// outcomes so each probe failure phase can be exercised independently.
type readinessBackend struct {
	reloadBackend
	ping     func(context.Context) error
	closeErr error
}

func (b *readinessBackend) Ping(ctx context.Context) error { return b.ping(ctx) }

func (b *readinessBackend) Close() error {
	_ = b.reloadBackend.Close()
	return b.closeErr
}

// readinessDialer adapts a function to core.BackendDialer.
type readinessDialer func(context.Context) (core.Backend, error)

func (d readinessDialer) Dial(ctx context.Context) (core.Backend, error) {
	return d(ctx)
}

func TestReadinessRequiresQueryAndClosesBackend(t *testing.T) {
	for _, phase := range []string{"success", "dial", "query", "close", "timeout"} {
		t.Run(phase, func(t *testing.T) {
			failure := errors.New("private-secret")

			b := &readinessBackend{
				ping: func(ctx context.Context) error {
					switch phase {
					case "query":
						return failure
					case "timeout":
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				},
			}
			if phase == "close" {
				b.closeErr = failure
			}

			dial := readinessDialer(func(context.Context) (core.Backend, error) {
				if phase == "dial" {
					return nil, failure
				}
				return b, nil
			})

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()

			err := checkBackendReady(ctx, dial)
			if (err == nil) != (phase == "success") {
				t.Fatalf("phase %s returned %v", phase, err)
			}
			if phase != "dial" && !b.closed.Load() {
				t.Fatal("probe leaked backend")
			}
			if phase == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("lost deadline cause")
			}
		})
	}
}

func TestReadinessFlagsAndConfigDiagnosticsRedacted(t *testing.T) {
	p := filepath.Join(t.TempDir(), "private-secret.yaml")
	content := "listen: 127.0.0.1:15432\nbackend: {dsn: 'private-secret'}\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"-h"},
		{"-timeout", "private-secret"},
		{"-config", p},
		{"-config", p, "-timeout", "0s"},
		{"private-secret"},
	}

	for _, args := range cases {
		var logs bytes.Buffer
		code := runReadiness(context.Background(), args, &logs)

		wantSuccess := len(args) == 1 && args[0] == "-h"
		if (code == 0) != wantSuccess {
			t.Fatalf("args %v: exit = %d", args, code)
		}
		if strings.Contains(logs.String(), "private-secret") {
			t.Fatalf("probe diagnostic leaked arguments or config: %s", logs.String())
		}
	}

	if got := run([]string{"readiness", "-h"}); got != 0 {
		t.Fatalf("readiness dispatch absent: exit = %d", got)
	}
}

func TestStartupAndValidationNeverRenderExpandedSecrets(t *testing.T) {
	t.Setenv("LOOM_PRIVATE_CONFIG", "private-configuration-secret")

	p := filepath.Join(t.TempDir(), "bad.yaml")
	content := "" +
		"listen: 127.0.0.1:15432\n" +
		"backend: {dsn: 'postgres://x@localhost/db'}\n" +
		"log: {level: '${LOOM_PRIVATE_CONFIG}'}\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"run", "validate-config"} {
		old := os.Stderr
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}

		os.Stderr = writer
		code := run([]string{command, "-config", p})
		os.Stderr = old

		_ = writer.Close()
		output, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}

		if code == 0 {
			t.Fatalf("%s accepted invalid configuration", command)
		}
		if strings.Contains(string(output), "private-configuration-secret") {
			t.Fatalf("%s leaked expanded configuration: %s", command, output)
		}
	}
}

func TestSafeConfigDiagnosticsPreserveTrustedParserLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad-type.yaml")
	content := "" +
		"listen: 127.0.0.1:15432\n" +
		"backend: {dsn: 'postgres://a@localhost/db?sslmode=disable'}\n" +
		"pool:\n" +
		"  max_size: private-value\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := config.Load(p)
	if err == nil {
		t.Fatal("invalid type accepted")
	}

	safe := safeConfigLoadError(err).Error()
	if !strings.Contains(safe, "line 4") || strings.Contains(safe, "private-value") {
		t.Fatalf("missing line or leaked value: %s", safe)
	}
}

func TestSafeConfigDiagnosticsPreserveSyntaxLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "syntax.yaml")
	content := "listen: 127.0.0.1:15432\nbackend:\n  dsn: :\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := config.Load(p)
	if err == nil {
		t.Fatal("invalid syntax accepted")
	}

	if safe := safeConfigLoadError(err).Error(); !strings.Contains(safe, "line 3") {
		t.Fatalf("parser line lost: %s", safe)
	}
}
