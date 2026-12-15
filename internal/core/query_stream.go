package core

import (
	"context"
	"log/slog"
)

// QueryUpdate identifies one retained execution independently of its timestamp.
// Observation never contains captured parameters on this read path.
type QueryUpdate struct {
	// Sequence increases monotonically within one monitor's lifetime.
	Sequence uint64

	// Observation is a bounded value snapshot with Parameters removed.
	Observation QueryObservation
}

// QueryBatch is an oldest-first bounded read of newly completed executions.
type QueryBatch struct {
	// Cursor is the last inspected sequence; resume after this value.
	Cursor uint64

	// Dropped counts overwritten records skipped between after and Cursor.
	Dropped uint64

	// Queries contains at most 128 updates without parameter values.
	Queries []QueryUpdate
}

// LogValue summarizes a batch without reflecting query metadata into logs.
func (b QueryBatch) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("queries", len(b.Queries)),
		slog.Uint64("dropped", b.Dropped),
	)
}

// ReadQueries reads after a sequence without writer locks, new subscriptions or
// per-reader queues. Limit is clamped to 1-128 (nonpositive selects 128).
// Overwrites advance Cursor and count Dropped; timestamps never drive ordering.
// Callers reset the cursor when switching monitors. Cancellation keeps after.
func (m *QueryMonitor) ReadQueries(ctx context.Context, after uint64, limit int) QueryBatch {
	initial := after
	result := QueryBatch{Cursor: after, Queries: []QueryUpdate{}}
	if ctx.Err() != nil {
		return result
	}

	if limit <= 0 || limit > 128 {
		limit = 128
	}

	history := m.history
	newest := history.newest.Load()
	if after >= newest {
		return result
	}

	capacity := uint64(len(history.entries))
	if newest > capacity && after < newest-capacity {
		result.Dropped = newest - capacity - after
		after = newest - capacity
		result.Cursor = after
	}

	count := min(newest-after, uint64(limit))
	for offset := uint64(0); offset < count; offset++ {
		if ctx.Err() != nil {
			return QueryBatch{Cursor: initial, Queries: []QueryUpdate{}}
		}

		sequence := after + offset + 1
		entry := history.entries[(sequence-1)%capacity].Load()
		result.Cursor = sequence
		if entry == nil || entry.sequence != sequence {
			result.Dropped++
			continue
		}

		observation := entry.observation
		observation.Parameters = nil
		result.Queries = append(result.Queries, QueryUpdate{
			Sequence:    sequence,
			Observation: observation,
		})
	}

	return result
}
