package postgres

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// ErrTLSRequired means plaintext startup was refused because client TLS is
// configured and no explicit plaintext opt-out exists.
var ErrTLSRequired = errors.New("postgres: client TLS required")

// LoadServerTLS loads a currently valid server certificate chain and matching
// private key. The result requires TLS 1.2 or newer; certificate changes are
// restart-only for the running process.
func LoadServerTLS(certFile, keyFile string) (*tls.Config, error) {
	certPEM, err := readTLSFile(certFile)
	if err != nil {
		return nil, fmt.Errorf("postgres: read TLS certificate: %w", err)
	}
	keyPEM, err := readTLSFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("postgres: read TLS key: %w", err)
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("postgres: invalid TLS certificate/key pair")
	}

	now := time.Now()
	for i, der := range pair.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("postgres: invalid TLS certificate chain")
		}
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
			return nil, fmt.Errorf("postgres: TLS certificate chain is expired or not yet valid")
		}

		if i == 0 {
			// An empty EKU list means "any usage"; a list containing only
			// unknown usages must not be treated as valid for serving.
			usable := len(cert.ExtKeyUsage) == 0 && len(cert.UnknownExtKeyUsage) == 0
			for _, usage := range cert.ExtKeyUsage {
				if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
					usable = true
				}
			}
			if !usable {
				return nil, fmt.Errorf("postgres: TLS leaf certificate does not permit server authentication")
			}
			pair.Leaf = cert
		}
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
	}, nil
}

// readTLSFile reads a bounded regular file. The nonblocking open and descriptor
// re-check keep a FIFO or swapped path from hanging startup.
func readTLSFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("TLS file unavailable")
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 1<<20 {
		return nil, fmt.Errorf("TLS material must be a regular file of at most 1 MiB")
	}

	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, fmt.Errorf("TLS material read failed or exceeds 1 MiB")
	}
	return raw, nil
}

// startupState carries the client connection and protocol decoder after the
// startup encryption negotiation, which may have replaced the raw connection
// with a TLS one.
type startupState struct {
	conn    net.Conn
	reader  *queryReader
	backend *pgproto3.Backend
	message *pgproto3.StartupMessage
}

// acceptStartup negotiates GSS/SSL requests before reading the StartupMessage.
// Only startup frames are read here: once the startup message is returned, the
// caller owns every subsequent byte. At most three messages are accepted, which
// covers GSS rejection, SSL upgrade, and startup without unbounded looping.
func (a *Adapter) acceptStartup(ctx context.Context, conn net.Conn) (*startupState, error) {
	state := &startupState{conn: conn}

	rebuild := func() {
		state.reader = &queryReader{source: state.conn, startup: true}
		state.backend = pgproto3.NewBackend(state.reader, state.conn)
		state.backend.SetMaxBodyLen(a.cfg.MaxMessageSize)
	}
	rebuild()

	sslSeen, gssSeen, encrypted := false, false, false

	for range 3 {
		msg, err := state.backend.ReceiveStartupMessage()
		if err != nil {
			return nil, fmt.Errorf("postgres: receive startup: %w", err)
		}

		switch m := msg.(type) {
		case *pgproto3.StartupMessage:
			if a.cfg.ClientTLS != nil && !encrypted && !a.cfg.AllowPlaintext {
				a.cfg.Metrics.Counter("loom_tls_handshake_failures_total").With("client").Add(1)
				a.log.Warn("plaintext client startup rejected; TLS required")
				return nil, ErrTLSRequired
			}
			state.message = m
			state.reader.startup = false
			return state, nil

		case *pgproto3.GSSEncRequest:
			if gssSeen || sslSeen || encrypted {
				return nil, fmt.Errorf("postgres: repeated or misplaced encryption request")
			}
			gssSeen = true
			if _, err := state.conn.Write([]byte{'N'}); err != nil {
				return nil, fmt.Errorf("postgres: reject GSS encryption: %w", err)
			}

		case *pgproto3.SSLRequest:
			if sslSeen || encrypted {
				return nil, fmt.Errorf("postgres: repeated SSLRequest")
			}
			sslSeen = true

			response := byte('N')
			if a.cfg.ClientTLS != nil {
				response = 'S'
			}
			if _, err := state.conn.Write([]byte{response}); err != nil {
				return nil, fmt.Errorf("postgres: SSL response: %w", err)
			}

			if a.cfg.ClientTLS == nil {
				continue
			}

			secure := tls.Server(state.conn, a.cfg.ClientTLS)
			if err := secure.HandshakeContext(ctx); err != nil {
				a.cfg.Metrics.Counter("loom_tls_handshake_failures_total").With("client").Add(1)
				a.log.Warn("client TLS handshake failed; check protocol version, cipher support and client settings")
				return nil, fmt.Errorf("postgres: client TLS handshake failed")
			}

			state.conn = secure
			encrypted = true
			rebuild()

		default:
			return nil, fmt.Errorf("postgres: unsupported startup message")
		}
	}

	return nil, fmt.Errorf("postgres: startup negotiation limit exceeded")
}
