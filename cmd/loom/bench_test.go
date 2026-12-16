package main

import (
	"bytes"
	"context"
	"strings"
	"syscall"
	"testing"
)

func TestBenchFlagsSafeAndHelp(t *testing.T) {
	cases := [][]string{
		{"-h"},
		{"-help"},
		{"-concurrency", "password-secret"},
		{"-password-secret"},
		{"-target", "localhost:5432", "password-secret"},
		{"-format", "xml"},
		{"-target", "postgres://private-secret@host/db"},
		{"-target", "localhost:5432", "-duration", "1ms"},
	}
	for _, args := range cases {
		var output, diagnostic bytes.Buffer
		code := runBench(context.Background(), args, &output, &diagnostic)
		help := len(args) == 1 && (args[0] == "-h" || args[0] == "-help")
		if help && code != 0 || !help && code != 1 {
			t.Fatalf("unexpected code %d", code)
		}
		if output.Len() != 0 || strings.Contains(diagnostic.String(), "secret") {
			t.Fatalf("polluted stdout or leaked argument: %q", diagnostic.String())
		}
		if help && !strings.Contains(diagnostic.String(), "-query-timeout") {
			t.Fatal("missing flags in help")
		}
	}
}

func TestBenchSignalExitCode(t *testing.T) {
	for _, testCase := range []struct {
		signal syscall.Signal
		want   int
	}{
		{syscall.SIGINT, 130},
		{syscall.SIGTERM, 143},
	} {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(benchSignal{signal: testCase.signal})
		if got := benchExitCode(ctx, context.Canceled); got != testCase.want {
			t.Fatalf("signal exit %d want %d", got, testCase.want)
		}
	}
	if benchExitCode(context.Background(), nil) != 0 ||
		benchExitCode(context.Background(), context.DeadlineExceeded) != 1 {
		t.Fatal("bad ordinary exit code")
	}
}
