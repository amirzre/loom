package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestLevelSetChangesLoggerFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger, level := newWithWriter(Config{Level: "info"}, &buf)

	logger.Debug("hidden before")
	if strings.Contains(buf.String(), "hidden before") {
		t.Fatal("debug message emitted at info level")
	}

	if err := level.Set("debug"); err != nil {
		t.Fatal(err)
	}
	logger.Debug("visible after")
	if !strings.Contains(buf.String(), "visible after") {
		t.Fatal("debug message filtered after level change")
	}
	if level.Level() != slog.LevelDebug || level.String() != "debug" {
		t.Fatalf("level = %v (%q)", level.Level(), level.String())
	}
}

func TestLevelSetRejectsInvalidAndKeepsCurrent(t *testing.T) {
	var buf bytes.Buffer
	logger, level := newWithWriter(Config{Level: "warn"}, &buf)

	if err := level.Set("verbose"); err == nil || !strings.Contains(err.Error(), "verbose") {
		t.Fatalf("invalid level error = %v", err)
	}
	if level.Level() != slog.LevelWarn {
		t.Fatalf("level changed to %v after rejection", level.Level())
	}
	logger.Info("still filtered")
	if strings.Contains(buf.String(), "still filtered") {
		t.Fatal("rejected level change altered filtering")
	}

	// An empty name means the documented info default.
	if err := level.Set(""); err != nil {
		t.Fatal(err)
	}
	if level.Level() != slog.LevelInfo {
		t.Fatalf("empty level = %v, want info", level.Level())
	}
}

func TestNewWithLevelDefaultsAndTextFormat(t *testing.T) {
	var buf bytes.Buffer
	logger, level := newWithWriter(Config{Format: FormatText}, &buf)

	if level.Level() != slog.LevelInfo {
		t.Fatalf("default level = %v, want info", level.Level())
	}

	logger.Info("readable")
	if !strings.Contains(buf.String(), "level=INFO msg=readable") {
		t.Fatalf("text output = %q", buf.String())
	}
}
