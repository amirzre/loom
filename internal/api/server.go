// Package api exposes Loom's authenticated read-only administration HTTP API.
//
// Every route except GET /healthz requires a Bearer token. The caller owns the
// listener lifecycle and decides whether to serve TLS or loopback HTTP.
package api

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/labstack/echo/v5"
)

// ErrBusy indicates that bounded authentication capacity is occupied.
var ErrBusy = errors.New("api: authentication busy")

// Authenticator verifies one bounded credential without exposing failure detail.
// Implementations must respect cancellation and bound concurrent CPU work.
type Authenticator interface {
	Authenticate(context.Context, string) error
}

// Config injects the observation sources used by the read-only endpoints.
type Config struct {
	// Dashboard serves the public dashboard shell. Data routes stay authenticated.
	Dashboard http.Handler

	// Version is the build version returned by the status endpoint.
	Version string

	// Server supplies lock-free lifecycle snapshots; nil reports inactive state.
	Server *core.Server

	// Pool supplies lock-free capacity snapshots; nil represents direct mode.
	Pool *core.Pool

	// Router exposes every configured target; nil uses the legacy Pool.
	Router *core.Router

	// Monitor supplies bounded query-history snapshots; nil returns empty lists.
	Monitor *core.QueryMonitor

	// Auth verifies Bearer tokens. Nil denies every protected request.
	Auth Authenticator

	// MetricsHandler serves the Prometheus registry behind authentication.
	MetricsHandler http.Handler

	// Metrics records bounded admin observations. Nil uses NoopMetrics.
	Metrics core.Metrics
}

// New builds the admin handler. The caller owns the HTTP server lifecycle and
// must call Handler.Shutdown to stop upgraded query streams before teardown.
func New(cfg Config, log *slog.Logger) (*Handler, error) {
	if log == nil {
		return nil, fmt.Errorf("api: logger is required")
	}
	if cfg.Metrics == nil {
		cfg.Metrics = core.NoopMetrics{}
	}

	instance := rand.Text()
	streams := newQueryStreams(cfg, log, instance)

	e := echo.NewWithConfig(echo.Config{
		Logger:           log,
		HTTPErrorHandler: handleError,
	})

	e.GET("/healthz", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	e.GET("/api/v1/status", func(c *echo.Context) error {
		state := core.ServerSnapshot{}
		if cfg.Server != nil {
			state = cfg.Server.Snapshot()
		}

		return c.JSON(http.StatusOK, struct {
			Version string `json:"version"`
			core.ServerSnapshot
			PoolingEnabled bool `json:"pooling_enabled"`
		}{
			Version:        cfg.Version,
			ServerSnapshot: state,
			PoolingEnabled: cfg.Pool != nil || cfg.Router != nil,
		})
	})

	e.GET("/api/v1/pools", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, poolSnapshots(cfg))
	})

	e.GET("/api/v1/overview", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, overview(c.Request().Context(), cfg, instance))
	})

	for _, kind := range []string{"recent", "slow", "anomalous"} {
		e.GET("/api/v1/queries/"+kind, queryHandler(cfg.Monitor, kind))
	}

	if cfg.MetricsHandler != nil {
		e.GET("/metrics", echo.WrapHandler(cfg.MetricsHandler))
	}

	return &Handler{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ownsStream := false
			// Registered first so it runs after the metrics cleanup below. HTTP's own
			// shutdown does not join hijacked WebSocket handlers.
			defer func() {
				if ownsStream {
					streams.release()
				}
			}()

			started := time.Now()
			route := boundedRoute(r.URL.Path)
			method := "other"
			if r.Method == http.MethodGet {
				method = "GET"
			}
			status := http.StatusOK

			defer func() {
				cfg.Metrics.Counter("loom_admin_requests_total").
					With(route, method, strconv.Itoa(status/100)+"xx").
					Add(1)
				cfg.Metrics.Histogram("loom_admin_request_duration_seconds").
					With(route).
					Observe(time.Since(started).Seconds())
				log.Debug("admin request completed",
					"method", r.Method,
					"path", r.URL.Path,
					"status", status,
					"duration_ms", milliseconds(time.Since(started)),
				)
			}()

			w.Header().Set("Cache-Control", "no-store")
			recorder := &statusWriter{ResponseWriter: w, status: &status}

			if cfg.Dashboard != nil &&
				(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				publicAsset(r.URL.EscapedPath()) {
				cfg.Dashboard.ServeHTTP(recorder, r)
				return
			}

			if r.Method != http.MethodGet || r.URL.EscapedPath() != "/healthz" {
				if err := authenticate(cfg.Auth, r); err != nil {
					status = http.StatusUnauthorized
					if errors.Is(err, ErrBusy) {
						status = http.StatusTooManyRequests
					}

					cfg.Metrics.Counter("loom_auth_failures_total").With("admin_api").Add(1)
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = w.Write([]byte("{\"error\":\"unauthorized\"}\n"))
					return
				}
			}

			if r.Method == http.MethodGet && r.URL.EscapedPath() == queryStreamPath {
				if !streams.acquire() {
					cfg.Metrics.Counter("loom_dashboard_stream_total").With("capacity").Add(1)
					http.Error(recorder, "stream unavailable", http.StatusServiceUnavailable)
					return
				}
				ownsStream = true
				streams.serve(recorder, r)
				return
			}

			e.ServeHTTP(recorder, r)
		}),
		streams: streams,
	}, nil
}

type statusWriter struct {
	http.ResponseWriter
	status *int
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	*w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func boundedRoute(path string) string {
	switch path {
	case queryStreamPath,
		"/api/v1/overview",
		"/healthz",
		"/metrics",
		"/api/v1/status",
		"/api/v1/pools",
		"/api/v1/queries/recent",
		"/api/v1/queries/slow",
		"/api/v1/queries/anomalous":
		return path
	}
	return "other"
}

// publicAsset reports whether a request path belongs to the public dashboard
// shell rather than an authenticated data endpoint.
func publicAsset(path string) bool {
	return path == "/" ||
		path == "/favicon.svg" ||
		strings.HasPrefix(path, "/assets/")
}

var errMissingCredentials = errors.New("missing credentials")

// bearerToken extracts one bounded bearer credential. The query stream route
// may instead carry it in a WebSocket subprotocol when no Authorization header
// is present, because browsers cannot set headers on WebSocket requests.
func bearerToken(r *http.Request) (string, bool) {
	headers := r.Header.Values("Authorization")
	if len(headers) == 1 && len(headers[0]) <= 79 {
		scheme, token, found := strings.Cut(headers[0], " ")
		if found && strings.EqualFold(scheme, "Bearer") && ValidToken(token) {
			return token, true
		}
		return "", false
	}

	if len(headers) == 0 &&
		r.Method == http.MethodGet &&
		r.URL.EscapedPath() == queryStreamPath {
		return streamBearer(r)
	}
	return "", false
}

// authenticate extracts exactly one valid Bearer credential and verifies it.
func authenticate(auth Authenticator, r *http.Request) error {
	token, ok := bearerToken(r)
	if auth == nil || !ok {
		return errMissingCredentials
	}
	return auth.Authenticate(r.Context(), token)
}

// queryHandler serves one bounded history view.
func queryHandler(monitor *core.QueryMonitor, kind string) echo.HandlerFunc {
	return func(c *echo.Context) error {
		values, err := url.ParseQuery(c.Request().URL.RawQuery)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid query parameters"})
		}

		limit := 100
		for key, value := range values {
			if key != "limit" || len(value) != 1 {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid query parameters"})
			}

			limit, err = strconv.Atoi(value[0])
			if err != nil || limit < 1 || limit > 1000 {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid limit"})
			}
		}

		rows := make([]queryDTO, 0)
		if monitor != nil {
			for _, observation := range monitor.RecentFiltered(
				c.Request().Context(),
				limit,
				kind == "slow",
				kind == "anomalous",
			) {
				rows = append(rows, toQueryDTO(observation))
			}
		}
		return c.JSON(http.StatusOK, rows)
	}
}

// handleError keeps error responses small and free of internal details.
func handleError(c *echo.Context, err error) {
	code := echo.StatusCode(err)
	if code == 0 {
		code = http.StatusInternalServerError
	}

	message := "request failed"
	switch code {
	case http.StatusNotFound:
		message = "not found"
	case http.StatusMethodNotAllowed:
		message = "method not allowed"
	case http.StatusBadRequest:
		message = "invalid request"
	}

	_ = c.JSON(code, map[string]string{"error": message})
}

// Server owns the admin HTTP listener and its shutdown path.
type Server struct {
	http     *http.Server
	ln       net.Listener
	done     chan struct{}
	serveErr error
}

// Start binds addr and serves plaintext HTTP. Loopback-only unless explicitly
// configured otherwise by the caller.
func Start(addr string, handler http.Handler, log *slog.Logger) (*Server, error) {
	return start(addr, handler, log, nil)
}

// StartTLS validates the certificate/key before binding and serves TLS 1.2 or
// newer.
func StartTLS(addr string, handler http.Handler, log *slog.Logger, certFile, keyFile string) (*Server, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("api: invalid TLS certificate/key")
	}

	return start(addr, handler, log, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	})
}

func start(addr string, handler http.Handler, log *slog.Logger, tlsConfig *tls.Config) (*Server, error) {
	if handler == nil || log == nil {
		return nil, fmt.Errorf("api: handler and logger are required")
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("api: listen %q: %w", addr, err)
	}
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
	}

	s := &Server{
		http: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       5 * time.Second,
			WriteTimeout:      35 * time.Second,
			IdleTimeout:       30 * time.Second,
			MaxHeaderBytes:    1 << 20,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
		},
		ln:   ln,
		done: make(chan struct{}),
	}

	go func() {
		defer close(s.done)

		err := s.http.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.serveErr = fmt.Errorf("api: serve: %w", err)
			log.Error("admin API server failed", "err", err)
		}
	}()

	log.Info("admin API listening",
		"listen_addr", ln.Addr().String(),
		"tls", tlsConfig != nil,
	)
	return s, nil
}

// Addr reports the bound listener address.
func (s *Server) Addr() string {
	return s.ln.Addr().String()
}

// Done closes when the serve loop stops.
func (s *Server) Done() <-chan struct{} {
	return s.done
}

// Err reports a serve failure, if any. It is safe after Done is closed.
func (s *Server) Err() error {
	return s.serveErr
}

// Shutdown stops accepting requests and waits for active handlers.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.http.Shutdown(ctx)
	if err != nil {
		_ = s.http.Close()
	}
	<-s.done
	return errors.Join(err, s.serveErr)
}
