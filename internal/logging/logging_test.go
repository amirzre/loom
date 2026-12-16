package logging_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/logging"
)

func TestJSONFormat(t *testing.T) {
	l := logging.New(logging.Config{Level: "info", Format: logging.FormatJSON})
	if l == nil {
		t.Fatal("expected non-nil logger")
	}
}

func TestTextFormat(t *testing.T) {
	l := logging.New(logging.Config{Level: "debug", Format: logging.FormatText})
	if l == nil {
		t.Fatal("expected non-nil logger")
	}
}

func TestDefaultLevel(t *testing.T) {
	l := logging.New(logging.Config{})
	if l == nil {
		t.Fatal("expected non-nil logger for zero Config")
	}
}

func TestInvalidLevelPanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic for invalid log level, got none")
		}
		msg, ok := r.(string)
		if !ok {
			t.Fatalf("expected panic value to be a string, got %T", r)
		}
		if !strings.Contains(msg, "bogus") {
			t.Errorf("panic message should contain the invalid level name; got: %s", msg)
		}
	}()
	logging.New(logging.Config{Level: "bogus"})
}

func TestSecretLogValue(t *testing.T) {
	s := logging.Secret("supersecret")
	got := s.LogValue()
	if got.String() != "[REDACTED]" {
		t.Errorf("LogValue().String() = %q; want [REDACTED]", got.String())
	}
}

func TestSecretString(t *testing.T) {
	s := logging.Secret("supersecret")
	if s.String() != "[REDACTED]" {
		t.Errorf("String() = %q; want [REDACTED]", s.String())
	}
}

func TestSecretNotLeakedInLog(t *testing.T) {
	password := logging.Secret("hunter2")

	var buf bytes.Buffer
	handler := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := slog.New(handler)

	logger.Info("connecting", "user", "alice", "password", password)

	output := buf.String()
	if strings.Contains(output, "hunter2") {
		t.Errorf("log output contains the raw secret; output: %s", output)
	}
	if !strings.Contains(output, "[REDACTED]") {
		t.Errorf("log output does not contain [REDACTED]; output: %s", output)
	}
}

func TestNewWithWriterRoutesStructuredLogs(t *testing.T) {
	var out bytes.Buffer
	logger := logging.NewWithWriter(logging.Config{}, &out)
	logger.Info("bench lifecycle", "password", logging.Secret("private-secret"))
	if !strings.Contains(out.String(), "bench lifecycle") ||
		strings.Contains(out.String(), "private-secret") {
		t.Fatal("writer lost log or redaction")
	}
}
