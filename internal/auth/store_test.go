package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/amirzre/loom/internal/api"
	"golang.org/x/crypto/bcrypt"
)

func TestStoreCredentialsAndBounds(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("test-token"), 10)
	if err != nil {
		t.Fatal(err)
	}

	store, err := New(string(hash))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Authenticate(context.Background(), "test-token"); err != nil {
		t.Fatal(err)
	}

	for _, token := range []string{"", "wrong", string(make([]byte, 73))} {
		if !errors.Is(store.Authenticate(context.Background(), token), ErrInvalid) {
			t.Fatal("invalid token accepted")
		}
	}

	for range 4 {
		store.slots <- struct{}{}
	}
	if !errors.Is(store.Authenticate(context.Background(), "test-token"), api.ErrBusy) {
		t.Fatal("unbounded comparisons")
	}
	for range 4 {
		<-store.slots
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(store.Authenticate(ctx, "test-token"), context.Canceled) {
		t.Fatal("cancellation ignored")
	}

	if _, err := New("not-a-hash"); err == nil {
		t.Fatal("invalid hash accepted")
	}
	low, err := bcrypt.GenerateFromPassword([]byte("x"), 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(string(low)); err == nil {
		t.Fatal("low cost accepted")
	}
}

func TestCredentialFileBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(path, make([]byte, 4097), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("oversized file accepted")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("test-token"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, hash, 0o600); err != nil {
		t.Fatal(err)
	}
	// Go's Windows mode bits do not express an ACL privacy guarantee. The
	// loader must fail closed there; use an environment hash instead.
	if runtime.GOOS == "windows" {
		if _, err := LoadFile(path); err == nil {
			t.Fatal("Windows credential file accepted without an ACL contract")
		}
		return
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("public file accepted")
	}

	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkAuthenticate(b *testing.B) {
	hash, err := bcrypt.GenerateFromPassword([]byte("test-token"), 10)
	if err != nil {
		b.Fatal(err)
	}
	store, err := New(string(hash))
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for b.Loop() {
		if err := store.Authenticate(context.Background(), "test-token"); err != nil {
			b.Fatal(err)
		}
	}
}
