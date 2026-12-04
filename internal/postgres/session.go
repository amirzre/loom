package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

// session implements [core.Session] for PostgreSQL.
type session struct {
	clientBackend   *pgproto3.Backend  // Loom → client (acts as PG server)
	backendFrontend *pgproto3.Frontend // Loom → backend (acts as PG client)
}

// RunLoop implements [core.Session].
// It loops, handling one complete request/response cycle per iteration.
func (s *session) RunLoop(ctx context.Context, onQuery func(core.QueryRecord)) error {
	for {
		if err := s.proxyCycle(onQuery); err != nil {
			if isCloseError(err) {
				return nil
			}
			return err
		}
	}
}

// proxyCycle handles one complete request/response cycle.
func (s *session) proxyCycle(onQuery func(core.QueryRecord)) error {
	msg, err := s.clientBackend.Receive()
	if err != nil {
		return err
	}

	switch m := msg.(type) {
	case *pgproto3.Terminate:
		s.backendFrontend.Send(&pgproto3.Terminate{})
		_ = s.backendFrontend.Flush()
		return io.EOF

	case *pgproto3.Query:
		return s.handleSimpleQuery(m, onQuery)

	default:
		return s.handleExtendedBatch(m, onQuery)
	}
}

// handleSimpleQuery handles one complete simple Query protocol cycle.
func (s *session) handleSimpleQuery(q *pgproto3.Query, onQuery func(core.QueryRecord)) error {
	start := time.Now()
	qr := core.QueryRecord{SQL: q.String}

	s.backendFrontend.Send(q)
	if err := s.backendFrontend.Flush(); err != nil {
		return fmt.Errorf("postgres: backend flush: %w", err)
	}

	if err := s.drainUntilReady(&qr); err != nil {
		return err
	}
	qr.Duration = time.Since(start)

	if onQuery != nil {
		onQuery(qr)
	}
	return nil
}

// handleExtendedBatch collects an extended-protocol message batch ending in
// Sync, forwards it to the backend, and drains the responses.
func (s *session) handleExtendedBatch(first pgproto3.FrontendMessage, onQuery func(core.QueryRecord)) error {
	start := time.Now()
	qr := core.QueryRecord{}

	if p, ok := first.(*pgproto3.Parse); ok {
		qr.SQL = p.Query
	}

	msgs := []pgproto3.FrontendMessage{first}

	for {
		next, err := s.clientBackend.Receive()
		if err != nil {
			return err
		}
		msgs = append(msgs, next)

		switch n := next.(type) {
		case *pgproto3.Parse:
			if qr.SQL == "" {
				qr.SQL = n.Query
			}
		case *pgproto3.Terminate:
			for _, m := range msgs {
				s.backendFrontend.Send(m)
			}
			_ = s.backendFrontend.Flush()
			return io.EOF
		case *pgproto3.Sync:
			goto sendBatch
		}
	}

sendBatch:
	for _, m := range msgs {
		s.backendFrontend.Send(m)
	}
	if err := s.backendFrontend.Flush(); err != nil {
		return fmt.Errorf("postgres: backend flush (extended): %w", err)
	}

	if err := s.drainUntilReady(&qr); err != nil {
		return err
	}
	qr.Duration = time.Since(start)

	if onQuery != nil && qr.SQL != "" {
		onQuery(qr)
	}
	return nil
}

// drainUntilReady reads backend responses, forwards them to the client, and
// collects row counts and errors until ReadyForQuery is received.
func (s *session) drainUntilReady(qr *core.QueryRecord) error {
	for {
		resp, err := s.backendFrontend.Receive()
		if err != nil {
			return fmt.Errorf("postgres: backend recv: %w", err)
		}
		s.clientBackend.Send(resp)

		switch r := resp.(type) {
		case *pgproto3.DataRow:
			qr.RowCount++
		case *pgproto3.ErrorResponse:
			qr.Err = fmt.Errorf("[%s] %s", r.Code, r.Message)
		case *pgproto3.ReadyForQuery:
			return s.clientBackend.Flush()
		}
	}
}

// Close implements [core.Session]. The underlying network connections are
// managed by the Server (via forceCloseAll), so Close only releases
// session-level state. It is idempotent.
func (s *session) Close() error {
	return nil
}

// isCloseError reports whether err indicates that a connection was closed
// cleanly (EOF, unexpected EOF, or the "use of closed network connection"
// error that the net package returns when we force-close a connection
// while the goroutine is blocked in a read).
func isCloseError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return strings.Contains(netErr.Err.Error(), "use of closed network connection")
	}
	return strings.Contains(err.Error(), "use of closed network connection")
}
