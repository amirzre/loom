package postgres

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
)

// ErrBackendTLS identifies a failed backend encryption negotiation or handshake.
var ErrBackendTLS = errors.New("postgres: backend TLS failed")

// BackendTLS describes immutable encryption settings for a direct upstream.
// A verification failure never falls back to plaintext.
type BackendTLS struct {
	// Config verifies the upstream according to the selected sslmode.
	Config *tls.Config
	// Optional permits plaintext only when a prefer-mode server answers N.
	Optional bool
	// Direct enables PostgreSQL direct TLS negotiation with ALPN.
	Direct bool
}

// backendSettings is the parsed, bounded TLS policy for one backend DSN.
type backendSettings struct {
	tlsConfig      *tls.Config
	mode, cleanDSN string
	direct         bool
}

// parseBackendSettings parses dsn using the OS account's default PostgreSQL
// certificate directory (libpq's ~/.postgresql convention).
func parseBackendSettings(dsn string) (*backendSettings, error) {
	dir := ""
	if account, err := user.Current(); err == nil {
		dir = filepath.Join(account.HomeDir, ".postgresql")
		if runtime.GOOS == "windows" {
			dir = filepath.Join(os.Getenv("APPDATA"), "postgresql")
		}
	}
	return parseBackendSettingsWithDefaults(dsn, dir)
}

// parseBackendSettingsWithDefaults resolves sslmode, CA, and client identity
// from the URL, then PG* environment variables, then default files. It rejects
// multi-host, service, and SNI policies it cannot verify consistently.
func parseBackendSettingsWithDefaults(dsn, defaultDir string) (*backendSettings, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return nil, fmt.Errorf("postgres: backend TLS requires a PostgreSQL URL")
	}

	q, queryErr := url.ParseQuery(u.RawQuery)
	if queryErr != nil {
		return nil, fmt.Errorf("postgres: malformed backend URL query")
	}
	if strings.Contains(u.Hostname(), ",") {
		return nil, fmt.Errorf("postgres: multi-host URLs unsupported; configure one host per backend")
	}
	if q.Has("service") || q.Has("servicefile") || os.Getenv("PGSERVICE") != "" {
		return nil, fmt.Errorf("postgres: service-based URL policy unsupported; configure TLS explicitly")
	}

	defaults := map[string]string{}
	exists := func(name string) (bool, error) {
		_, err := os.Stat(filepath.Join(defaultDir, name)) //nolint:gosec // OS-account dir and fixed TLS filenames
		if err == nil {
			return true, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("postgres: default TLS material inaccessible")
	}
	if defaultDir != "" {
		root, err := exists("root.crt")
		if err != nil {
			return nil, err
		}
		if root {
			defaults["sslrootcert"] = filepath.Join(defaultDir, "root.crt")
		}

		cert, err := exists("postgresql.crt")
		if err != nil {
			return nil, err
		}
		key, err := exists("postgresql.key")
		if err != nil {
			return nil, err
		}
		if cert && key {
			defaults["sslcert"] = filepath.Join(defaultDir, "postgresql.crt")
			defaults["sslkey"] = filepath.Join(defaultDir, "postgresql.key")
		}
	}

	setting := func(key, env string) string {
		if q.Has(key) {
			return q.Get(key)
		}
		if value := os.Getenv(env); value != "" {
			return value
		}
		return defaults[key]
	}

	mode := setting("sslmode", "PGSSLMODE")
	if mode == "" {
		mode = "prefer"
	}
	switch mode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return nil, fmt.Errorf("postgres: unsupported backend sslmode")
	}

	negotiation := q.Get("sslnegotiation")
	if negotiation != "" && negotiation != "postgres" && negotiation != "direct" {
		return nil, fmt.Errorf("postgres: unsupported backend sslnegotiation")
	}
	if q.Get("sslsni") != "" && q.Get("sslsni") != "1" {
		return nil, fmt.Errorf("postgres: sslsni override is unsupported")
	}

	root := setting("sslrootcert", "PGSSLROOTCERT")
	if root == "system" {
		// System roots always mean full verification, even alongside disable.
		mode = "verify-full"
	}

	settings := &backendSettings{mode: mode, direct: negotiation == "direct"}

	if mode != "disable" {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}

		if root != "" && root != "system" {
			raw, err := readTLSFile(root)
			if err != nil {
				return nil, fmt.Errorf("postgres: backend CA file unavailable or invalid")
			}
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(raw) {
				return nil, fmt.Errorf("postgres: backend CA file contains no certificates")
			}
			cfg.RootCAs = roots
		}
		if root == "system" {
			settings.mode = mode
		}

		if mode == "verify-ca" || (mode == "require" && root != "") {
			// verify-ca intentionally excludes hostname checks; chain validation
			// still runs. require with a CA follows libpq's verify-ca semantics.
			cfg.InsecureSkipVerify = true //nolint:gosec // explicit VerifyConnection validates the chain
			cfg.VerifyConnection = func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return fmt.Errorf("postgres: missing backend certificate")
				}
				intermediates := x509.NewCertPool()
				for _, cert := range state.PeerCertificates[1:] {
					intermediates.AddCert(cert)
				}
				_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
					Roots:         cfg.RootCAs,
					Intermediates: intermediates,
				})
				return err
			}
		} else if mode != "verify-full" {
			// libpq-compatible require/prefer/allow modes omit identity checks.
			cfg.InsecureSkipVerify = true //nolint:gosec // explicit libpq-compatible mode
		}

		certFile := setting("sslcert", "PGSSLCERT")
		keyFile := setting("sslkey", "PGSSLKEY")
		if (certFile == "") != (keyFile == "") {
			return nil, fmt.Errorf("postgres: backend sslcert and sslkey must be paired")
		}
		if certFile != "" {
			cert, err := readTLSFile(certFile)
			if err != nil {
				return nil, fmt.Errorf("postgres: backend client certificate unavailable")
			}
			key, err := readTLSFile(keyFile)
			if err != nil {
				return nil, fmt.Errorf("postgres: backend client key unavailable")
			}
			pair, err := tls.X509KeyPair(cert, key)
			if err != nil {
				return nil, fmt.Errorf("postgres: backend client certificate/key invalid")
			}
			cfg.Certificates = []tls.Certificate{pair}
		}

		if settings.direct {
			cfg.NextProtos = []string{"postgresql"}
		}
		settings.tlsConfig = cfg
	}

	// TLS is negotiated by the owned dial callback, before pgconn sends startup.
	// Explicit empty values also prevent environment TLS files from being reread.
	q.Set("sslmode", "disable")
	for _, key := range []string{"sslrootcert", "sslcert", "sslkey", "sslpassword"} {
		q.Set(key, "")
	}
	q.Del("sslnegotiation")
	q.Del("sslsni")
	u.RawQuery = q.Encode()
	settings.cleanDSN = u.String()

	return settings, nil
}

// LoadBackendTLS loads explicit direct-mode DSN encryption settings. An omitted
// sslmode preserves legacy plaintext direct relay; pooled defaults remain prefer.
// disable and allow retain plaintext direct behavior, and CA verification is
// always explicit.
func LoadBackendTLS(dsn string) (*BackendTLS, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: invalid backend URL")
	}
	q, queryErr := url.ParseQuery(u.RawQuery)
	if queryErr != nil {
		return nil, fmt.Errorf("postgres: malformed backend URL query")
	}
	if strings.Contains(u.Hostname(), ",") ||
		q.Has("service") ||
		q.Has("servicefile") ||
		os.Getenv("PGSERVICE") != "" {
		return nil, fmt.Errorf("postgres: use a single-host URL with explicit TLS policy")
	}
	if !q.Has("sslmode") && !q.Has("sslrootcert") {
		return nil, nil
	}

	settings, err := parseBackendSettings(dsn)
	if err != nil {
		return nil, err
	}
	if settings.mode == "disable" || settings.mode == "allow" {
		return nil, nil
	}

	return &BackendTLS{
		Config:   settings.tlsConfig,
		Optional: settings.mode == "prefer" && !settings.direct,
		Direct:   settings.direct,
	}, nil
}

// upgrade negotiates backend TLS on conn and returns the encrypted connection.
// A prefer-mode server answer of N keeps the plaintext connection only when the
// policy explicitly allows it; every verification failure is terminal and typed.
func (settings *BackendTLS) upgrade(
	ctx context.Context,
	conn net.Conn,
	metrics core.Metrics,
	log *slog.Logger,
) (result net.Conn, resultErr error) {
	defer func() {
		if resultErr != nil {
			if err := ctx.Err(); err != nil {
				resultErr = errors.Join(resultErr, err)
			} else if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
				resultErr = errors.Join(resultErr, context.DeadlineExceeded)
			}
		}

		if resultErr != nil {
			metrics.Counter("loom_tls_handshake_failures_total").With("backend").Add(1)
			if log != nil {
				log.Warn("backend TLS handshake failed; check sslmode, CA trust and certificate hostname")
			}
		}
	}()

	stop := interruptIO(ctx, conn)
	defer stop()

	if !settings.Direct {
		var request [8]byte
		binary.BigEndian.PutUint32(request[:4], 8)
		binary.BigEndian.PutUint32(request[4:], 80877103)
		if _, err := conn.Write(request[:]); err != nil {
			return nil, fmt.Errorf("%w: send SSLRequest", ErrBackendTLS)
		}

		var response [1]byte
		if _, err := io.ReadFull(conn, response[:]); err != nil {
			return nil, fmt.Errorf("%w: read SSL response", ErrBackendTLS)
		}
		if response[0] == 'N' && settings.Optional {
			return conn, nil
		}
		if response[0] != 'S' {
			return nil, fmt.Errorf("%w: server refused encryption", ErrBackendTLS)
		}
	}

	cfg := settings.Config.Clone()
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}

	secure := tls.Client(conn, cfg)
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("%w: certificate or protocol negotiation failed", ErrBackendTLS)
	}
	if settings.Direct && secure.ConnectionState().NegotiatedProtocol != "postgresql" {
		return nil, fmt.Errorf("%w: PostgreSQL ALPN was not selected", ErrBackendTLS)
	}
	return secure, nil
}
