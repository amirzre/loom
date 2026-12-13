package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
)

func TestLoadContextBoundsAndCancellation(t *testing.T) {
	path := writeTemp(t, "listen: 127.0.0.1:15432\nbackend: {dsn: 'postgres://u@localhost/db'}\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := config.LoadContext(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled load: %v", err)
	}

	if _, err := config.LoadContext(context.Background(), path); err != nil {
		t.Fatal(err)
	}

	oversize := strings.Repeat("#", (1<<20)+1)
	if err := os.WriteFile(path, []byte(oversize), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadContext(context.Background(), path); err == nil {
		t.Fatal("oversized config accepted")
	}
}

func TestLoadContextAllowsRegularSymlink(t *testing.T) {
	path := writeTemp(t, "listen: 127.0.0.1:15432\nbackend: {dsn: 'postgres://u@localhost/db'}\n")

	link := filepath.Join(t.TempDir(), "linked.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}

	if _, err := config.LoadContext(context.Background(), link); err != nil {
		t.Fatal(err)
	}
}
