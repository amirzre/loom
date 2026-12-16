package logging

import (
	"fmt"
	"io"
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

// New constructs a *slog.Logger from cfg. The returned level is fixed.
//
// Use [NewWithLevel] when the level must change at runtime.
func New(cfg Config) *slog.Logger {
	logger, _ := NewWithLevel(cfg)
	return logger
}

// NewWithLevel constructs a *slog.Logger together with the concurrency-safe
// [Level] that controls its minimum level. An unrecognised cfg.Level panics,
// matching [New], so startup misconfiguration fails fast. The logger writes to
// os.Stdout.
func NewWithLevel(cfg Config) (*slog.Logger, *Level) {
	return newWithWriter(cfg, os.Stdout)
}

// NewWithWriter constructs a logger writing to w instead of stdout, so CLI
// reports can have a clean output stream. It panics for nil w or invalid levels.
func NewWithWriter(cfg Config, w io.Writer) *slog.Logger {
	if w == nil {
		panic("logging: writer is required")
	}
	logger, _ := newWithWriter(cfg, w)
	return logger
}

// newWithWriter is the shared constructor; tests supply their own writer.
func newWithWriter(cfg Config, w io.Writer) (*slog.Logger, *Level) {
	level := &Level{}
	if err := level.Set(cfg.Level); err != nil {
		panic(err.Error())
	}

	opts := &slog.HandlerOptions{Level: &level.value}

	var handler slog.Handler
	if strings.ToLower(string(cfg.Format)) == string(FormatText) {
		handler = slog.NewTextHandler(w, opts)
	} else {
		handler = slog.NewJSONHandler(w, opts)
	}

	return slog.New(handler), level
}

// Level is a runtime-adjustable minimum level shared with a logger built by
// [NewWithLevel]. Its methods are safe for concurrent use with logging.
type Level struct {
	value slog.LevelVar
}

// Set changes the minimum level from a case-insensitive name: debug, info,
// warn, or error. An empty name selects info. On an unrecognised name it
// returns an error and leaves the current level unchanged.
func (l *Level) Set(name string) error {
	parsed, err := parseLevel(name)
	if err != nil {
		return err
	}
	l.value.Set(parsed)
	return nil
}

// Level returns the current minimum level.
func (l *Level) Level() slog.Level { return l.value.Level() }

// String returns the current minimum level as a lowercase name.
func (l *Level) String() string { return strings.ToLower(l.value.Level().String()) }

// parseLevel converts a level string to slog.Level. An empty string means info.
func parseLevel(s string) (slog.Level, error) {
	if s == "" {
		return slog.LevelInfo, nil
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(s))); err != nil {
		return 0, fmt.Errorf(
			`logging: unrecognised log level %q; valid values are: debug, info, warn, error`,
			s,
		)
	}
	return level, nil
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
