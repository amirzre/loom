package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

type parseDef struct {
	sql  string
	oids []uint32
}

type operation struct {
	kind    byte
	name    string
	target  byte
	sql     string
	parse   parseDef
	started time.Time
	rows    int64
}

// session owns client protocol state and a transaction-scoped core lease.
// All methods run on the Server's connection goroutine, never concurrently.
type session struct {
	clientBackend  *pgproto3.Backend
	clientConn     net.Conn
	cfg            AdapterConfig
	log            *slog.Logger
	lease          *core.Session
	direct         *BackendConn
	current        *BackendConn
	stopBackend    func()
	dirty          bool // bytes sent without a complete ReadyForQuery; discard on exit
	closed         bool
	prepared       map[string]parseDef
	preparedBytes  int
	portals        map[string]string
	portalBytes    int
	pending        []operation
	extendedFailed bool
}

// RunLoop handling one complete request/response cycle per iteration.
func (s *session) RunLoop(ctx context.Context, onQuery func(core.QueryRecord)) error {
	stop := interruptIO(ctx, s.clientConn)
	defer stop()

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("postgres: session: %w", err)
		}

		var idleDeadline time.Time
		if s.lease != nil {
			idleDeadline = s.lease.IdleDeadline()
		}
		if s.dirty && idleDeadline.IsZero() {
			idleDeadline = time.Now().Add(s.cfg.DialTimeout)
		}
		if !idleDeadline.IsZero() {
			_ = s.clientConn.SetReadDeadline(idleDeadline)
		}

		msg, err := s.clientBackend.Receive()
		_ = s.clientConn.SetReadDeadline(time.Time{})
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("postgres: session receive: %w", ctx.Err())
			}
			var netErr net.Error
			if s.lease != nil && s.lease.State() != core.TransactionIdle && !idleDeadline.IsZero() && errors.As(err, &netErr) && netErr.Timeout() {
				_ = s.clientConn.SetWriteDeadline(time.Now().Add(s.cfg.DialTimeout))
				s.clientBackend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "25P03", Message: "terminating connection due to idle-in-transaction timeout"})
				_ = s.clientBackend.Flush()
				return core.ErrIdleInTransaction
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("postgres: client receive: %w", err)
		}

		if _, ok := msg.(*pgproto3.Terminate); ok {
			return nil
		}

		b, err := s.acquire(ctx)
		if err != nil {
			s.clientBackend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "53300", Message: "backend connection unavailable"})
			_ = s.clientBackend.Flush()
			return err
		}
		if s.stopBackend == nil {
			s.stopBackend = interruptIO(ctx, b.Conn())
		}

		s.dirty = true
		if query, ok := msg.(*pgproto3.Query); ok {
			if len(s.pending) > 0 || s.extendedFailed {
				return fmt.Errorf("postgres: simple query before extended Sync")
			}

			qr := core.QueryRecord{
				SQL:          query.String,
				Fingerprints: core.FingerprintSQL(query.String),
				BackendID:    b.ID(),
			}
			start := time.Now()
			b.Frontend().Send(query)
			if err := b.Frontend().Flush(); err != nil {
				return fmt.Errorf("postgres: query flush: %w", err)
			}

			state, err := s.drainSimple(&qr)
			if err != nil {
				return err
			}

			qr.Duration = time.Since(start)
			if err := s.finish(ctx, state); err != nil {
				return err
			}
			if onQuery != nil {
				onQuery(qr)
			}

			if err := s.clientBackend.Flush(); err != nil {
				return fmt.Errorf("postgres: client flush: %w", err)
			}
		} else {
			sync, err := s.sendExtended(msg)
			if err != nil {
				return err
			}

			joinFlush := s.flushAsync()
			state, records, err := s.drainExtended(sync)

			err = joinFlush(err)
			if err != nil {
				return err
			}

			if sync {
				if err := s.finish(ctx, state); err != nil {
					return err
				}
				s.extendedFailed = false
			}

			for _, qr := range records {
				if onQuery != nil {
					onQuery(qr)
				}
			}

			if sync {
				if err := s.clientBackend.Flush(); err != nil {
					return fmt.Errorf("postgres: client extended flush: %w", err)
				}
			}
		}
	}
}

func (s *session) acquire(ctx context.Context) (*BackendConn, error) {
	if s.current != nil {
		return s.current, nil
	}
	if s.direct != nil {
		s.current = s.direct
		return s.direct, nil
	}

	b, err := s.lease.Acquire(ctx)
	if err != nil {
		return nil, err
	}

	pg, ok := b.(*BackendConn)
	if !ok {
		return nil, fmt.Errorf("postgres: pool supplied incompatible backend")
	}

	s.current = pg
	if len(s.prepared) > 0 {
		stop := interruptIO(ctx, pg.Conn())
		err = s.replayPrepared()
		stop()
		if err != nil {
			s.dirty = true
			return nil, err
		}
	}
	return pg, nil
}

func (s *session) replayPrepared() (result error) {
	fe := s.current.Frontend()

	for name, def := range s.prepared {
		fe.Send(&pgproto3.Parse{Name: name, Query: def.sql, ParameterOIDs: def.oids})
	}

	fe.Send(&pgproto3.Sync{})
	join := s.flushAsync()

	defer func() { result = join(result) }()

	for {
		msg, err := fe.Receive()
		if err != nil {
			return fmt.Errorf("postgres: prepare replay receive: %w", err)
		}
		switch m := msg.(type) {
		case *pgproto3.ErrorResponse:
			return fmt.Errorf("postgres: prepare replay: %w", pgconn.ErrorResponseToPgError(m))
		case *pgproto3.ReadyForQuery:
			if m.TxStatus != 'I' {
				return fmt.Errorf("postgres: prepared replay left an open transaction")
			}
			return nil
		}
	}
}

// flushAsync lets backend responses drain while a large pipeline is being
// written. Otherwise both peers can fill their socket buffers and deadlock.
func (s *session) flushAsync() func(error) error {
	b := s.current
	done := make(chan error, 1)
	go func() { done <- b.Frontend().Flush() }()
	return func(receiveErr error) error {
		if receiveErr != nil {
			_ = b.Close()
		}
		sendErr := <-done
		if sendErr != nil {
			sendErr = fmt.Errorf("postgres: backend pipeline flush: %w", sendErr)
		}
		return errors.Join(receiveErr, sendErr)
	}
}

func (s *session) finish(ctx context.Context, state core.TransactionState) error {
	if s.stopBackend != nil {
		s.stopBackend()
		s.stopBackend = nil
	}
	s.dirty = false
	if s.lease != nil {
		cleanupCtx, cancel := context.WithTimeout(ctx, s.cfg.DialTimeout)
		err := s.lease.Complete(cleanupCtx, state)
		cancel()

		if state == core.TransactionIdle {
			s.current = nil
			clear(s.portals)
			s.portalBytes = 0
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func transactionState(status byte) (core.TransactionState, error) {
	switch status {
	case 'I':
		return core.TransactionIdle, nil
	case 'T':
		return core.TransactionOpen, nil
	case 'E':
		return core.TransactionFailed, nil
	default:
		return 0, fmt.Errorf("postgres: invalid transaction status")
	}
}

func (s *session) drainSimple(qr *core.QueryRecord) (core.TransactionState, error) {
	for {
		msg, err := s.current.Frontend().Receive()
		if err != nil {
			return 0, fmt.Errorf("postgres: backend receive: %w", err)
		}
		if err := s.rejectCopyInput(msg); err != nil {
			return 0, err
		}

		s.clientBackend.Send(msg)
		switch m := msg.(type) {
		case *pgproto3.DataRow:
			qr.RowCount++
		case *pgproto3.ErrorResponse:
			qr.Err = pgconn.ErrorResponseToPgError(m)
		case *pgproto3.ReadyForQuery:
			return transactionState(m.TxStatus)
		}

		if err := s.clientBackend.Flush(); err != nil {
			return 0, fmt.Errorf("postgres: client response: %w", err)
		}
	}
}

func (s *session) rejectCopyInput(msg pgproto3.BackendMessage) error {
	switch msg.(type) {
	case *pgproto3.CopyInResponse, *pgproto3.CopyBothResponse:
		s.clientBackend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "0A000", Message: "COPY input and replication streams are not supported"})
		_ = s.clientBackend.Flush()
		return fmt.Errorf("postgres: unsupported bidirectional COPY")
	}
	return nil
}

// sendExtended encodes each received message before the next Receive: pgproto3
// reuses message structs. Sync ends a cycle; Flush permits clients to request
// intermediate replies without completing their transaction/protocol cycle.
func (s *session) sendExtended(first pgproto3.FrontendMessage) (bool, error) {
	total := 0
	msg := first

	for {
		wire, err := msg.Encode(nil)
		if err != nil {
			return false, fmt.Errorf("postgres: encode extended message: %w", err)
		}

		total += len(wire)
		if total > s.cfg.MaxMessageSize || len(s.pending) >= 1024 {
			return false, fmt.Errorf("postgres: extended batch limit exceeded")
		}
		if err := s.trackOperation(msg); err != nil {
			return false, err
		}

		s.current.Frontend().Send(msg)
		sync := false
		flush := false

		switch msg.(type) {
		case *pgproto3.Sync:
			sync = true
			flush = true
		case *pgproto3.Flush:
			flush = true
		}

		if flush {
			return sync, nil
		}

		_ = s.clientConn.SetReadDeadline(time.Now().Add(s.cfg.DialTimeout))
		msg, err = s.clientBackend.Receive()
		_ = s.clientConn.SetReadDeadline(time.Time{})
		if err != nil {
			return false, fmt.Errorf("postgres: extended receive: %w", err)
		}
		if _, ok := msg.(*pgproto3.Terminate); ok {
			return false, io.EOF
		}
	}
}

func (s *session) trackOperation(msg pgproto3.FrontendMessage) error {
	op := operation{started: time.Now()}

	switch m := msg.(type) {
	case *pgproto3.Parse:
		op.kind = 'P'
		op.name = m.Name
		op.sql = m.Query
		op.parse = parseDef{sql: m.Query, oids: append([]uint32(nil), m.ParameterOIDs...)}
	case *pgproto3.Bind:
		op.kind = 'B'
		op.name = m.DestinationPortal
		op.sql = s.statementSQL(m.PreparedStatement)
	case *pgproto3.Execute:
		op.kind = 'E'
		op.sql = s.portalSQL(m.Portal)
	case *pgproto3.Describe:
		op.kind = 'D'
	case *pgproto3.Close:
		op.kind = 'C'
		op.name = m.Name
		op.target = m.ObjectType
	case *pgproto3.Sync, *pgproto3.Flush:
		return nil
	default:
		return fmt.Errorf("postgres: unsupported extended message %T", msg)
	}

	if !s.extendedFailed {
		s.pending = append(s.pending, op)
	}
	return nil
}

func (s *session) statementSQL(name string) string {
	for i := len(s.pending) - 1; i >= 0; i-- {
		if s.pending[i].kind == 'P' && s.pending[i].name == name {
			return s.pending[i].sql
		}
	}
	return s.prepared[name].sql
}

func (s *session) portalSQL(name string) string {
	for i := len(s.pending) - 1; i >= 0; i-- {
		if s.pending[i].kind == 'B' && s.pending[i].name == name {
			return s.pending[i].sql
		}
	}
	return s.portals[name]
}

// drainUntilReady reads backend responses, forwards them to the client, and
// collects row counts and errors until ReadyForQuery is received.
func (s *session) drainExtended(untilReady bool) (core.TransactionState, []core.QueryRecord, error) {
	var records []core.QueryRecord

	for untilReady || (len(s.pending) > 0 && !s.extendedFailed) {
		msg, err := s.current.Frontend().Receive()
		if err != nil {
			return 0, records, fmt.Errorf("postgres: extended response: %w", err)
		}
		if err := s.rejectCopyInput(msg); err != nil {
			return 0, records, err
		}

		s.clientBackend.Send(msg)
		var kind byte

		switch m := msg.(type) {
		case *pgproto3.ReadyForQuery:
			if len(s.pending) != 0 {
				return 0, records, fmt.Errorf("postgres: incomplete extended responses")
			}
			s.pending = nil
			state, err := transactionState(m.TxStatus)
			return state, records, err
		case *pgproto3.ErrorResponse:
			qr := core.QueryRecord{
				Err:       pgconn.ErrorResponseToPgError(m),
				BackendID: s.current.ID(),
			}
			if len(s.pending) > 0 {
				qr.SQL = s.pending[0].sql
				qr.Fingerprints = core.FingerprintSQL(qr.SQL)
				qr.Duration = time.Since(s.pending[0].started)
			}
			records = append(records, qr)
			s.pending = nil
			s.extendedFailed = true
		case *pgproto3.ParseComplete:
			kind = 'P'
		case *pgproto3.BindComplete:
			kind = 'B'
		case *pgproto3.CloseComplete:
			kind = 'C'
		case *pgproto3.RowDescription, *pgproto3.NoData:
			if len(s.pending) > 0 && s.pending[0].kind == 'D' {
				kind = 'D'
			}
		case *pgproto3.DataRow:
			if len(s.pending) > 0 && s.pending[0].kind == 'E' {
				s.pending[0].rows++
			}
		case *pgproto3.CommandComplete, *pgproto3.PortalSuspended, *pgproto3.EmptyQueryResponse:
			kind = 'E'
		}
		if kind != 0 {
			if len(s.pending) == 0 || s.pending[0].kind != kind {
				return 0, records, fmt.Errorf("postgres: unexpected extended response")
			}
			op := s.pending[0]
			s.pending[0] = operation{}
			s.pending = s.pending[1:]
			switch kind {
			case 'P':
				old, exists := s.prepared[op.name]
				nextBytes := s.preparedBytes - len(old.sql) + len(op.parse.sql) + 4*(len(op.parse.oids)-len(old.oids))
				if !exists {
					nextBytes += len(op.name)
				}
				if nextBytes > s.cfg.MaxMessageSize || (len(s.prepared) >= 128 && !exists) {
					return 0, records, fmt.Errorf("postgres: prepared statement limit exceeded")
				}
				s.prepared[op.name] = op.parse
				s.preparedBytes = nextBytes
			case 'B':
				old, exists := s.portals[op.name]
				nextBytes := s.portalBytes - len(old) + len(op.sql)
				if !exists {
					nextBytes += len(op.name)
				}
				if nextBytes > s.cfg.MaxMessageSize || (len(s.portals) >= 128 && !exists) {
					return 0, records, fmt.Errorf("postgres: portal limit exceeded")
				}
				s.portalBytes = nextBytes
				s.portals[op.name] = op.sql
			case 'C':
				if op.target == 'S' {
					if old, ok := s.prepared[op.name]; ok {
						s.preparedBytes -= len(op.name) + len(old.sql) + 4*len(old.oids)
					}
					delete(s.prepared, op.name)
				} else {
					if old, ok := s.portals[op.name]; ok {
						s.portalBytes -= len(op.name) + len(old)
					}
					delete(s.portals, op.name)
				}
			case 'E':
				records = append(records, core.QueryRecord{
					SQL:          op.sql,
					Fingerprints: core.FingerprintSQL(op.sql),
					Duration:     time.Since(op.started),
					RowCount:     op.rows,
					BackendID:    s.current.ID(),
				})
			}
		}

		if err := s.clientBackend.Flush(); err != nil {
			return 0, records, fmt.Errorf("postgres: extended client response: %w", err)
		}
	}
	return core.TransactionIdle, records, nil
}

// Close implements [core.Session]. The underlying network connections are
// managed by the Server (via forceCloseAll), so Close only releases
// session-level state. It is idempotent.
func (s *session) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stopBackend != nil {
		s.stopBackend()
		s.stopBackend = nil
	}
	if s.direct != nil {
		return s.direct.Close()
	}
	if s.lease == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.DialTimeout)
	defer cancel()
	var damage error
	if s.dirty {
		damage = errors.New("postgres: incomplete protocol cycle")
	}
	return s.lease.Close(ctx, damage)
}
