package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig holds the configuration for a [Server].
type ServerConfig struct {
	// ListenAddr is the TCP address to listen on, e.g. "127.0.0.1:5432".
	ListenAddr string

	// BackendAddr is the TCP address of the upstream server, e.g. "10.0.0.1:5432".
	BackendAddr string

	// DialTimeout is the maximum time to spend connecting to the backend
	// for each new client connection. Defaults to 5s when zero.
	DialTimeout time.Duration

	// ShutdownTimeout is the maximum time to wait for active connections
	// to close naturally before force-closing them during [Server.Shutdown].
	// Defaults to 30s when zero.
	ShutdownTimeout time.Duration

	// Adapter is the engine-specific protocol adapter. When non-nil, Loom
	// parses and understands the database wire protocol rather than piping
	// raw bytes. When nil, the Phase 1 dumb byte-copy path is used.
	Adapter Adapter
}

func (c ServerConfig) dialTimeout() time.Duration {
	if c.DialTimeout <= 0 {
		return 5 * time.Second
	}
	return c.DialTimeout
}

// Server is a TCP proxy that accepts client connections and forwards them
// to a single configured backend by piping raw bytes in both directions.
type Server struct {
	cfg ServerConfig
	log *slog.Logger

	// mu guards ln and closers.
	mu sync.Mutex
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
	return &Server{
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
		return fmt.Errorf("server: listen %q: %w", s.cfg.ListenAddr, err)
	}
	return s.Serve(ctx, ln)
}

// Serve runs the accept loop on an already-bound listener.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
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

	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("server: accept: %w", err)
		}

		connID := s.connCounter.Add(1)
		log := s.log.With(
			"conn_id", connID,
			"remote_addr", conn.RemoteAddr().String(),
		)
		log.Info("client connected")

		s.wg.Add(1)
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
	if s.ln != nil {
		s.ln.Close()
	}
	for _, closeAll := range s.closers {
		closeAll()
	}
}

// handleConn manages the full lifecycle of one proxied connection:
// dial the backend, set up the closer, then hand off to either the
// protocol-aware path (when an Adapter is configured) or the dumb
// byte-copy path.
func (s *Server) handleConn(connID uint64, client net.Conn, log *slog.Logger) {
	defer s.wg.Done()
	defer client.Close()

	upstream, err := net.DialTimeout("tcp", s.cfg.BackendAddr, s.cfg.dialTimeout())
	if err != nil {
		log.Warn("backend dial failed",
			"backend_addr", s.cfg.BackendAddr,
			"err", err,
		)
		return
	}
	defer upstream.Close()

	s.mu.Lock()
	s.closers[connID] = func() {
		client.Close()
		upstream.Close()
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.closers, connID)
		s.mu.Unlock()
	}()

	if s.cfg.Adapter != nil {
		s.serveProtocol(client, upstream, log)
	} else {
		s.serveRaw(client, upstream, log)
	}

	log.Info("client disconnected")
}

// serveProtocol handles one connection using the configured Adapter.
func (s *Server) serveProtocol(client, upstream net.Conn, log *slog.Logger) {
	session, err := s.cfg.Adapter.Accept(context.Background(), client, upstream)
	if err != nil {
		log.Warn("protocol handshake failed", "err", err)
		return
	}
	defer session.Close()

	err = session.RunLoop(context.Background(), func(qr QueryRecord) {
		if qr.Err != nil {
			log.Warn("query error",
				"sql", qr.SQL,
				"duration_ms", qr.Duration.Milliseconds(),
				"err", qr.Err,
			)
		} else {
			log.Info("query completed",
				"sql", qr.SQL,
				"duration_ms", qr.Duration.Milliseconds(),
				"rows", qr.RowCount,
			)
		}
	})
	if err != nil {
		log.Debug("session ended", "err", err)
	}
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
