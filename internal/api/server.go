// Package api exposes Loom's read-only administration HTTP API.
//
// The API has no authentication by design. It is meant for a locally installed
// Loom; bind it to loopback unless the surrounding network is trusted.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/labstack/echo/v5"
)

// Config injects the observation sources used by the read-only endpoints.
type Config struct {
	// Version is the build version returned by the status endpoint.
	Version string

	// Server supplies lock-free lifecycle snapshots; nil reports inactive state.
	Server *core.Server

	// Pool supplies lock-free capacity snapshots; nil represents direct mode.
	Pool *core.Pool

	// Monitor supplies bounded query-history snapshots; nil returns empty lists.
	Monitor *core.QueryMonitor
}

// New builds the admin handler. The caller owns the HTTP server lifecycle.
func New(cfg Config, log *slog.Logger) (http.Handler, error) {
	if log == nil {
		return nil, fmt.Errorf("api: logger is required")
	}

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
			PoolingEnabled: cfg.Pool != nil,
		})
	})

	e.GET("/api/v1/pools", func(c *echo.Context) error {
		rows := []core.PoolSnapshot{}
		if cfg.Pool != nil {
			rows = append(rows, cfg.Pool.Snapshot())
		}
		return c.JSON(http.StatusOK, rows)
	})

	for _, kind := range []string{"recent", "slow", "anomalous"} {
		e.GET("/api/v1/queries/"+kind, queryHandler(cfg.Monitor, kind))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("Cache-Control", "no-store")

		e.ServeHTTP(w, r)

		log.Debug("admin request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"duration_ms", milliseconds(time.Since(started)),
		)
	}), nil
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
	http *http.Server
	ln   net.Listener
	done chan error
}

// Start binds addr and serves handler in a background goroutine.
func Start(addr string, handler http.Handler, log *slog.Logger) (*Server, error) {
	if log == nil {
		return nil, fmt.Errorf("api: logger is required")
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("api: listen %q: %w", addr, err)
	}

	s := &Server{
		http: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
		},
		ln:   ln,
		done: make(chan error, 1),
	}

	go func() {
		err := s.http.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.done <- err
	}()

	log.Info("admin API listening", "listen_addr", ln.Addr().String())
	return s, nil
}

// Addr reports the bound listener address.
func (s *Server) Addr() string {
	return s.ln.Addr().String()
}

// Done reports the serve result after the listener stops.
func (s *Server) Done() <-chan error {
	return s.done
}

// Shutdown stops accepting requests and waits for active handlers.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}
