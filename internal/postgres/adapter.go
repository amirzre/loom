// Package postgres implements the PostgreSQL adapter using pgproto3. All wire
// types and transaction status bytes remain inside this package.
package postgres

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

const defaultMaxMessageSize = 256 * 1024 * 1024

// AdapterConfig configures direct authenticated relay or client-authenticated transaction pooling.
type AdapterConfig struct {
	// Cache enables explicitly allowlisted pooled result reuse. Nil disables it.
	Cache *ResultCache

	// ClientTLS enables PostgreSQL SSLRequest termination. Nil keeps the legacy
	// plaintext-only listener.
	ClientTLS *tls.Config

	// BackendTLS enables explicit direct-relay upstream encryption. Pooled mode
	// negotiates per-dialer TLS instead.
	BackendTLS *BackendTLS

	// AllowPlaintext permits unencrypted startup while ClientTLS is configured.
	// It is an explicit opt-out; the safe default refuses plaintext.
	AllowPlaintext bool

	// Router enables named multi-pool routing. Nil preserves the single-pool
	// behavior. Router requires Pool to be set.
	Router *core.Router

	// Metrics records bounded routing observations. Nil uses NoopMetrics.
	Metrics core.Metrics

	// CaptureParameters explicitly enables bounded Bind parameter snapshots.
	// False is the default.
	CaptureParameters bool

	// MaxMessageSize bounds individual messages and extended batches; zero uses 256 MiB.
	MaxMessageSize int
	// BackendAddr is the upstream address for direct authentication relay.
	BackendAddr string
	// DialTimeout bounds direct connection and startup work; zero defaults to 5s.
	DialTimeout time.Duration
	// Pool enables transaction pooling when non-nil.
	Pool *core.Pool
	// User and Database restrict pooled clients to the configured DSN identity.
	User     string
	Database string
	// Password is the password clients must present for the configured pooled
	// identity. It is verified with SCRAM-SHA-256 before a backend lease is issued.
	Password string
	// Session holds the idle-in-transaction timeout.
	Session core.SessionConfig
	// DialBackend replaces TCP dialing for deterministic protocol tests. Nil uses BackendAddr.
	DialBackend func(context.Context) (net.Conn, error)
}

// Adapter creates PostgreSQL sessions and holds immutable configuration.
type Adapter struct {
	cfg AdapterConfig
	log *slog.Logger
}

// NewAdapter constructs an adapter.
func NewAdapter(cfg AdapterConfig, log *slog.Logger) *Adapter {
	if log == nil {
		panic("postgres: nil logger")
	}
	if cfg.MaxMessageSize < 0 || cfg.DialTimeout < 0 || cfg.Session.IdleInTransactionTimeout < 0 {
		panic("postgres: invalid adapter limits")
	}
	if cfg.Pool != nil && (cfg.User == "" || cfg.Database == "" || cfg.Password == "") {
		panic("postgres: pooling requires a fixed identity and client password")
	}
	if (cfg.Router != nil || cfg.Cache != nil) && cfg.Pool == nil {
		panic("postgres: routing and caching require pooling")
	}
	if cfg.Metrics == nil {
		cfg.Metrics = core.NoopMetrics{}
	}
	if cfg.MaxMessageSize == 0 {
		cfg.MaxMessageSize = defaultMaxMessageSize
	}
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	if cfg.ClientTLS != nil {
		// Clone once so later mutation of the caller's config cannot race with
		// concurrent handshakes.
		cfg.ClientTLS = cfg.ClientTLS.Clone()
		if cfg.ClientTLS.MinVersion < tls.VersionTLS12 {
			cfg.ClientTLS.MinVersion = tls.VersionTLS12
		}
	}
	return &Adapter{cfg: cfg, log: log}
}

// Accept performs startup, preserving backend authentication in direct mode.
// Pooled mode authenticates clients as the configured identity before leasing a backend.
func (a *Adapter) Accept(ctx context.Context, client net.Conn) (core.AdapterSession, error) {
	handshakeCtx, cancel := context.WithTimeout(ctx, a.cfg.DialTimeout)
	defer cancel()

	stopClient := interruptIO(handshakeCtx, client)
	defer func() {
		if stopClient != nil {
			stopClient()
		}
	}()

	state, err := a.acceptStartup(handshakeCtx, client)
	if err != nil {
		return nil, err
	}
	client, reader, cb, startup := state.conn, state.reader, state.backend, state.message

	s := &session{
		clientReader:  reader,
		clientBackend: cb,
		clientConn:    client,
		cfg:           a.cfg,
		log:           a.log,
		prepared:      make(map[string]parseDef),
		portals:       make(map[string]string),
	}
	if a.cfg.Pool != nil {
		if err := a.validateStartup(startup); err != nil {
			a.cfg.Metrics.Counter("loom_auth_failures_total").With("client").Add(1)
			cb.Send(&pgproto3.ErrorResponse{
				Severity: "FATAL",
				Code:     "28000",
				Message:  "startup identity or settings not allowed by transaction pool",
			})
			_ = cb.Flush()
			return nil, err
		}

		if err := authenticateClient(cb, a.cfg.Password); err != nil {
			a.cfg.Metrics.Counter("loom_auth_failures_total").With("client").Add(1)
			a.log.Warn("pooled client authentication failed")
			cb.Send(&pgproto3.ErrorResponse{
				Severity: "FATAL",
				Code:     "28P01",
				Message:  "password authentication failed",
			})
			_ = cb.Flush()
			return nil, fmt.Errorf("postgres: pooled client authentication failed: %w", err)
		}
		if err := cb.SetAuthType(pgproto3.AuthTypeOk); err != nil {
			return nil, fmt.Errorf("postgres: pooled auth type: %w", err)
		}

		s.lease = core.NewSession(a.cfg.Pool, a.cfg.Session, a.log)
		s.lease.Authenticate()

		stopClient()
		stopClient = nil

		b, err := s.acquire(ctx)
		if err != nil {
			_ = s.Close()
			return nil, err
		}

		outputCtx, cancelOutput := context.WithTimeout(ctx, a.cfg.DialTimeout)
		defer cancelOutput()

		stopOutput := interruptIO(outputCtx, client)
		defer stopOutput()

		encoding := startup.Parameters["client_encoding"]
		if encoding != "" && encoding != b.ParameterStatuses()["client_encoding"] {
			_ = s.Close()
			return nil, fmt.Errorf("postgres: client encoding differs from pool")
		}
		s.clientEncoding = b.ParameterStatuses()["client_encoding"]
		s.applicationName = startup.Parameters["application_name"]

		cb.Send(&pgproto3.AuthenticationOk{})

		for name, value := range b.ParameterStatuses() {
			cb.Send(&pgproto3.ParameterStatus{Name: name, Value: value})
		}

		cb.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		cleanupCtx, cleanupCancel := context.WithTimeout(ctx, a.cfg.DialTimeout)
		err = s.lease.Complete(cleanupCtx, core.TransactionIdle)

		cleanupCancel()
		s.current = nil
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		if err := cb.Flush(); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("postgres: startup flush: %w", err)
		}
		return s, nil
	}

	var upstream net.Conn
	if a.cfg.DialBackend != nil {
		upstream, err = a.cfg.DialBackend(handshakeCtx)
	} else {
		upstream, err = (&net.Dialer{Timeout: a.cfg.DialTimeout}).DialContext(handshakeCtx, "tcp", a.cfg.BackendAddr)
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: dial: %w", err)
	}

	if a.cfg.BackendTLS != nil {
		secure, tlsErr := a.cfg.BackendTLS.upgrade(handshakeCtx, upstream, a.cfg.Metrics, a.log)
		if tlsErr != nil {
			_ = upstream.Close()
			return nil, tlsErr
		}
		upstream = secure
	}

	stopBackend := interruptIO(handshakeCtx, upstream)
	defer stopBackend()

	bf := pgproto3.NewFrontend(upstream, upstream)
	bf.SetMaxBodyLen(a.cfg.MaxMessageSize)
	bf.Send(startup)

	if err = bf.Flush(); err == nil {
		err = relayAuth(cb, bf)
	}

	if err != nil {
		_ = upstream.Close()
		return nil, fmt.Errorf("postgres: auth relay: %w", err)
	}

	s.direct = NewBackendConn(bf, upstream, a.cfg.BackendAddr)
	return s, nil
}

func (a *Adapter) validateStartup(startup *pgproto3.StartupMessage) error {
	database := startup.Parameters["database"]
	if database == "" {
		database = startup.Parameters["user"]
	}
	if startup.Parameters["user"] != a.cfg.User || database != a.cfg.Database {
		return fmt.Errorf("postgres: pooled identity mismatch")
	}

	for name := range startup.Parameters {
		switch name {
		case "user", "database", "application_name", "client_encoding":
		default:
			return fmt.Errorf("postgres: unsupported pooled startup setting %q", name)
		}
	}
	return nil
}

func relayAuth(cb *pgproto3.Backend, bf *pgproto3.Frontend) error {
	for {
		msg, err := bf.Receive()
		if err != nil {
			return fmt.Errorf("backend auth receive: %w", err)
		}

		cb.Send(msg)
		if err := cb.Flush(); err != nil {
			return fmt.Errorf("client auth flush: %w", err)
		}

		var authType uint32

		switch msg.(type) {
		case *pgproto3.ReadyForQuery:
			return nil
		case *pgproto3.ErrorResponse:
			return fmt.Errorf("backend rejected authentication")
		case *pgproto3.AuthenticationCleartextPassword:
			authType = pgproto3.AuthTypeCleartextPassword
		case *pgproto3.AuthenticationMD5Password:
			authType = pgproto3.AuthTypeMD5Password
		case *pgproto3.AuthenticationSASL:
			authType = pgproto3.AuthTypeSASL
		case *pgproto3.AuthenticationSASLContinue:
			authType = pgproto3.AuthTypeSASLContinue
		default:
			continue
		}

		if err := cb.SetAuthType(authType); err != nil {
			return fmt.Errorf("auth type: %w", err)
		}

		response, err := cb.Receive()
		if err != nil {
			return fmt.Errorf("client auth receive: %w", err)
		}

		// Channel binding cannot span two independent TLS legs, so refuse it
		// explicitly instead of relaying an unverifiable SCRAM exchange.
		if sasl, ok := response.(*pgproto3.SASLInitialResponse); ok && sasl.AuthMechanism == "SCRAM-SHA-256-PLUS" {
			cb.Send(&pgproto3.ErrorResponse{
				Severity: "FATAL",
				Code:     "0A000",
				Message: "SCRAM channel binding cannot be relayed across independent TLS connections; " +
					"configure channel_binding=disable for direct relay",
			})
			_ = cb.Flush()
			return fmt.Errorf("postgres: direct relay does not support SCRAM channel binding")
		}

		bf.Send(response)
		if err := bf.Flush(); err != nil {
			return fmt.Errorf("backend auth flush: %w", err)
		}
	}
}
