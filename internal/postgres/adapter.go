// Package postgres implements the PostgreSQL adapter using pgproto3. All wire
// types and transaction status bytes remain inside this package.
package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

const defaultMaxMessageSize = 256 * 1024 * 1024

// AdapterConfig configures direct authenticated relay or explicit transaction pooling.
type AdapterConfig struct {
	// Router enables named multi-pool routing. Nil preserves the single-pool
	// behavior. Router requires Pool to be set.
	Router *core.Router

	// EventualReads opts out of keeping a client on the primary after a
	// potential write. False keeps later reads on the primary until disconnect.
	EventualReads bool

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
	// AllowUnauthenticatedClients explicitly opts out of client authentication in
	// pooled mode. False is the safe default. Backend DSN authentication still occurs.
	AllowUnauthenticatedClients bool
	// User and Database restrict pooled clients to the configured DSN identity.
	User     string
	Database string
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
	if cfg.Pool != nil && (!cfg.AllowUnauthenticatedClients || cfg.User == "" || cfg.Database == "") {
		panic("postgres: pooling requires explicit client auth opt-out and fixed identity")
	}
	if cfg.Router != nil && cfg.Pool == nil {
		panic("postgres: routing requires pooling")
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
	return &Adapter{cfg: cfg, log: log}
}

// Accept performs startup, preserving backend authentication in direct mode.
// Pooled mode enforces the explicit opt-out and fixed user/database restrictions.
func (a *Adapter) Accept(ctx context.Context, client net.Conn) (core.AdapterSession, error) {
	handshakeCtx, cancel := context.WithTimeout(ctx, a.cfg.DialTimeout)
	defer cancel()

	stopClient := interruptIO(handshakeCtx, client)
	defer func() {
		if stopClient != nil {
			stopClient()
		}
	}()

	reader := &queryReader{source: client, startup: true}
	cb := pgproto3.NewBackend(reader, client)
	cb.SetMaxBodyLen(a.cfg.MaxMessageSize)

	startup, err := receiveStartup(cb, client)
	if err != nil {
		return nil, fmt.Errorf("postgres: startup: %w", err)
	}
	reader.startup = false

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
			cb.Send(&pgproto3.ErrorResponse{
				Severity: "FATAL",
				Code:     "28000",
				Message:  "startup identity or settings not allowed by transaction pool",
			})
			_ = cb.Flush()
			return nil, err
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

		bf.Send(response)
		if err := bf.Flush(); err != nil {
			return fmt.Errorf("backend auth flush: %w", err)
		}
	}
}

// receiveStartup reads the first message(s) from the client.
func receiveStartup(backend *pgproto3.Backend, conn net.Conn) (*pgproto3.StartupMessage, error) {
	msg, err := backend.ReceiveStartupMessage()
	if err != nil {
		return nil, fmt.Errorf("receive: %w", err)
	}

	switch m := msg.(type) {
	case *pgproto3.StartupMessage:
		return m, nil

	case *pgproto3.SSLRequest:
		if _, err := conn.Write([]byte{'N'}); err != nil {
			return nil, fmt.Errorf("send SSL-not-supported: %w", err)
		}

		next, err := backend.ReceiveStartupMessage()
		if err != nil {
			return nil, fmt.Errorf("receive after SSL rejection: %w", err)
		}

		sm, ok := next.(*pgproto3.StartupMessage)
		if !ok {
			return nil, fmt.Errorf("expected StartupMessage after SSL rejection, got %T", next)
		}
		return sm, nil

	case *pgproto3.GSSEncRequest:
		if _, err := conn.Write([]byte{'N'}); err != nil {
			return nil, fmt.Errorf("send GSSEnc-not-supported: %w", err)
		}

		next, err := backend.ReceiveStartupMessage()
		if err != nil {
			return nil, fmt.Errorf("receive after GSSEnc rejection: %w", err)
		}

		sm, ok := next.(*pgproto3.StartupMessage)
		if !ok {
			return nil, fmt.Errorf("expected StartupMessage after GSSEnc rejection, got %T", next)
		}
		return sm, nil

	default:
		return nil, fmt.Errorf("unexpected startup message type %T", msg)
	}
}
