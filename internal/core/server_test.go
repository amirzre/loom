package core_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
)

// discardLogger returns a logger that writes to /dev/null (for tests that
// don't need to inspect log output).
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// startEchoBackend starts a TCP server that echoes every byte it receives.
// It is shut down when t's cleanup runs.
func startEchoBackend(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo backend listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(conn)
		}
	}()

	return ln.Addr().String()
}

// startServer starts a Server backed by backendAddr.
func startServer(t *testing.T, backendAddr string, cfg core.ServerConfig) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pre-bind: %v", err)
	}
	listenAddr := ln.Addr().String()

	cfg.BackendAddr = backendAddr
	cfg.ListenAddr = listenAddr
	srv := core.NewServer(cfg, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())

	serveErrC := make(chan error, 1)
	go func() { serveErrC <- srv.Serve(ctx, ln) }()

	t.Cleanup(func() {
		cancel()
		shutCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		if err := srv.Shutdown(shutCtx); err != nil {
			if !strings.Contains(err.Error(), "context") {
				t.Logf("server shutdown: %v", err)
			}
		}
		if err := <-serveErrC; err != nil {
			t.Logf("serve returned: %v", err)
		}
	})

	return listenAddr
}

// dial opens a TCP connection to addr with a 1-second timeout.
func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestServerBasicProxy(t *testing.T) {
	backendAddr := startEchoBackend(t)
	listenAddr := startServer(t, backendAddr, core.ServerConfig{
		DialTimeout: time.Second,
	})

	conn := dial(t, listenAddr)

	want := "hello loom"
	if _, err := io.WriteString(conn, want); err != nil {
		t.Fatalf("write: %v", err)
	}

	buf := make([]byte, len(want))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if got := string(buf); got != want {
		t.Errorf("echo = %q; want %q", got, want)
	}
}

func TestServerMultipleClients(t *testing.T) {
	backendAddr := startEchoBackend(t)
	listenAddr := startServer(t, backendAddr, core.ServerConfig{
		DialTimeout: time.Second,
	})

	const numClients = 5
	errC := make(chan error, numClients)

	for i := 0; i < numClients; i++ {
		go func(id int) {
			conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
			if err != nil {
				errC <- err
				return
			}
			defer conn.Close()

			msg := "client"
			if _, err := io.WriteString(conn, msg); err != nil {
				errC <- err
				return
			}
			buf := make([]byte, len(msg))
			if _, err := io.ReadFull(conn, buf); err != nil {
				errC <- err
				return
			}
			errC <- nil
		}(i)
	}

	for i := 0; i < numClients; i++ {
		if err := <-errC; err != nil {
			t.Errorf("client %d: %v", i, err)
		}
	}
}

func TestServerClientDisconnect(t *testing.T) {
	backendAddr := startEchoBackend(t)
	listenAddr := startServer(t, backendAddr, core.ServerConfig{
		DialTimeout: time.Second,
	})

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Close()

	time.Sleep(200 * time.Millisecond)
}

func TestServerBackendUnavailable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	unavailableAddr := ln.Addr().String()
	ln.Close()

	listenAddr := startServer(t, unavailableAddr, core.ServerConfig{
		DialTimeout: 200 * time.Millisecond,
	})

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 64)
	_, err = conn.Read(buf)
	if err == nil {
		t.Error("expected EOF or reset after backend dial failure, got nil")
	}
}

func TestServerGracefulShutdown(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	defer backendLn.Close()

	backendDone := make(chan struct{})
	go func() {
		defer close(backendDone)
		conn, err := backendLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(150 * time.Millisecond)
	}()

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	listenAddr := proxyLn.Addr().String()

	cfg := core.ServerConfig{
		BackendAddr:     backendLn.Addr().String(),
		DialTimeout:     time.Second,
		ShutdownTimeout: 2 * time.Second,
	}
	srv := core.NewServer(cfg, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	go srv.Serve(ctx, proxyLn)

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(30 * time.Millisecond)

	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()

	start := time.Now()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Errorf("Shutdown returned unexpected error: %v", err)
	}
	elapsed := time.Since(start)

	if elapsed < 100*time.Millisecond {
		t.Errorf("Shutdown returned too quickly (%v); expected to wait for connection", elapsed)
	}

	<-backendDone
}

func TestServerForcedShutdown(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("backend listen: %v", err)
	}
	defer backendLn.Close()

	go func() {
		conn, err := backendLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(10 * time.Second)
	}()

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	listenAddr := proxyLn.Addr().String()

	cfg := core.ServerConfig{
		BackendAddr: backendLn.Addr().String(),
		DialTimeout: time.Second,
	}
	srv := core.NewServer(cfg, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	go srv.Serve(ctx, proxyLn)

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer shutCancel()

	start := time.Now()
	err = srv.Shutdown(shutCtx)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("expected Shutdown to return an error when grace period expires")
	}
	if elapsed > 2*time.Second {
		t.Errorf("Shutdown took too long (%v); expected ~100ms", elapsed)
	}
}

func TestServerShutdownContextCancelled(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer backendLn.Close()

	go func() {
		conn, _ := backendLn.Accept()
		if conn != nil {
			defer conn.Close()
			time.Sleep(10 * time.Second)
		}
	}()

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	listenAddr := proxyLn.Addr().String()

	srv := core.NewServer(core.ServerConfig{
		BackendAddr: backendLn.Addr().String(),
		DialTimeout: time.Second,
	}, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	go srv.Serve(ctx, proxyLn)

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	cancel()

	alreadyCancelled, alreadyCancel := context.WithCancel(context.Background())
	alreadyCancel()

	start := time.Now()
	err = srv.Shutdown(alreadyCancelled)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("expected error from Shutdown with cancelled context")
	}
	if elapsed > time.Second {
		t.Errorf("Shutdown with cancelled context took too long: %v", elapsed)
	}
}

func TestServerNewServerNilLogger(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic for nil logger, got none")
		}
	}()
	core.NewServer(core.ServerConfig{}, nil)
}

func TestServerHalfClose(t *testing.T) {
	backendAddr := startEchoBackend(t)
	listenAddr := startServer(t, backendAddr, core.ServerConfig{
		DialTimeout: time.Second,
	})

	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}

	tc, ok := conn.(*net.TCPConn)
	if !ok {
		t.Skip("connection is not a *net.TCPConn — cannot test CloseWrite")
	}
	if err := tc.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}

	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	n, readErr := conn.Read(buf)
	if n != 0 || readErr == nil {
		t.Logf("after CloseWrite: read n=%d err=%v", n, readErr)
		if readErr == nil {
			t.Error("expected EOF after half-close, got nil error")
		}
	}
}
