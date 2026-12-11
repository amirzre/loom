// Package auth provides bounded bcrypt verification for administration
// credentials.
package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/amirzre/loom/internal/api"
	"golang.org/x/crypto/bcrypt"
)

// ErrInvalid hides all credential mismatch details.
var ErrInvalid = errors.New("auth: invalid credentials")

var bcryptHashPattern = regexp.MustCompile(`^\$2[aby]\$(10|11|12)\$[./A-Za-z0-9]{53}$`)

// Store owns an immutable bcrypt hash and four bounded comparison slots.
// It starts no goroutines and stores no raw token.
type Store struct {
	hash  []byte
	slots chan struct{}
}

// New validates a bcrypt hash with cost 10–12 before constructing a verifier.
func New(hash string) (*Store, error) {
	if !bcryptHashPattern.MatchString(hash) {
		return nil, fmt.Errorf("auth: invalid bcrypt hash")
	}

	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil || cost < 10 || cost > 12 {
		return nil, fmt.Errorf("auth: bcrypt cost must be 10 through 12")
	}

	return &Store{hash: []byte(hash), slots: make(chan struct{}, 4)}, nil
}

// LoadFile reads at most 4 KiB from a private regular credentials file.
// Its contents are a single bcrypt hash, with optional surrounding whitespace.
func LoadFile(path string) (*Store, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("auth: open credential file")
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("auth: credential file must be a private regular file")
	}

	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 {
		return nil, fmt.Errorf("auth: credential file exceeds 4096 bytes or cannot be read")
	}

	return New(strings.TrimSpace(string(data)))
}

// Authenticate checks cancellation and bounds noncancelable bcrypt CPU work.
// Saturation returns api.ErrBusy; wrong credentials return only ErrInvalid.
func (s *Store) Authenticate(ctx context.Context, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !api.ValidToken(token) {
		return ErrInvalid
	}

	select {
	case s.slots <- struct{}{}:
	default:
		return api.ErrBusy
	}
	defer func() { <-s.slots }()

	err := bcrypt.CompareHashAndPassword(s.hash, []byte(token))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return ErrInvalid
	}
	return nil
}

// LogValue hides the stored hash and all implementation details.
func (s *Store) LogValue() slog.Value {
	return slog.StringValue("[REDACTED]")
}
