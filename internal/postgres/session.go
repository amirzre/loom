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
	parameters []core.QueryParameter
	kind       byte
	name       string
	target     byte
	sql        string
	parse      parseDef
	started    time.Time
	rows       int64
}

// session owns client protocol state and a transaction-scoped core lease.
// All methods run on the Server's connection goroutine, never concurrently.
type session struct {
	clientBackend   *pgproto3.Backend
	clientReader    *queryReader
	clientConn      net.Conn
	cfg             AdapterConfig
	log             *slog.Logger
	lease           *core.Session
	direct          *BackendConn
	current         *BackendConn
	stopBackend     func()
	dirty           bool // bytes sent without a complete ReadyForQuery; discard on exit
	closed          bool
	prepared        map[string]parseDef
	preparedBytes   int
	portals         map[string]string
	parameters      map[string][]core.QueryParameter
	portalBytes     int
	clientWriteTime time.Duration

	// Extended-protocol admission spans every frame from the first request byte
	// through Sync, so pipeline queue/read costs are charged once to its first
	// execution instead of inflating each statement's backend latency.
	admissionQueue   time.Duration
	admissionClient  time.Duration
	admissionStarted time.Time

	pending        []operation
	extendedFailed bool

	// Routing state; populated only when cfg.Router is non-nil.
	clientEncoding   string
	applicationName  string
	routingActive    bool
	target           core.Target
	dispatchClass    core.QueryClass
	wrote            bool
	requiredPrepared map[string]parseDef
	installed        map[string]bool

	// Result-cache state for the current request cycle.
	cached    *cacheCycle
	cacheMiss bool
}

// RunLoop handles one complete request/response cycle per iteration.
func (s *session) RunLoop(ctx context.Context, onQuery func(core.QueryRecord)) error {
	callback := onQuery
	onQuery = func(q core.QueryRecord) {
		q.CacheMiss = s.cacheMiss
		if s.cacheHit() {
			q.CacheHit = true
			q.BackendDuration = 0
			q.QueueDuration = 0
			q.Backend = ""
			q.BackendID = ""
		}
		if s.cfg.Router != nil || s.cfg.Cache != nil {
			q.Class = Classify(q.SQL)
		}
		if s.cfg.Router != nil {
			q.Pool = s.target.Name

			// A policy rejection executes nowhere. Attribute its admission to
			// the primary without claiming a backend execution.
			if q.Pool == "" {
				q.Pool = s.cfg.Router.PrimaryTarget().Name
			}
			if q.Backend != "" {
				q.Backend = s.target.Name
			}
		}
		if callback != nil {
			callback(q)
		}
	}

	defer func() { s.endCache(ctx, false) }()

	stop := interruptIO(ctx, s.clientConn)
	defer stop()

	// The startup acquisition happens before any request is classified; only
	// request-time acquisitions may set stickiness or emit route decisions.
	s.routingActive = true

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

		readBefore := s.clientReader.duration
		s.clientReader.beginFrame()
		msg, err := s.clientBackend.Receive()
		readCost := s.clientReader.duration - readBefore
		decodedAt := time.Now()
		requestStarted := decodedAt.Add(-readCost)
		_ = s.clientConn.SetReadDeadline(time.Time{})

		if err != nil {
			// A partial frame still carries request-transfer time worth observing.
			if s.clientReader.active {
				onQuery(core.QueryRecord{
					ClientDuration: readCost,
					Duration:       readCost,
					Err:            err,
					Fingerprints:   core.FingerprintSQL(""),
				})
			}

			if ctx.Err() != nil {
				return fmt.Errorf("postgres: session receive: %w", ctx.Err())
			}

			var netErr net.Error
			if s.lease != nil &&
				s.lease.State() != core.TransactionIdle &&
				!idleDeadline.IsZero() &&
				errors.As(err, &netErr) &&
				netErr.Timeout() {
				_ = s.clientConn.SetWriteDeadline(time.Now().Add(s.cfg.DialTimeout))
				s.clientBackend.Send(&pgproto3.ErrorResponse{
					Severity: "FATAL",
					Code:     "25P03",
					Message:  "terminating connection due to idle-in-transaction timeout",
				})
				_ = s.flushClient()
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

		s.cacheMiss = false
		// PostgreSQL destroys the unnamed statement on every simple Query,
		// including one answered from cache without a physical connection.
		if _, simple := msg.(*pgproto3.Query); simple {
			s.forgetStatement("")
		}

		var dispatch []pgproto3.FrontendMessage
		dispatchSync := false

		if s.cfg.Router != nil || s.cfg.Cache != nil {
			if query, ok := msg.(*pgproto3.Query); ok {
				s.dispatchClass = Classify(query.String)
				s.requiredPrepared = nil
			} else {
				before := s.clientReader.duration
				var collectErr error
				dispatch, dispatchSync, s.dispatchClass, collectErr = s.collectDispatch(msg)
				readCost += s.clientReader.duration - before
				if collectErr != nil {
					s.reportExtendedFailure(collectErr, 0, readCost, decodedAt, onQuery)
					return collectErr
				}
			}
		}

		if key, eligible := s.cacheRequest(msg, dispatch); eligible {
			s.beginCache(key)
		}

		b, acquisition, err := s.acquireWithTiming(ctx)
		if err != nil {
			code, message := "53300", "backend connection unavailable"
			if errors.Is(err, core.ErrNoReplica) {
				code, message = "08006", "no healthy replica available"
			}

			s.clientBackend.Send(&pgproto3.ErrorResponse{
				Severity: "FATAL",
				Code:     code,
				Message:  message,
			})

			writeBefore := s.clientWriteTime
			_ = s.flushClient()

			sql := s.messageSQL(msg)
			onQuery(core.QueryRecord{
				SQL:            sql,
				Fingerprints:   core.FingerprintSQL(sql),
				QueueDuration:  acquisition.QueueDuration,
				ClientDuration: readCost + s.clientWriteTime - writeBefore,
				Duration:       time.Since(decodedAt) + readCost,
				Err:            err,
			})
			return err
		}

		if b != nil && s.stopBackend == nil {
			s.stopBackend = interruptIO(ctx, b.Conn())
		}
		s.dirty = b != nil

		if query, ok := msg.(*pgproto3.Query); ok {
			if len(s.pending) > 0 || s.extendedFailed {
				return fmt.Errorf("postgres: simple query before extended Sync")
			}

			qr := core.QueryRecord{
				SQL:            query.String,
				Fingerprints:   core.FingerprintSQL(query.String),
				QueueDuration:  acquisition.QueueDuration,
				ClientDuration: readCost,
			}

			started := time.Now()
			if b != nil {
				qr.Backend = b.Addr()
				qr.BackendID = b.ID()
				b.Frontend().Send(query)
				if err := b.Frontend().Flush(); err != nil {
					qr.Err = fmt.Errorf("postgres: query flush: %w", err)
					qr.BackendDuration = time.Since(started)
					qr.Duration = time.Since(decodedAt) + readCost
					onQuery(qr)
					return qr.Err
				}
			}

			if _, err := s.drainSimple(ctx, qr, started, decodedAt, onQuery); err != nil {
				return err
			}
			// Error responses already discarded the capture; a complete idle
			// SELECT is what remains eligible for storage.
			s.endCache(ctx, true)
			continue
		}

		if s.admissionStarted.IsZero() {
			s.admissionStarted = requestStarted
		}
		s.admissionQueue += acquisition.QueueDuration
		s.admissionClient += readCost

		readBefore = s.clientReader.duration
		var sync bool

		if s.cfg.Router != nil || s.cfg.Cache != nil {
			sync = dispatchSync
			if b != nil {
				for _, buffered := range dispatch {
					b.Frontend().Send(buffered)
				}
			}
		} else {
			sync, err = s.sendExtended(msg)
		}
		s.admissionClient += s.clientReader.duration - readBefore
		if err != nil {
			s.reportExtendedFailure(err, s.admissionQueue, s.admissionClient, decodedAt, onQuery)
			return err
		}

		started := time.Now()
		joinFlush := func(err error) error { return err }
		if b != nil {
			joinFlush = s.flushAsync()
		}
		state, records, err := s.drainExtended(sync, started)

		err = joinFlush(err)
		if err != nil && len(records) == 0 {
			records = append(records, s.extendedFailure(err, started))
		}
		if err != nil && len(records) > 0 {
			records[len(records)-1].Err = errors.Join(records[len(records)-1].Err, err)
		}

		if len(records) > 0 {
			records[0].QueueDuration += s.admissionQueue
			records[0].ClientDuration += s.admissionClient
			s.admissionQueue = 0
			s.admissionClient = 0
			s.admissionStarted = time.Time{}
		}

		if err == nil && sync {
			err = s.finish(ctx, state)
			s.extendedFailed = false

			if err == nil {
				before := s.clientWriteTime
				err = s.flushClient()
				if len(records) > 0 {
					records[len(records)-1].ClientDuration += s.clientWriteTime - before
					records[len(records)-1].Duration += s.clientWriteTime - before
				}
			}
		}
		if err != nil && len(records) > 0 {
			records[len(records)-1].Err = errors.Join(records[len(records)-1].Err, err)
		}

		for _, qr := range records {
			onQuery(qr)
		}
		if err != nil {
			return err
		}

		s.endCache(ctx, sync && !s.extendedFailed)
		if sync {
			s.admissionQueue = 0
			s.admissionClient = 0
			s.admissionStarted = time.Time{}
		}
	}
}

// acquire is the startup/helper path that does not need queue timing.
func (s *session) acquire(ctx context.Context) (*BackendConn, error) {
	backend, _, err := s.acquireWithTiming(ctx)
	return backend, err
}

func (s *session) acquireWithTiming(
	ctx context.Context,
) (*BackendConn, core.AcquisitionTiming, error) {
	var timing core.AcquisitionTiming

	// A live lease owns its pool until the transaction or protocol cycle ends,
	// so it always wins over a new routing decision.
	if s.current != nil {
		if s.cfg.Router != nil && !s.extendedFailed {
			setupCtx, cancel := context.WithTimeout(ctx, s.cfg.DialTimeout)
			defer cancel()

			if err := s.installMissing(setupCtx); err != nil {
				s.dirty = true
				return nil, timing, err
			}
		}

		s.recordRoute("pinned", nil)
		return s.current, timing, nil
	}

	if s.direct != nil {
		s.current = s.direct
		return s.direct, timing, nil
	}

	pool := s.cfg.Pool
	selected := core.Target{}
	reason := "selected"
	allowFallback := false

	if s.cfg.Router != nil {
		class := s.dispatchClass

		// One decision snapshot keeps stickiness, selection and fallback
		// consistent even if the policy is reloaded concurrently.
		decision, err := s.cfg.Router.Decide(ctx, class, s.wrote)
		allowFallback = decision.AllowFallback
		if decision.Sticky {
			class = core.Unknown
			reason = "sticky"
		}

		selected = decision.Target
		if err != nil {
			s.target = core.Target{}
			s.recordRoute("unavailable", err)
			return nil, timing, err
		}

		pool = selected.Pool
		if class == core.Read && selected.Role == core.Primary && reason != "sticky" {
			for _, target := range s.cfg.Router.Targets() {
				if target.Role == core.Replica {
					reason = "fallback"
					break
				}
			}
		}

		s.target = selected
		s.recordRoute(reason, nil)

		// Remember that this client may have written. Whether that forces
		// primary is decided by the current reloadable policy at each admission.
		if s.routingActive && s.dispatchClass != core.Read {
			s.wrote = true
		}
	}

	if s.lookup(ctx) {
		return nil, timing, nil
	}
	s.cacheMiss = s.cached != nil

	// Routed attempts share one admission deadline. Dialing and checks still
	// get their own operation timeout inside the pool.
	acquireCtx, cancel := context.WithCancel(ctx)
	if s.cfg.Router != nil {
		cancel()
		acquireCtx, cancel = context.WithTimeout(ctx, pool.AcquisitionBudget())
	}
	defer cancel()

	b, timing, err := s.lease.AcquireFrom(acquireCtx, pool)

	// A replica that fails admission falls back to the primary only when the
	// caller is still waiting and the policy permits it.
	if err != nil &&
		s.cfg.Router != nil &&
		selected.Role == core.Replica &&
		allowFallback &&
		acquireCtx.Err() == nil {

		reason = "fallback"
		selected = s.cfg.Router.PrimaryTarget()
		s.target = selected
		s.recordRoute(reason, nil)

		var next core.AcquisitionTiming
		b, next, err = s.lease.AcquireFrom(acquireCtx, selected.Pool)
		timing.QueueDuration += next.QueueDuration
	}

	if s.cfg.Router != nil && err != nil {
		s.recordRoute("admission_failed", err)
	}
	if err != nil {
		return nil, timing, err
	}

	pg, ok := b.(*BackendConn)
	if !ok {
		return nil, timing, fmt.Errorf("postgres: pool supplied incompatible backend")
	}

	s.current = pg
	s.installed = make(map[string]bool)

	if s.cfg.Router != nil &&
		s.clientEncoding != "" &&
		pg.ParameterStatuses()["client_encoding"] != s.clientEncoding {
		s.dirty = true
		return nil, timing, fmt.Errorf("postgres: routed backend client encoding differs from startup")
	}

	setupCtx, setupCancel := context.WithTimeout(ctx, s.cfg.DialTimeout)
	defer setupCancel()

	if s.cfg.Router != nil && s.target.Role == core.Replica {
		if err := pg.Exec(setupCtx, "SET default_transaction_read_only = on"); err != nil {
			s.dirty = true
			return nil, timing, fmt.Errorf("postgres: replica read-only setup: %w", err)
		}
	}

	definitions := s.prepared
	if s.cfg.Router != nil {
		definitions = s.requiredPrepared
	}

	if len(definitions) > 0 {
		stop := interruptIO(setupCtx, pg.Conn())
		err = s.replayPrepared(definitions)
		stop()

		if err != nil {
			s.dirty = true
			return nil, timing, err
		}
	}

	for name := range definitions {
		s.installed[name] = true
	}
	return pg, timing, nil
}

func (s *session) replayPrepared(definitions map[string]parseDef) (result error) {
	fe := s.current.Frontend()

	for name, def := range definitions {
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

// installMissing prepares statements the current chunk needs that this physical
// lease has not seen yet. Parse plus Flush is deliberate: a hidden Sync would
// complete a transaction boundary the client has not asked to complete.
func (s *session) installMissing(ctx context.Context) (result error) {
	missing := make(map[string]parseDef)

	for name, def := range s.requiredPrepared {
		if !s.installed[name] {
			missing[name] = def
		}
	}
	if len(missing) == 0 {
		return nil
	}

	stop := interruptIO(ctx, s.current.Conn())
	defer stop()

	fe := s.current.Frontend()
	for name, def := range missing {
		fe.Send(&pgproto3.Parse{Name: name, Query: def.sql, ParameterOIDs: def.oids})
	}
	fe.Send(&pgproto3.Flush{})

	join := s.flushAsync()
	defer func() { result = join(result) }()

	count := 0
	for count < len(missing) {
		msg, err := fe.Receive()
		if err != nil {
			return fmt.Errorf("postgres: pinned prepare receive: %w", err)
		}
		switch m := msg.(type) {
		case *pgproto3.ParseComplete:
			count++
		case *pgproto3.ErrorResponse:
			return fmt.Errorf("postgres: pinned prepare: %w", pgconn.ErrorResponseToPgError(m))
		}
	}

	if s.installed == nil {
		s.installed = make(map[string]bool)
	}
	for name := range missing {
		s.installed[name] = true
	}
	return nil
}

// recordRoute publishes one routing decision. Policy rejections are errors;
// every other decision is a normal counter increment.
func (s *session) recordRoute(reason string, err error) {
	if s.cfg.Router == nil || !s.routingActive {
		return
	}

	target := s.target.Name
	if target == "" {
		target = "unavailable"
	}

	if err != nil {
		s.cfg.Metrics.Counter("loom_errors_total").With("routing").Add(1)
		s.log.Warn("routing admission failed", "target", target)
		return
	}

	s.cfg.Metrics.Counter("loom_router_decisions_total").With(target).Add(1)
	s.log.Debug("route selected", "target", target, "reason", reason)
}

// flushAsync lets backend responses drain while a large pipeline is being
// written. Otherwise both peers can fill their socket buffers and deadlock.
// The caller must invoke the returned join exactly once, before releasing the
// connection. On a receive failure Close unblocks the writer before joining it.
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

	if s.cacheHit() {
		// A replayed response never acquired a backend; only client-visible
		// portal state needs clearing.
		clear(s.portals)
		clear(s.parameters)
		s.portalBytes = 0
		return nil
	}

	if s.lease != nil {
		cleanupCtx, cancel := context.WithTimeout(ctx, s.cfg.DialTimeout)
		err := s.lease.Complete(cleanupCtx, state)
		cancel()

		if state == core.TransactionIdle {
			s.current = nil
			s.installed = nil
			clear(s.portals)
			clear(s.parameters)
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

// drainSimple closes each statement at CommandComplete/Error, retaining only
// one completed record while waiting for final ReadyForQuery. Client flushes
// are measured separately; backend reset/replay is outside every interval.
func (s *session) drainSimple(
	ctx context.Context,
	base core.QueryRecord,
	started time.Time,
	decodedAt time.Time,
	observe func(core.QueryRecord),
) (state core.TransactionState, result error) {
	shapes := base.Fingerprints
	index := 0

	next := func() core.QueryRecord {
		qr := core.QueryRecord{
			SQL:       base.SQL,
			Backend:   base.Backend,
			BackendID: base.BackendID,
		}
		if index < len(shapes) {
			qr.Fingerprints = shapes[index : index+1]
		} else {
			qr.Fingerprints = core.FingerprintSQL("")
		}
		if index == 0 {
			qr.QueueDuration = base.QueueDuration
			qr.ClientDuration = base.ClientDuration
		}
		return qr
	}

	qr := next()
	writeAt := s.clientWriteTime

	var completed *core.QueryRecord
	var observerTime time.Duration

	emit := func() {
		if completed != nil && observe != nil {
			before := time.Now()
			observe(*completed)
			observerTime += time.Since(before)
		}
		completed = nil
	}

	defer func() {
		if result != nil {
			if completed != nil && completed.Err == nil && index < len(shapes) {
				emit()
			}
			if completed != nil {
				completed.Err = errors.Join(completed.Err, result)
			} else {
				qr.Err = result
				qr.BackendDuration = nonnegative(
					time.Since(started) - (s.clientWriteTime - writeAt) - observerTime,
				)
				qr.ClientDuration += s.clientWriteTime - writeAt
				qr.Duration = time.Since(started) + qr.QueueDuration
				if index == 0 {
					qr.Duration += base.ClientDuration
				}
				completed = &qr
			}
		}
		emit()
	}()

	for {
		msg, err := s.receiveResponse()
		if err != nil {
			return 0, fmt.Errorf("postgres: backend receive: %w", err)
		}
		if err := s.rejectCopyInput(msg); err != nil {
			return 0, err
		}

		switch msg.(type) {
		case *pgproto3.RowDescription,
			*pgproto3.DataRow,
			*pgproto3.CommandComplete,
			*pgproto3.EmptyQueryResponse,
			*pgproto3.ErrorResponse:
			emit()
		}

		s.clientBackend.Send(msg)
		done := false

		switch m := msg.(type) {
		case *pgproto3.DataRow:
			qr.RowCount++

		case *pgproto3.ErrorResponse:
			qr.Err = pgconn.ErrorResponseToPgError(m)
			done = true

		case *pgproto3.CommandComplete, *pgproto3.EmptyQueryResponse:
			done = true

		case *pgproto3.ReadyForQuery:
			state, err := transactionState(m.TxStatus)
			if err != nil {
				return 0, err
			}

			if err := s.finish(ctx, state); err != nil {
				return 0, err
			}

			before := s.clientWriteTime
			err = s.flushClient()
			if completed != nil {
				completed.ClientDuration += s.clientWriteTime - before
				completed.Duration += s.clientWriteTime - before
			}
			if err != nil {
				return 0, fmt.Errorf("postgres: client ready: %w", err)
			}
			return state, nil
		}

		if done {
			emit()
			qr.BackendDuration = nonnegative(
				time.Since(started) - (s.clientWriteTime - writeAt) - observerTime,
			)
		}

		err = s.flushClient()
		if done {
			qr.ClientDuration += s.clientWriteTime - writeAt
			qr.Duration = time.Since(started) + qr.QueueDuration
			if index == 0 {
				qr.Duration = time.Since(decodedAt) + base.ClientDuration
			}

			saved := qr
			completed = &saved
			index++
			qr = next()
			started = time.Now()
			writeAt = s.clientWriteTime
			observerTime = 0
		}
		if err != nil {
			return 0, fmt.Errorf("postgres: client response: %w", err)
		}
	}
}

// nonnegative clamps clock arithmetic that can go slightly negative.
func nonnegative(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

func (s *session) rejectCopyInput(msg pgproto3.BackendMessage) error {
	switch msg.(type) {
	case *pgproto3.CopyInResponse, *pgproto3.CopyBothResponse:
		s.clientBackend.Send(&pgproto3.ErrorResponse{
			Severity: "FATAL",
			Code:     "0A000",
			Message:  "COPY input and replication streams are not supported",
		})
		_ = s.flushClient()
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

		// Send encodes immediately; pointers into Receive's reusable objects are
		// not retained.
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
		readStart := time.Now()
		before := s.clientReader.duration
		s.clientReader.beginFrame()
		msg, err = s.clientBackend.Receive()
		// Mid-pipeline frames are active client transfer, not idle.
		s.clientReader.duration = before + time.Since(readStart)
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
		if s.cfg.CaptureParameters {
			op.parameters = captureBindParameters(m)
		}

	case *pgproto3.Execute:
		op.kind = 'E'
		op.sql = s.portalSQL(m.Portal)
		if s.cfg.CaptureParameters {
			op.parameters = s.portalParameters(m.Portal)
		}

	case *pgproto3.Describe:
		op.sql = s.messageSQL(m)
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

// messageSQL returns the statement text associated with a frontend message.
func (s *session) messageSQL(msg pgproto3.FrontendMessage) string {
	switch m := msg.(type) {
	case *pgproto3.Query:
		return m.String
	case *pgproto3.Parse:
		return m.Query
	case *pgproto3.Bind:
		return s.statementSQL(m.PreparedStatement)
	case *pgproto3.Execute:
		return s.portalSQL(m.Portal)
	case *pgproto3.Describe:
		if m.ObjectType == 'S' {
			return s.statementSQL(m.Name)
		}
		return s.portalSQL(m.Name)
	}
	return ""
}

// forgetStatement drops one named statement from the logical and installed
// state, accounting for its bounded byte budget.
func (s *session) forgetStatement(name string) {
	if old, ok := s.prepared[name]; ok {
		s.preparedBytes -= len(name) + len(old.sql) + 4*len(old.oids)
	}
	delete(s.prepared, name)
	delete(s.installed, name)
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

// drainExtended reads backend responses, forwards them to the client, and
// collects one record per Execute until ReadyForQuery is received.
func (s *session) drainExtended(
	untilReady bool,
	interval time.Time,
) (state core.TransactionState, records []core.QueryRecord, result error) {
	writeAt := s.clientWriteTime

	defer func() {
		if result != nil && len(s.pending) > 0 {
			qr := s.extendedFailure(result, interval)
			qr.BackendDuration = nonnegative(time.Since(interval) - (s.clientWriteTime - writeAt))
			qr.ClientDuration = s.clientWriteTime - writeAt
			records = append(records, qr)
		}
	}()

	for untilReady || (len(s.pending) > 0 && !s.extendedFailed) {
		msg, err := s.receiveResponse()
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
			if len(s.pending) > 0 && s.pending[0].kind == 'P' && s.pending[0].name == "" {
				s.forgetStatement("")
			}
			qr := s.extendedFailure(pgconn.ErrorResponseToPgError(m), interval)
			qr.BackendDuration = nonnegative(time.Since(interval) - (s.clientWriteTime - writeAt))
			qr.ClientDuration = s.clientWriteTime - writeAt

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
				nextBytes := s.preparedBytes -
					len(old.sql) +
					len(op.parse.sql) +
					4*(len(op.parse.oids)-len(old.oids))
				if !exists {
					nextBytes += len(op.name)
				}
				if nextBytes > s.cfg.MaxMessageSize || (len(s.prepared) >= 128 && !exists) {
					return 0, records, fmt.Errorf("postgres: prepared statement limit exceeded")
				}
				if s.current != nil {
					if s.installed == nil {
						s.installed = make(map[string]bool)
					}
					s.installed[op.name] = true
				}
				s.prepared[op.name] = op.parse
				s.preparedBytes = nextBytes

			case 'B':
				old, exists := s.portals[op.name]
				nextBytes := s.portalBytes -
					len(old) +
					len(op.sql) -
					parameterBytes(s.parameters[op.name]) +
					parameterBytes(op.parameters)
				if !exists {
					nextBytes += len(op.name)
				}
				if nextBytes > s.cfg.MaxMessageSize || (len(s.portals) >= 128 && !exists) {
					return 0, records, fmt.Errorf("postgres: portal limit exceeded")
				}
				s.portalBytes = nextBytes
				s.portals[op.name] = op.sql
				if s.cfg.CaptureParameters {
					if s.parameters == nil {
						s.parameters = make(map[string][]core.QueryParameter)
					}
					s.parameters[op.name] = op.parameters
				}

			case 'C':
				if op.target == 'S' {
					s.forgetStatement(op.name)
				} else {
					if old, ok := s.portals[op.name]; ok {
						s.portalBytes -= len(op.name) +
							len(old) +
							parameterBytes(s.parameters[op.name])
					}
					delete(s.portals, op.name)
					delete(s.parameters, op.name)
				}

			case 'E':
				duration := time.Since(op.started)
				if len(records) == 0 && !s.admissionStarted.IsZero() {
					duration = time.Since(s.admissionStarted)
				}

				var backend, backendID string
				if s.current != nil {
					backend = s.current.Addr()
					backendID = s.current.ID()
				}
				records = append(records, core.QueryRecord{
					SQL:             op.sql,
					Parameters:      op.parameters,
					Fingerprints:    core.FingerprintSQL(op.sql),
					Backend:         backend,
					Duration:        duration,
					BackendDuration: nonnegative(time.Since(interval) - (s.clientWriteTime - writeAt)),
					ClientDuration:  s.clientWriteTime - writeAt,
					RowCount:        op.rows,
					BackendID:       backendID,
				})
			}
		}

		before := s.clientWriteTime
		err = s.flushClient()
		_, failed := msg.(*pgproto3.ErrorResponse)
		if (kind == 'E' || failed) && len(records) > 0 {
			records[len(records)-1].ClientDuration += s.clientWriteTime - before
			records[len(records)-1].Duration += s.clientWriteTime - before
			interval = time.Now()
			writeAt = s.clientWriteTime
		}
		if err != nil {
			return 0, records, fmt.Errorf("postgres: extended client response: %w", err)
		}
	}

	return core.TransactionIdle, records, nil
}

// Close implements [core.AdapterSession]. The underlying network connections
// are managed by the Server (via forceCloseAll), so Close only releases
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

// flushClient tracks write time so client backpressure is not labeled backend
// latency.
func (s *session) flushClient() error {
	started := time.Now()
	err := s.clientBackend.Flush()
	s.clientWriteTime += time.Since(started)
	return err
}

// extendedFailure preserves received rows and safely normalizes failure metadata.
func (s *session) extendedFailure(err error, started time.Time) core.QueryRecord {
	qr := core.QueryRecord{
		Err:             err,
		Backend:         s.cfg.BackendAddr,
		Duration:        time.Since(started),
		BackendDuration: time.Since(started),
	}

	if s.current != nil {
		qr.Backend = s.current.Addr()
		qr.BackendID = s.current.ID()
	}

	if len(s.pending) > 0 {
		failed := s.pending[0]
		qr.SQL = failed.sql
		qr.RowCount = failed.rows
		qr.Duration = time.Since(failed.started)
		if failed.kind == 'B' || failed.kind == 'E' {
			qr.Parameters = failed.parameters
		}
	}
	if !s.admissionStarted.IsZero() {
		qr.Duration = time.Since(s.admissionStarted)
	}

	qr.Fingerprints = core.FingerprintSQL(qr.SQL)
	return qr
}

func (s *session) reportExtendedFailure(
	err error,
	queue time.Duration,
	read time.Duration,
	started time.Time,
	observe func(core.QueryRecord),
) {
	qr := s.extendedFailure(err, started)
	qr.BackendDuration = 0
	qr.QueueDuration = queue
	qr.ClientDuration = read
	qr.Duration = time.Since(started) + read
	if !s.admissionStarted.IsZero() {
		qr.Duration = time.Since(s.admissionStarted)
	}
	if observe != nil {
		observe(qr)
	}
}
