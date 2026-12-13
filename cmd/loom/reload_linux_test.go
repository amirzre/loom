//go:build linux

package main

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestReloadRejectsFIFOWithoutWaiting(t *testing.T) {
	f := newReloadFixture(t, "info", 2)

	if err := os.Remove(f.path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(f.path, 0o600); err != nil {
		t.Fatal(err)
	}

	// Release even a blocking implementation, so a regression cannot leave the
	// test process hung.
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(150 * time.Millisecond)
		file, err := os.OpenFile(f.path, os.O_RDWR|syscall.O_NONBLOCK, 0o600)
		if err == nil {
			_ = file.Close()
		}
	}()

	started := time.Now()
	err := f.reloader.Reload(context.Background())
	elapsed := time.Since(started)
	<-done

	if err == nil || elapsed > 100*time.Millisecond {
		t.Fatalf("special file reload blocked: %s %v", elapsed, err)
	}
}
