package core

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// QueryParameters contains bounded opt-in values and redacts itself as a
// collection when logged.
type QueryParameters []QueryParameter

// LogValue hides collection contents at every structured logging level.
func (p QueryParameters) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("count", len(p)),
		slog.String("values", "[REDACTED]"),
	)
}

// QueryHistory is an independent newest-first observation snapshot. Structured
// logging hides its contents so opt-in parameter values cannot leak via a slice.
type QueryHistory []QueryObservation

// LogValue summarizes the snapshot without exposing parameter values.
func (h QueryHistory) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("count", len(h)))
}

// QueryParameter is an explicitly opted-in, bounded Bind parameter snapshot.
// Its structured log value always hides Value, including at Debug level.
type QueryParameter struct {
	// Value is bounded text, or base64 when Binary is true. Never log it directly.
	Value string `json:"value"`

	// Binary indicates base64 encoding of binary wire data.
	Binary bool `json:"binary"`

	// Null distinguishes SQL NULL from an empty value.
	Null bool `json:"null"`

	// Truncated indicates that this value or trailing parameters exceeded
	// capture limits.
	Truncated bool `json:"truncated"`
}

// LogValue structurally excludes parameter contents.
func (p QueryParameter) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("value", "[REDACTED]"),
		slog.Bool("binary", p.Binary),
		slog.Bool("null", p.Null),
		slog.Bool("truncated", p.Truncated),
	)
}

// LogValue excludes optional captured parameters even when an entire
// observation is logged.
func (o QueryObservation) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("fingerprint", o.Fingerprint),
		slog.String("backend", o.Backend),
		slog.String("session_id", o.SessionID),
		slog.Bool("failed", o.Failed),
		slog.Bool("slow", o.Slow),
		slog.Bool("anomalous", o.Anomalous),
		slog.Duration("backend_duration", o.BackendDuration),
		slog.Int("parameter_count", len(o.Parameters)),
	)
}

type historyEntry struct {
	sequence    uint64
	observation QueryObservation
}

type queryHistory struct {
	// mu serializes writers only. Readers load atomic slots and never acquire it.
	mu      sync.Mutex
	entries []atomic.Pointer[historyEntry]
	newest  atomic.Uint64
}

func (h *queryHistory) add(observation QueryObservation) {
	// Strings are already owned/immutable; the caller receives a different
	// parameter slice.
	observation.Parameters = slices.Clone(observation.Parameters)

	h.mu.Lock()
	sequence := h.newest.Load() + 1
	h.entries[(sequence-1)%uint64(len(h.entries))].Store(&historyEntry{
		sequence:    sequence,
		observation: observation,
	})
	h.newest.Store(sequence)
	h.mu.Unlock()
}

// Recent returns independent newest-first snapshots, capped at the fixed
// history capacity. A nonpositive limit requests all retained records. Canceled
// reads return nil. No raw SQL, errors, or trace contexts are retained;
// parameter values are present only when capture was explicitly enabled.
func (m *QueryMonitor) Recent(ctx context.Context, limit int) QueryHistory {
	return m.RecentFiltered(ctx, limit, false, false)
}

// RecentFiltered scans bounded atomic history slots and clones only matching
// rows up to limit. Enabled slowOnly/anomalousOnly predicates are combined with
// AND. Concurrent overwrites may omit entries; quiescent reads are complete.
func (m *QueryMonitor) RecentFiltered(
	ctx context.Context,
	limit int,
	slowOnly bool,
	anomalousOnly bool,
) QueryHistory {
	if ctx.Err() != nil {
		return nil
	}

	h := m.history
	newest := h.newest.Load()
	count := len(h.entries)
	if newest < uint64(count) {
		count = int(newest) //nolint:gosec // newest is smaller than the fixed capacity.
	}
	if limit <= 0 || limit > count {
		limit = count
	}

	result := make(QueryHistory, 0, limit)
	for offset := uint64(0); offset < uint64(count) && len(result) < limit; offset++ {
		if ctx.Err() != nil {
			return nil
		}

		sequence := newest - offset
		entry := h.entries[(sequence-1)%uint64(len(h.entries))].Load()
		if entry == nil || entry.sequence != sequence {
			continue
		}

		observation := entry.observation
		if slowOnly && !observation.Slow || anomalousOnly && !observation.Anomalous {
			continue
		}
		observation.Parameters = slices.Clone(observation.Parameters)
		result = append(result, observation)
	}
	return result
}

// boundedQueryString caps a retained string and repairs invalid UTF-8 copy
// boundaries. The result never aliases a caller-owned backing array.
func boundedQueryString(s string, maxLen int) (string, bool) {
	truncated := len(s) > maxLen
	if truncated {
		s = s[:maxLen]
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
		truncated = true
	}
	return strings.Clone(s), truncated
}

// retainObservation bounds caller metadata before it enters the history ring.
func (m *QueryMonitor) retainObservation(observation QueryObservation, record QueryRecord) QueryObservation {
	observation.Backend, _ = boundedQueryString(observation.Backend, 512)
	observation.BackendID, _ = boundedQueryString(record.BackendID, 512)
	observation.SessionID, _ = boundedQueryString(record.SessionID, 128)
	observation.Fingerprint.Hash, _ = boundedQueryString(observation.Fingerprint.Hash, 64)

	text, cut := boundedQueryString(observation.Fingerprint.Text, 1024)
	observation.Fingerprint.Text = text
	observation.Fingerprint.Truncated = observation.Fingerprint.Truncated || cut

	if !m.cfg.CaptureParameters {
		return observation
	}

	count := min(len(record.Parameters), 32)
	observation.Parameters = make([]QueryParameter, count)
	remaining := 4096

	for i := range observation.Parameters {
		parameter := record.Parameters[i]
		value, truncated := boundedQueryString(parameter.Value, remaining)
		remaining -= len(value)
		parameter.Value = value
		parameter.Truncated = parameter.Truncated || truncated
		observation.Parameters[i] = parameter
	}
	if count > 0 && len(record.Parameters) > count {
		observation.Parameters[count-1].Truncated = true
	}

	return observation
}
