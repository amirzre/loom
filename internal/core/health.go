package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// HealthSnapshot is an immutable publication of probe results for one target.
// It never contains credentials or backend error text.
type HealthSnapshot struct {
	// Available indicates eligibility for new routed work.
	Available bool `json:"available"`
	// LastSuccess is the last completed successful real-query probe.
	LastSuccess time.Time `json:"last_success"`
	// LastFailure is the last failed probe. Busy skips do not change it.
	LastFailure time.Time `json:"last_failure"`
	// RecoverySuccesses counts consecutive successes toward recovery.
	RecoverySuccesses int `json:"recovery_successes"`
}

// HealthConfig bounds periodic probes and recovery hysteresis.
type HealthConfig struct {
	// Events receives healthy-to-unhealthy transitions; nil disables publication.
	Events *EventBus
	// Interval defaults to one second; valid range is 10ms through one minute.
	Interval time.Duration
	// Timeout defaults to 500ms and must be between 1ms and Interval.
	Timeout time.Duration
	// RecoverySuccesses defaults to two and must be between one and ten.
	RecoverySuccesses int
}

// HealthManager owns one cancelable, joined probe loop per router target.
// Create one manager per target set before serving traffic; it cannot restart.
type HealthManager struct {
	router *Router
	cfg    HealthConfig
	log    *slog.Logger

	// mu protects lifecycle state and the immutable-after-start done list.
	mu              sync.Mutex
	started, closed bool
	cancel          context.CancelFunc
	done            []chan struct{}
}

// NewHealthManager validates limits and marks every target unavailable until
// its startup probes meet the recovery threshold. It starts no goroutines.
func NewHealthManager(router *Router, cfg HealthConfig, log *slog.Logger) (*HealthManager, error) {
	if router == nil || log == nil {
		return nil, fmt.Errorf("health: router and logger required")
	}

	if cfg.Interval == 0 {
		cfg.Interval = time.Second
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 500 * time.Millisecond
	}
	if cfg.RecoverySuccesses == 0 {
		cfg.RecoverySuccesses = 2
	}

	if cfg.Interval < 10*time.Millisecond ||
		cfg.Interval > time.Minute ||
		cfg.Timeout < time.Millisecond ||
		cfg.Timeout > cfg.Interval ||
		cfg.RecoverySuccesses < 1 ||
		cfg.RecoverySuccesses > 10 {
		return nil, fmt.Errorf("health: invalid interval, timeout or recovery threshold")
	}

	for _, target := range router.targets {
		if target.Pool.healthManaged.Load() {
			return nil, fmt.Errorf("health: pool already managed")
		}
	}

	for _, target := range router.targets {
		target.Pool.healthManaged.Store(true)
		target.health.Store(&HealthSnapshot{})
		target.Pool.healthGauge.Set(0)
	}

	return &HealthManager{router: router, cfg: cfg, log: log}, nil
}

// Start starts each owned loop once, including an immediate startup probe.
func (h *HealthManager) Start(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.started || h.closed {
		return fmt.Errorf("health: manager already started or closed")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("health: start: %w", err)
	}

	ctx, h.cancel = context.WithCancel(ctx)
	h.started = true

	for _, target := range h.router.targets {
		done := make(chan struct{})
		h.done = append(h.done, done)

		go func() {
			defer close(done)

			ticker := time.NewTicker(h.cfg.Interval)
			defer ticker.Stop()

			h.check(ctx, target)
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					h.check(ctx, target)
				}
			}
		}()
	}
	return nil
}

// Close cancels all probes and joins every loop within ctx. It is idempotent;
// after a timeout, callers may call it again to finish joining before pools close.
func (h *HealthManager) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	if h.cancel != nil {
		h.cancel()
	}
	done := append([]chan struct{}(nil), h.done...)
	h.mu.Unlock()

	for _, d := range done {
		select {
		case <-d:
		case <-ctx.Done():
			return fmt.Errorf("health: join: %w", ctx.Err())
		}
	}
	return nil
}

// check runs one bounded probe and publishes the resulting snapshot. Busy
// probes are skipped because they say nothing about backend health.
func (h *HealthManager) check(ctx context.Context, target *routeTarget) {
	if ctx.Err() != nil {
		return
	}

	probeCtx, cancel := context.WithTimeout(ctx, h.cfg.Timeout)
	defer cancel()

	err := target.Pool.Probe(probeCtx)
	if errors.Is(err, ErrProbeBusy) {
		return
	}
	if ctx.Err() != nil {
		// Shutdown is not a backend failure.
		return
	}

	state := *target.health.Load()
	was := state.Available

	if err != nil {
		state.LastFailure = time.Now()
		state.Available = false
		state.RecoverySuccesses = 0
		target.Pool.metrics.Counter("loom_errors_total").With("health").Add(1)
	} else {
		state.LastSuccess = time.Now()
		if state.RecoverySuccesses < h.cfg.RecoverySuccesses {
			state.RecoverySuccesses++
		}
		state.Available = state.RecoverySuccesses >= h.cfg.RecoverySuccesses
	}

	target.health.Store(&state)

	value := 0.0
	if state.Available {
		value = 1
	}
	target.Pool.healthGauge.Set(value)

	switch {
	case was != state.Available && state.Available:
		h.log.Info("backend health recovered", "target", target.Name)
	case was != state.Available:
		h.log.Warn("backend health unavailable", "target", target.Name)
		h.cfg.Events.Publish(Event{Type: BackendUnhealthy, Target: target.Name})
	case err != nil && state.LastSuccess.IsZero():
		h.log.Debug("backend startup probe failed", "target", target.Name)
	}
}
