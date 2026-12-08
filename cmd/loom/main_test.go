package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"no command", nil, 1},
		{"unknown command", []string{"unknown"}, 1},
		{"version", []string{"version"}, 0},
		{"run missing config", []string{"run"}, 1},
		{"validate missing config", []string{"validate-config"}, 1},
		{"run invalid flag", []string{"run", "-unknown"}, 1},
		{"validate invalid flag", []string{"validate-config", "-unknown"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.args); got != tc.want {
				t.Fatalf("exit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCommandsValidatePoolAndDrainListenFailure(t *testing.T) {
	for _, pooled := range []bool{false, true} {
		name := "direct"
		content := "listen: '['\nbackend:\n  dsn: postgres://loom@localhost/loomdev\n"

		if pooled {
			name = "pooled"
			content += "pool:\n  enabled: true\n  allow_unauthenticated_clients: true\n"
		}

		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}

			if got := run([]string{"validate-config", "-config", path}); got != 0 {
				t.Fatalf("validation exit = %d", got)
			}

			if got := run([]string{"run", "-config", path}); got != 1 {
				t.Fatalf("run exit = %d", got)
			}
		})
	}
}
