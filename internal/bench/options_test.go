package bench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func optionsForTest() Options {
	options := DefaultOptions()
	options.Target = "localhost:5432"
	return options
}

func TestOptionsValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Options)
	}{
		{"target", func(o *Options) { o.Target = "postgres://user:secret@host/db" }},
		{"port", func(o *Options) { o.Target = "localhost:0" }},
		{"negative port", func(o *Options) { o.Target = "localhost:-1" }},
		{"bad host", func(o *Options) { o.Target = "user@host:5432" }},
		{"concurrency low", func(o *Options) { o.Concurrency = 0 }},
		{"concurrency high", func(o *Options) { o.Concurrency = 257 }},
		{"duration low", func(o *Options) { o.Duration = 99 * time.Millisecond }},
		{"duration high", func(o *Options) { o.Duration = time.Hour + 1 }},
		{"warmup negative", func(o *Options) { o.Warmup = -1 }},
		{"warmup high", func(o *Options) { o.Warmup = time.Minute + 1 }},
		{"connect timeout", func(o *Options) { o.ConnectTimeout = 0 }},
		{"query timeout", func(o *Options) { o.QueryTimeout = time.Minute + 1 }},
		{"env", func(o *Options) { o.DSNEnv = "A=B" }},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			options := optionsForTest()
			testCase.change(&options)
			if err := options.validate(); err == nil {
				t.Fatal("accepted invalid options")
			}
		})
	}

	options := optionsForTest()
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
	options.Target = "[::1]:5432"
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionConfigTargetAndTLS(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSSLMODE", "disable")
	t.Setenv("PGHOST", "unwanted")
	t.Setenv("PGPORT", "5439")

	config, err := connectionConfig("db.example:5544", "postgres://alice:password@old.example/db")
	if err != nil {
		t.Fatal(err)
	}
	if config.Host != "db.example" ||
		config.Port != 5544 ||
		config.User != "alice" ||
		config.Database != "db" ||
		config.Password != "password" {
		t.Fatal("target or identity changed")
	}
	if config.TLSConfig == nil ||
		config.TLSConfig.ServerName != "db.example" ||
		config.TLSConfig.InsecureSkipVerify ||
		len(config.Fallbacks) != 0 {
		t.Fatal("TLS must verify actual target without fallback")
	}

	config, err = connectionConfig(
		"[::1]:5432",
		"postgres://alice@host/db?sslmode=disable",
	)
	if err != nil || config.TLSConfig != nil || config.Host != "::1" {
		t.Fatalf("explicit local plaintext: %v", err)
	}
}

func TestConnectionConfigRejectsOverridesAndUnsafeDSN(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	unsafe := []string{
		"host=host user=alice dbname=db",
		"postgres://host/db",
		"postgres://alice@host/",
		"postgres://alice@one,two/db",
		"postgres://alice@host/db?host=evil",
		"postgres://alice@host/db?port=5555",
		"postgres://alice@host/db?user=bob",
		"postgres://alice@host/db?password=secret",
		"postgres://alice@host/db?service=evil",
		"postgres://alice@host/db?sslmode=prefer",
		"postgres://alice@host/db?sslmode=allow",
		"postgres://alice@host/db?sslmode=disable&sslmode=require",
		"postgres://alice@host/db?options=-c%20role%3Dbob",
		"postgres://alice:secret@host/db?sslrootcert=/missing-secret",
	}
	for _, dsn := range unsafe {
		t.Run(dsn, func(t *testing.T) {
			_, err := connectionConfig("localhost:5432", dsn)
			if err == nil {
				t.Fatal("accepted ambiguous/unsafe configuration")
			}
			if strings.Contains(fmt.Sprintf("%+v %#v", err, err), "secret") {
				t.Fatal("diagnostic leaked DSN or cause")
			}
		})
	}

	t.Setenv("PGSERVICE", "service")
	if _, err := connectionConfig(
		"localhost:5432",
		"postgres://alice@host/db?sslmode=disable",
	); err == nil {
		t.Fatal("accepted service")
	}
}

func TestReadQueryBoundedRegularFile(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "query.sql")
	if err := os.WriteFile(path, []byte("SELECT generate_series(1,10)"), 0600); err != nil {
		t.Fatal(err)
	}

	query, err := readQuery(context.Background(), path)
	if err != nil || query != "SELECT generate_series(1,10)" {
		t.Fatalf("read query: %v", err)
	}
	if query, err = readQuery(context.Background(), ""); err != nil || query != "SELECT 1" {
		t.Fatal("default query")
	}

	for _, data := range []string{" \n", strings.Repeat("x", (1<<20)+1)} {
		if err = os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = readQuery(context.Background(), path); err == nil {
			t.Fatal("accepted empty/oversized query")
		}
	}
	if _, err = readQuery(context.Background(), directory); err == nil {
		t.Fatal("accepted directory")
	}
	if _, err = readQuery(context.Background(), "/dev/null"); err == nil {
		t.Fatal("accepted device")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = readQuery(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestSafeErrorPreservesCauseWithoutRendering(t *testing.T) {
	cause := errors.New("private SQL password")
	err := safeError("setup", "connection", cause)
	if !errors.Is(err, cause) {
		t.Fatal("lost error identity")
	}
	for _, format := range []string{"%s", "%v", "%+v", "%#v"} {
		if strings.Contains(fmt.Sprintf(format, err), "private") {
			t.Fatal("rendered private cause")
		}
	}
}

func TestSystemRootCertCannotOverrideTLSMode(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	for _, inherited := range []bool{false, true} {
		for _, mode := range []string{"disable", "require", "verify-ca"} {
			t.Run(fmt.Sprint(inherited, "/", mode), func(t *testing.T) {
				t.Setenv("PGSSLROOTCERT", "")
				dsn := "postgres://alice@localhost/db?sslmode=" + mode
				if inherited {
					t.Setenv("PGSSLROOTCERT", "system")
				} else {
					dsn += "&sslrootcert=system"
				}
				if _, err := connectionConfig("localhost:5432", dsn); err == nil {
					t.Fatal("accepted sslrootcert=system overriding requested TLS mode")
				}
			})
		}
	}
}
