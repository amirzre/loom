package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig holds the configuration for a [Server].
type ServerConfig struct {
	// ListenAddr is the TCP address to listen on, e.g. "127.0.0.1:5432".
	ListenAddr string

	// BackendAddr is the TCP address of the upstream server used for the
	// raw byte-copy fallback path (no Adapter). e.g. "10.0.0.1:5432".
	BackendAddr string

	// DialTimeout caps how long to spend connecting to BackendAddr.
	// Defaults to 5s when zero. Used only when Adapter is nil.
	DialTimeout time.Duration

	// ShutdownTimeout is the maximum time to wait for active connections
	// to close naturally before force-closing them during [Server.Shutdown].
	// Defaults to 30s when zero.
	ShutdownTimeout time.Duration

	// Adapter provides protocol-aware sessions. Nil uses raw TCP forwarding.
	Adapter Adapter

	// QueryMonitor classifies executions against rolling per-shape baselines.
	// Nil constructs an independent monitor with default limits.
	QueryMonitor *QueryMonitor

	// Metrics receives bounded local observations. Nil uses NoopMetrics.
	Metrics Metrics
}

func (c ServerConfig) dialTimeout() time.Duration {
	if c.DialTimeout <= 0 {
		return 5 * time.Second
	}
	return c.DialTimeout
}

// Server owns client lifecycles and delegates database behavior to Adapter.
// With no adapter it forwards raw TCP bytes to BackendAddr.
type Server struct {
	started time.Time
	running atomic.Bool
	active  atomic.Int64
	cfg     ServerConfig
	log     *slog.Logger

	// mu guards ln, closers, and forcing.
	mu      sync.Mutex
	forcing bool // also cancels handlers that have not started when shutdown expires
	// ln is the active listener; set by Serve, cleared when Serve returns.
	// Shutdown may close it to unblock a stuck Accept during force-shutdown.
	ln net.Listener
	// closers maps connection ID → function that force-closes both sides
	// of that proxied connection. Populated while a connection is active.
	closers map[uint64]func()

	// wg counts active handleConn goroutines. Shutdown must not call
	// wg.Wait() until serving is closed.
	wg sync.WaitGroup

	// serving is closed by Serve when it returns, signalling that no more
	// wg.Add() calls will occur. Shutdown waits for this before calling
	// wg.Wait() to avoid a WaitGroup data race.
	serving chan struct{}

	// connCounter generates unique, monotonically-increasing IDs for
	// structured log correlation across a connection's lifetime.
	connCounter atomic.Uint64
}

// NewServer constructs a [Server].
func NewServer(cfg ServerConfig, log *slog.Logger) *Server {
	if log == nil {
		panic("core: NewServer called with nil logger")
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NoopMetrics{}
	}
	if cfg.QueryMonitor == nil {
		monitor, err := NewQueryMonitor(QueryMonitorConfig{Metrics: cfg.Metrics})
		if err != nil {
			panic("core: invalid default query monitor: " + err.Error())
		}
		cfg.QueryMonitor = monitor
	}
	return &Server{
		started: time.Now(),
		cfg:     cfg,
		log:     log,
		closers: make(map[uint64]func()),
		serving: make(chan struct{}),
	}
}

// ListenAndServe binds to cfg.ListenAddr and serves connections until ctx
// is cancelled or an unrecoverable Accept error occurs.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		close(s.serving)
		s.cfg.Metrics.Counter("loom_errors_total").With("listen").Add(1)
		return fmt.Errorf("server: listen %q: %w", s.cfg.ListenAddr, err)
	}
	return s.Serve(ctx, ln)
}

// Serve runs the accept loop on an already-bound listener.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.running.Store(true)
	defer s.running.Store(false)

	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.ln = nil
		s.mu.Unlock()
		close(s.serving)
	}()

	s.log.Info("server listening",
		"listen_addr", ln.Addr().String(),
		"backend_addr", s.cfg.BackendAddr,
	)

	listenerDone := make(chan struct{})
	stopListener := context.AfterFunc(ctx, func() { _ = ln.Close(); close(listenerDone) })
	defer func() {
		if !stopListener() {
			<-listenerDone
		}
	}()
	defer ln.Close()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			s.cfg.Metrics.Counter("loom_errors_total").With("accept").Add(1)
			return fmt.Errorf("server: accept: %w", err)
		}

		connID := s.connCounter.Add(1)
		log := s.log.With(
			"conn_id", connID,
			"remote_addr", conn.RemoteAddr().String(),
		)
		log.Info("client connected")

		s.active.Add(1)
		s.cfg.Metrics.Gauge("loom_client_connections_active").Add(1)
		s.wg.Add(1)
		//nolint:gosec // G118: false positive — connection lifetime is managed by Shutdown, not Serve's ctx
		go s.handleConn(connID, conn, log)
	}
}

// Shutdown gracefully terminates the server.
func (s *Server) Shutdown(ctx context.Context) error {
	select {
	case <-s.serving:

	case <-ctx.Done():
		s.log.Warn("shutdown grace period expired before accept loop stopped, force-closing")
		s.forceCloseAll()
		<-s.serving
		s.wg.Wait()
		return fmt.Errorf("server: shutdown: %w", ctx.Err())
	}

	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()

	select {
	case <-waitDone:
		s.log.Info("all connections closed gracefully")
		return nil

	case <-ctx.Done():
		s.log.Warn("shutdown grace period expired, force-closing active connections")
		s.forceCloseAll()
		<-waitDone
		return fmt.Errorf("server: shutdown: %w", ctx.Err())
	}
}

// forceCloseAll closes the listener (if still open) and every registered
// connection closer, unblocking any goroutines stuck in Accept or io.Copy.
func (s *Server) forceCloseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forcing = true
	if s.ln != nil {
		s.ln.Close()
	}
	for _, closeAll := range s.closers {
		closeAll()
	}
}

// handleConn owns one client and its cancellation context. Registering the
// closer before dialing or acquiring means forced shutdown also reaches waiters.
func (s *Server) handleConn(connID uint64, client net.Conn, log *slog.Logger) {
	var resultErr error
	started := time.Now()

	defer func() {
		s.active.Add(-1)

		reason := "normal"
		if resultErr != nil {
			reason = "error"
			if errors.Is(resultErr, ErrIdleInTransaction) ||
				errors.Is(resultErr, context.DeadlineExceeded) ||
				errors.Is(resultErr, context.Canceled) {
				reason = "timeout"
			}
		}

		s.cfg.Metrics.Gauge("loom_client_connections_active").Add(-1)
		s.cfg.Metrics.Histogram("loom_client_connection_duration_seconds").Observe(time.Since(started).Seconds())
		s.cfg.Metrics.Counter("loom_client_connections_total").With(reason).Add(1)
	}()
	defer s.wg.Done()
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.mu.Lock()
	s.closers[connID] = func() { cancel(); _ = client.Close() }
	if s.forcing {
		cancel()
		_ = client.Close()
	}
	s.mu.Unlock()

	defer func() { s.mu.Lock(); delete(s.closers, connID); s.mu.Unlock() }()
	if s.cfg.Adapter != nil {
		resultErr = s.serveProtocol(ctx, client, log, strconv.FormatUint(connID, 10))
	} else {
		upstream, err := (&net.Dialer{Timeout: s.cfg.dialTimeout()}).DialContext(ctx, "tcp", s.cfg.BackendAddr)
		if err != nil {
			resultErr = err
			s.cfg.Metrics.Counter("loom_errors_total").With("dial").Add(1)
			log.Warn("backend dial failed", "err", err)
			return
		}
		defer upstream.Close()

		upstreamDone := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { _ = upstream.Close(); close(upstreamDone) })

		defer func() {
			if !stop() {
				<-upstreamDone
			}
		}()
		s.serveRaw(client, upstream, log)
	}

	log.Info("client disconnected")
}

// serveProtocol handles one connection using the configured Adapter.
//
// Raw SQL and backend error text are never logged: query records are reduced to
// safe fingerprint metadata, and error details log only their Go type.
func (s *Server) serveProtocol(
	ctx context.Context,
	client net.Conn,
	log *slog.Logger,
	sessionID string,
) (resultErr error) {
	session, err := s.cfg.Adapter.Accept(ctx, client)
	if err != nil {
		s.cfg.Metrics.Counter("loom_errors_total").With("handshake").Add(1)
		log.Warn("protocol handshake failed")
		log.Debug("protocol handshake detail", "error_type", fmt.Sprintf("%T", err))
		return err
	}

	defer func() {
		if err := session.Close(); err != nil {
			resultErr = errors.Join(resultErr, err)
			s.cfg.Metrics.Counter("loom_errors_total").With("cleanup").Add(1)
			log.Warn("session cleanup failed")
			log.Debug("session cleanup detail", "error_type", fmt.Sprintf("%T", err))
		}
	}()

	err = session.RunLoop(ctx, func(qr QueryRecord) {
		qr.SessionID = sessionID

		shapes := qr.Fingerprints
		if len(shapes) == 0 {
			shapes = FingerprintSQL(qr.SQL)
		}
		qr.Fingerprints = shapes

		observation := s.cfg.QueryMonitor.Observe(qr)
		queryLog := queryLogFor(log, qr).With(
			"session_id", sessionID,
			"slow", observation.Slow,
			"anomalous", observation.Anomalous,
			"baseline_samples", observation.Samples,
			"baseline_p50_ms", milliseconds(observation.P50),
			"baseline_p95_ms", milliseconds(observation.P95),
		)

		for _, shape := range shapes {
			if !shape.Valid {
				s.cfg.Metrics.Counter("loom_errors_total").With("fingerprint").Add(1)
			}
		}

		outcome := "success"
		if qr.Err != nil {
			outcome = "error"
			s.cfg.Metrics.Counter("loom_errors_total").With("query").Add(1)
		}
		queryType := qr.Class.String()

		s.cfg.Metrics.Counter("loom_query_total").With(queryType, outcome).Add(1)
		if !qr.CacheHit {
			s.cfg.Metrics.Histogram("loom_query_backend_duration_seconds").
				With(queryType).Observe(qr.BackendDuration.Seconds())

			poolName := qr.Pool
			if poolName == "" {
				poolName = "primary"
			}
			s.cfg.Metrics.Histogram("loom_query_queue_wait_seconds").
				With(poolName).Observe(qr.QueueDuration.Seconds())
		}
		s.cfg.Metrics.Histogram("loom_query_client_duration_seconds").
			With(queryType).Observe(qr.ClientDuration.Seconds())

		switch {
		case qr.Err != nil:
			queryLog.Warn("query failed", "backend_id", qr.BackendID)
		case observation.Slow || observation.Anomalous:
			queryLog.Warn("query completed",
				"rows", qr.RowCount,
				"backend_id", qr.BackendID,
			)
		default:
			queryLog.Info("query completed",
				"rows", qr.RowCount,
				"backend_id", qr.BackendID,
			)
		}
	})

	if err != nil {
		category := "session"
		if errors.Is(err, ErrIdleInTransaction) {
			category = "idle_in_transaction"
		}
		s.cfg.Metrics.Counter("loom_errors_total").With(category).Add(1)
		log.Warn("session ended", "idle_in_transaction", errors.Is(err, ErrIdleInTransaction))
		log.Debug("session error detail", "error_type", fmt.Sprintf("%T", err))
	}
	return err
}

// queryLogFor attaches safe fingerprint metadata to a query log entry. It never
// attaches SQL, parameters, or backend error text.
func queryLogFor(log *slog.Logger, qr QueryRecord) *slog.Logger {
	shapes := qr.Fingerprints
	if len(shapes) == 0 {
		shapes = FingerprintSQL(qr.SQL)
	}

	queryLog := log.With(
		"fingerprints", shapes,
		"cache_hit", qr.CacheHit,
		"cache_miss", qr.CacheMiss,
		"duration_ms", milliseconds(qr.Duration),
		"queue_ms", milliseconds(qr.QueueDuration),
		"backend_ms", milliseconds(qr.BackendDuration),
		"client_ms", milliseconds(qr.ClientDuration),
	)
	if len(shapes) == 1 {
		queryLog = queryLog.With(
			"fingerprint", shapes[0].Text,
			"fingerprint_hash", shapes[0].Hash,
		)
	}
	return queryLog
}

// milliseconds converts a duration for human-facing structured logs.
func milliseconds(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// serveRaw is the dumb byte-copy path. Used when no Adapter is configured.
func (s *Server) serveRaw(client, upstream net.Conn, log *slog.Logger) {
	errc := make(chan error, 2)

	go func() {
		_, err := io.Copy(upstream, client)
		halfClose(upstream)
		errc <- err
	}()
	go func() {
		_, err := io.Copy(client, upstream)
		halfClose(client)
		errc <- err
	}()

	if err := <-errc; err != nil {
		log.Debug("raw pipe closed", "direction", "first", "err", err)
	}
	_ = client.Close()
	_ = upstream.Close()
	if err := <-errc; err != nil {
		log.Debug("raw pipe closed", "direction", "second", "err", err)
	}
}

// halfClose signals the end of the write side of conn without closing the
// read side, propagating a TCP FIN so the remote peer knows no more data
// is coming from this direction while still being able to send its own.
func halfClose(conn net.Conn) {
	type halfCloser interface {
		CloseWrite() error
	}
	if hc, ok := conn.(halfCloser); ok {
		_ = hc.CloseWrite()
	}
}
