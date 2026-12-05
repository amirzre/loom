package postgres

import (
	"context"
	"fmt"
	"net"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

const (
	// defaultMaxMessageSize is the default cap on a single PG wire message body.
	defaultMaxMessageSize = 256 * 1024 * 1024
)

// AdapterConfig holds tunables for the PostgreSQL protocol adapter.
type AdapterConfig struct {
	// MaxMessageSize caps the size of a single protocol message body (bytes).
	MaxMessageSize int
}

// Adapter implements [core.Adapter] for the PostgreSQL wire protocol.
type Adapter struct {
	cfg AdapterConfig
}

// NewAdapter creates a PostgreSQL [Adapter].
func NewAdapter(cfg AdapterConfig) *Adapter {
	return &Adapter{cfg: cfg}
}

func (a *Adapter) maxMsgSize() int {
	if a.cfg.MaxMessageSize <= 0 {
		return defaultMaxMessageSize
	}
	return a.cfg.MaxMessageSize
}

// Accept implements [core.Adapter].
// It performs the full PostgreSQL startup/auth handshake.
func (a *Adapter) Accept(ctx context.Context, clientConn, backendConn net.Conn) (core.Session, error) {
	maxMsg := a.maxMsgSize()

	cb := pgproto3.NewBackend(clientConn, clientConn)
	cb.SetMaxBodyLen(maxMsg)

	startupMsg, err := receiveStartup(cb, clientConn)
	if err != nil {
		return nil, fmt.Errorf("postgres: client startup: %w", err)
	}

	bf := pgproto3.NewFrontend(backendConn, backendConn)
	bf.SetMaxBodyLen(maxMsg)

	bf.Send(&pgproto3.StartupMessage{
		ProtocolVersion: startupMsg.ProtocolVersion,
		Parameters:      startupMsg.Parameters,
	})
	if err := bf.Flush(); err != nil {
		return nil, fmt.Errorf("postgres: backend startup flush: %w", err)
	}

	if err := relayAuth(cb, bf); err != nil {
		return nil, fmt.Errorf("postgres: auth relay: %w", err)
	}

	return &session{
		clientBackend:   cb,
		backendFrontend: bf,
	}, nil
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

// relayAuth drives the authentication exchange between the client and the
// real backend, forwarding messages in both directions until the backend
// signals ReadyForQuery (meaning the session is authenticated and ready).
func relayAuth(cb *pgproto3.Backend, bf *pgproto3.Frontend) error {
	for {
		backendMsg, err := bf.Receive()
		if err != nil {
			return fmt.Errorf("backend recv: %w", err)
		}

		cb.Send(backendMsg)
		if err := cb.Flush(); err != nil {
			return fmt.Errorf("client flush: %w", err)
		}

		switch backendMsg.(type) {
		case *pgproto3.ReadyForQuery:
			return nil

		case *pgproto3.ErrorResponse:
			return fmt.Errorf("backend rejected connection")

		case *pgproto3.AuthenticationCleartextPassword,
			*pgproto3.AuthenticationMD5Password,
			*pgproto3.AuthenticationSASL,
			*pgproto3.AuthenticationSASLContinue:
			clientMsg, err := cb.Receive()
			if err != nil {
				return fmt.Errorf("client recv (auth response): %w", err)
			}
			bf.Send(clientMsg)
			if err := bf.Flush(); err != nil {
				return fmt.Errorf("backend flush (auth response): %w", err)
			}

		case *pgproto3.AuthenticationOk,
			*pgproto3.AuthenticationSASLFinal,
			*pgproto3.ParameterStatus,
			*pgproto3.BackendKeyData:

		default:
		}
	}
}
