package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Format controls the output format of the logger.
type Format string

const (
	// FormatJSON emits newline-delimited JSON (production default).
	FormatJSON Format = "json"
	// FormatText emits human-readable key=value lines (local/dev mode).
	FormatText Format = "text"
)

// Config controls how the logger is constructed.
type Config struct {
	// Level is the minimum log level: "debug", "info", "warn", or "error".
	// Defaults to "info" when empty.
	Level string
	// Format is the output format: "json" (default) or "text".
	Format Format
}

// New constructs a *slog.Logger from cfg.
func New(cfg Config) *slog.Logger {
	level := parseLevel(cfg.Level)
	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler
	if strings.ToLower(string(cfg.Format)) == string(FormatText) {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	return slog.New(handler)
}

// parseLevel converts a level string to slog.Level.
func parseLevel(s string) slog.Level {
	if s == "" {
		return slog.LevelInfo
	}

	var l slog.Level
	if err := l.UnmarshalText([]byte(strings.ToLower(s))); err != nil {
		panic(`logging: unrecognised log level "` + s + `"; valid values are: debug, info, warn, error`)
	}

	return l
}

// Secret is a string type that implements [slog.LogValuer].
// Use it for any struct field that carries a sensitive value.
type Secret string

// LogValue implements [slog.LogValuer]. Always returns "[REDACTED]".
func (s Secret) LogValue() slog.Value {
	return slog.StringValue("[REDACTED]")
}

// String returns "[REDACTED]" to prevent accidental leakage via
// fmt.Sprintf("%v", s) or similar reflection-based formatting.
func (s Secret) String() string {
	return "[REDACTED]"
}
