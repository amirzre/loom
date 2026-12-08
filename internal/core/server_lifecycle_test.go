package core

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/logging"
)

type waitingAdapter struct{ entered chan struct{} }

func (a waitingAdapter) Accept(ctx context.Context, _ net.Conn) (AdapterSession, error) {
	close(a.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

type pipeListener struct {
	connections chan net.Conn
	closed      chan struct{}
	once        sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.connections:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error { l.once.Do(func() { close(l.closed) }); return nil }

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5433} }

func lifecycleLogger() *slog.Logger {
	return logging.New(logging.Config{Level: "error"})
}

func TestServerForcedShutdownCancelsHandshake(t *testing.T) {
	a := waitingAdapter{entered: make(chan struct{})}
	s := NewServer(ServerConfig{Adapter: a}, lifecycleLogger())
	l := &pipeListener{connections: make(chan net.Conn, 1), closed: make(chan struct{})}
	client, server := net.Pipe()

	defer func() { _ = client.Close() }()

	l.connections <- server

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() { done <- s.Serve(ctx, l) }()

	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("handshake did not start")
	}

	cancel()

	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()

	if err := s.Shutdown(shutdownCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServerForcedShutdownBeforeHandlerStarts(t *testing.T) {
	a := waitingAdapter{entered: make(chan struct{})}
	s := NewServer(ServerConfig{Adapter: a}, lifecycleLogger())
	client, server := net.Pipe()

	defer func() { _ = client.Close() }()

	s.forceCloseAll()
	s.wg.Add(1)
	done := make(chan struct{})

	go func() { s.handleConn(1, server, s.log); close(done) }()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("late handler escaped forced shutdown")
	}
	s.wg.Wait()
}

func TestServerListenFailureAllowsShutdown(t *testing.T) {
	s := NewServer(ServerConfig{ListenAddr: "["}, lifecycleLogger())
	if err := s.ListenAndServe(context.Background()); err == nil {
		t.Fatal("invalid listen address accepted")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}
