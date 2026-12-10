package core

import (
	"container/list"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// QueryMonitorConfig bounds per-backend/query-shape rolling baselines.
//
// Zero values select defaults in [NewQueryMonitor]. Validate requires explicit
// values, so configuration loading should apply defaults before validating.
type QueryMonitorConfig struct {
	// SlowThreshold defaults to 1s and compares backend time only.
	SlowThreshold time.Duration

	// AnomalyMultiplier defaults to 3. The current duration must strictly exceed
	// multiplier × prior p95.
	AnomalyMultiplier float64

	// MinSamples defaults to 20 prior successful executions before anomaly
	// detection activates.
	MinSamples int

	// Window defaults to 128 recent successful samples per key, at most 1024.
	Window int

	// MaxKeys defaults to 4096 LRU keys, at most 65536. MaxKeys × Window cannot
	// exceed 1048576 samples.
	MaxKeys int
}

// Validate rejects invalid explicit settings and excessive memory bounds.
func (c QueryMonitorConfig) Validate() error {
	switch {
	case c.SlowThreshold <= 0:
		return fmt.Errorf("query monitor: slow_threshold must be positive")
	case math.IsNaN(c.AnomalyMultiplier) ||
		math.IsInf(c.AnomalyMultiplier, 0) ||
		c.AnomalyMultiplier <= 1 ||
		c.AnomalyMultiplier > 1000:
		return fmt.Errorf("query monitor: anomaly_multiplier must be finite and in (1,1000]")
	case c.Window < 1 || c.Window > 1024:
		return fmt.Errorf("query monitor: window must be in [1,1024]")
	case c.MinSamples < 1 || c.MinSamples > c.Window:
		return fmt.Errorf("query monitor: min_samples must be in [1,window]")
	case c.MaxKeys < 1 || c.MaxKeys > 65536 || c.MaxKeys > 1048576/c.Window:
		return fmt.Errorf("query monitor: max_keys must be in [1,65536] and max_keys × window at most 1048576")
	}
	return nil
}

// QueryObservation describes one execution against its prior successful samples.
// It contains no raw SQL, parameter values, or backend error text.
type QueryObservation struct {
	// Fingerprint is the safe statement shape. Multi-shape records are ineligible
	// for training.
	Fingerprint Fingerprint `json:"fingerprint"`

	// Backend is the credential-free upstream identity used for grouping.
	Backend string `json:"backend"`

	// Samples is the number of prior samples, capped by the rolling window.
	Samples int `json:"samples"`

	// P50 is the prior window's nearest-rank median backend duration.
	P50 time.Duration `json:"p50"`

	// P95 is the prior window's nearest-rank 95th percentile backend duration.
	P95 time.Duration `json:"p95"`

	// Slow reports backend duration strictly above the absolute threshold.
	Slow bool `json:"slow"`

	// Anomalous reports a regression relative to an adequately warmed prior p95.
	Anomalous bool `json:"anomalous"`
}

type baselineKey struct {
	backend string
	hash    string
}

type baseline struct {
	key     baselineKey
	samples []time.Duration
	next    int
}

// QueryMonitor owns bounded rolling baselines and starts no goroutines.
// Observe is concurrency-safe and performs no network I/O.
type QueryMonitor struct {
	cfg QueryMonitorConfig

	// mu protects keys, recency, and every rolling sample window.
	mu     sync.Mutex
	keys   map[baselineKey]*list.Element
	recent list.List
}

// NewQueryMonitor constructs independent baselines, applying documented defaults.
func NewQueryMonitor(cfg QueryMonitorConfig) (*QueryMonitor, error) {
	if cfg.SlowThreshold == 0 {
		cfg.SlowThreshold = time.Second
	}
	if cfg.AnomalyMultiplier == 0 {
		cfg.AnomalyMultiplier = 3
	}
	if cfg.MinSamples == 0 {
		cfg.MinSamples = 20
	}
	if cfg.Window == 0 {
		cfg.Window = 128
	}
	if cfg.MaxKeys == 0 {
		cfg.MaxKeys = 4096
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return &QueryMonitor{cfg: cfg, keys: make(map[baselineKey]*list.Element)}, nil
}

// Observe classifies using only backend duration, then inserts eligible samples.
//
// Errors, missing backends, invalid shapes, zero-duration executions, and
// multi-statement records never train a baseline. The comparison uses the prior
// window, so a sample is never compared against itself.
func (m *QueryMonitor) Observe(q QueryRecord) QueryObservation {
	o := QueryObservation{
		Backend: q.Backend,
		Slow:    q.BackendDuration > m.cfg.SlowThreshold,
	}

	if len(q.Fingerprints) == 1 {
		o.Fingerprint = q.Fingerprints[0]
	} else {
		o.Fingerprint = FingerprintSQL("")[0]
	}

	eligible := q.Err == nil &&
		q.BackendDuration > 0 &&
		q.Backend != "" &&
		len(q.Backend) <= 512 &&
		len(q.Fingerprints) == 1 &&
		o.Fingerprint.Valid &&
		len(o.Fingerprint.Hash) == 64
	if !eligible {
		return o
	}

	key := baselineKey{backend: q.Backend, hash: o.Fingerprint.Hash}

	m.mu.Lock()
	defer m.mu.Unlock()

	element := m.keys[key]
	if element != nil {
		b := element.Value.(*baseline)

		ordered := slices.Clone(b.samples)
		slices.Sort(ordered)
		o.Samples = len(ordered)
		o.P50 = ordered[(len(ordered)-1)/2]
		o.P95 = ordered[(95*len(ordered)+99)/100-1]
		o.Anomalous = o.Samples >= m.cfg.MinSamples &&
			float64(q.BackendDuration) > m.cfg.AnomalyMultiplier*float64(o.P95)

		if len(b.samples) < m.cfg.Window {
			b.samples = append(b.samples, q.BackendDuration)
		} else {
			b.samples[b.next] = q.BackendDuration
			b.next = (b.next + 1) % m.cfg.Window
		}
		m.recent.MoveToFront(element)
		return o
	}

	if len(m.keys) >= m.cfg.MaxKeys {
		oldest := m.recent.Back()
		delete(m.keys, oldest.Value.(*baseline).key)
		m.recent.Remove(oldest)
	}

	// Clone key strings so a baseline never retains caller-owned memory.
	key = baselineKey{
		backend: strings.Clone(key.backend),
		hash:    strings.Clone(key.hash),
	}
	b := &baseline{
		key:     key,
		samples: make([]time.Duration, 1, m.cfg.Window),
	}
	b.samples[0] = q.BackendDuration
	m.keys[key] = m.recent.PushFront(b)

	return o
}
