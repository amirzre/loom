package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/coder/websocket"
)

const (
	// queryStreamPath is the authenticated WebSocket endpoint for live queries.
	queryStreamPath = "/api/v1/ws/queries"

	// queryStreamProtocol is the only subprotocol selected by the server.
	queryStreamProtocol = "loom.queries.v1"

	// streamBatchSize bounds how many query updates one frame may carry.
	streamBatchSize = 128

	// maxStreamClients bounds concurrently admitted WebSocket handlers.
	maxStreamClients = 32

	// streamPollInterval controls how often streams check for new queries.
	streamPollInterval = 250 * time.Millisecond

	// streamWriteTimeout bounds one WebSocket frame write.
	streamWriteTimeout = 2 * time.Second

	// streamKeepaliveInterval forces an empty frame when nothing changed.
	streamKeepaliveInterval = 2 * time.Second
)

// Handler serves the admin application and owns upgraded query-stream handlers.
// Shutdown must be called before its owning HTTP server's Shutdown because
// net/http does not close or join hijacked WebSocket connections.
type Handler struct {
	http.Handler
	streams *queryStreams
}

// Shutdown stops new streams, cancels existing streams and joins their handlers.
// It is idempotent; after a deadline, callers can retry joining with a new context.
func (h *Handler) Shutdown(ctx context.Context) error {
	return h.streams.shutdown(ctx)
}

// queryStreams tracks the lifecycle and admission limit of live query streams.
type queryStreams struct {
	ctx    context.Context
	cancel context.CancelFunc

	// mu protects closed, active and the once-closed done channel.
	mu       sync.Mutex
	closed   bool
	active   int
	done     chan struct{}
	cfg      Config
	log      *slog.Logger
	instance string
}

func newQueryStreams(cfg Config, log *slog.Logger, instance string) *queryStreams {
	ctx, cancel := context.WithCancel(context.Background())
	return &queryStreams{
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		cfg:      cfg,
		log:      log,
		instance: instance,
	}
}

func (s *queryStreams) shutdown(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		if s.active == 0 {
			close(s.done)
		}
	}
	s.mu.Unlock()

	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("api: join query streams: %w", ctx.Err())
	}
}

func (s *queryStreams) acquire() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed || s.active >= maxStreamClients {
		return false
	}

	s.active++
	s.cfg.Metrics.Gauge("loom_dashboard_stream_clients").Add(1)
	return true
}

func (s *queryStreams) release() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.active--
	s.cfg.Metrics.Gauge("loom_dashboard_stream_clients").Add(-1)
	if s.closed && s.active == 0 {
		close(s.done)
	}
}

// streamBearer extracts a bounded base64url bearer token from the WebSocket
// subprotocol header. Browser WebSocket constructors cannot set Authorization.
// The credential subprotocol is never selected or echoed by the server.
func streamBearer(r *http.Request) (string, bool) {
	values := r.Header.Values("Sec-WebSocket-Protocol")
	if len(values) != 1 || len(values[0]) > 256 {
		return "", false
	}

	protocols := strings.Split(values[0], ",")
	if len(protocols) != 2 {
		return "", false
	}

	protocol, encoded := "", ""
	for _, candidate := range protocols {
		candidate = strings.TrimSpace(candidate)
		switch {
		case candidate == queryStreamProtocol:
			if protocol != "" {
				return "", false
			}
			protocol = candidate
		case strings.HasPrefix(candidate, "loom.bearer."):
			if encoded != "" {
				return "", false
			}
			encoded = strings.TrimPrefix(candidate, "loom.bearer.")
		default:
			return "", false
		}
	}

	if protocol == "" || encoded == "" || len(encoded) > 96 {
		return "", false
	}

	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !ValidToken(string(decoded)) {
		return "", false
	}
	return string(decoded), true
}

// sameOrigin rejects cross-origin browser WebSocket handshakes. Non-browser
// clients without an Origin header still require bearer authentication.
func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}

	origin, err := url.Parse(origins[0])
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return err == nil &&
		origin.Scheme == scheme &&
		strings.EqualFold(origin.Host, r.Host) &&
		origin.User == nil &&
		origin.Path == "" &&
		origin.RawQuery == "" &&
		origin.Fragment == "" &&
		!origin.ForceQuery
}

// queryFrame is the JSON message sent for each WebSocket stream update.
type queryFrame struct {
	Type     string     `json:"type"`
	Instance string     `json:"instance_id"`
	Cursor   string     `json:"cursor"`
	Reset    bool       `json:"reset"`
	Dropped  uint64     `json:"dropped"`
	Queries  []queryDTO `json:"queries"`
}

// serve upgrades an authenticated request and streams bounded query batches.
func (s *queryStreams) serve(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	after := uint64(0)
	instance := ""
	if err == nil {
		for key, value := range values {
			if len(value) != 1 {
				err = errors.New("duplicate parameter")
				break
			}
			switch key {
			case "after":
				after, err = strconv.ParseUint(value[0], 10, 64)
			case "instance":
				instance = value[0]
				if len(instance) > 32 {
					err = errors.New("invalid instance")
				}
			default:
				err = errors.New("unknown parameter")
			}
			if err != nil {
				break
			}
		}
	}
	if err != nil {
		http.Error(w, "invalid stream parameters", http.StatusBadRequest)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}

	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:    []string{queryStreamProtocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	defer func() { _ = connection.CloseNow() }()

	s.cfg.Metrics.Counter("loom_dashboard_stream_total").With("connected").Add(1)
	s.log.Debug("query stream connected")
	connection.SetReadLimit(1024)

	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	ctx = connection.CloseRead(ctx)

	newest := uint64(0)
	if s.cfg.Monitor != nil {
		newest = s.cfg.Monitor.Summary(ctx).Total
	}

	reset := instance != s.instance || after > newest
	if reset {
		after = newest - min(newest, 100)
	}

	ticker := time.NewTicker(streamPollInterval)
	defer ticker.Stop()

	first := true
	lastWrite := time.Now()
	for {
		if ctx.Err() != nil {
			return
		}

		batch := core.QueryBatch{Cursor: after}
		if s.cfg.Monitor != nil {
			batch = s.cfg.Monitor.ReadQueries(ctx, after, streamBatchSize)
		}

		due := first || len(batch.Queries) > 0 || batch.Dropped > 0 ||
			time.Since(lastWrite) >= streamKeepaliveInterval
		if due {
			rows := make([]queryDTO, 0, len(batch.Queries))
			for _, update := range batch.Queries {
				row := toQueryDTO(update.Observation)
				row.Sequence = strconv.FormatUint(update.Sequence, 10)
				row.Parameters = nil
				rows = append(rows, row)
			}

			frame := queryFrame{
				Type:     "queries",
				Instance: s.instance,
				Cursor:   strconv.FormatUint(batch.Cursor, 10),
				Reset:    reset && first,
				Dropped:  batch.Dropped,
				Queries:  rows,
			}
			payload, marshalErr := json.Marshal(frame)
			writeErr := marshalErr
			if writeErr == nil {
				writeCtx, writeCancel := context.WithTimeout(ctx, streamWriteTimeout)
				writeErr = connection.Write(writeCtx, websocket.MessageText, payload)
				writeCancel()
			}
			if writeErr != nil {
				if s.ctx.Err() == nil {
					s.cfg.Metrics.Counter("loom_dashboard_stream_total").With("error").Add(1)
					s.log.Debug("query stream write failed")
				}
				return
			}

			if batch.Dropped > 0 {
				s.cfg.Metrics.Counter("loom_dashboard_stream_dropped_total").Add(float64(batch.Dropped))
				s.log.Debug("query stream history overwritten", "dropped", batch.Dropped)
			}
			after = batch.Cursor
			first = false
			lastWrite = time.Now()
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
