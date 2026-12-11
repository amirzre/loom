package auth

import (
	"bytes"
	"fmt"
	"io"

	"github.com/amirzre/loom/internal/api"
	"golang.org/x/crypto/bcrypt"
)

// HashToken reads one token from input (at most 72 bytes, optionally followed
// by one newline) and writes only its bcrypt hash. It never persists or logs
// the raw token. Provisioning is offline, not a request-path operation.
func HashToken(input io.Reader, output io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(input, 75))
	if err != nil {
		return fmt.Errorf("auth: read token")
	}
	defer clear(raw)

	raw = bytes.TrimSuffix(raw, []byte("\n"))
	raw = bytes.TrimSuffix(raw, []byte("\r"))
	if !api.ValidToken(string(raw)) {
		return fmt.Errorf("auth: token must match the 1–72 byte Bearer wire grammar")
	}

	hash, err := bcrypt.GenerateFromPassword(raw, 12)
	if err != nil {
		return fmt.Errorf("auth: hash token")
	}
	if _, err := output.Write(append(hash, '\n')); err != nil {
		return fmt.Errorf("auth: write hash: %w", err)
	}
	return nil
}
