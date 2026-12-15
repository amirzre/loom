package core

import (
	"context"
	"slices"
	"time"
)

// QuerySummary combines process-lifetime counters with latency statistics from
// the bounded retained query history. Fields can advance independently while
// queries are being observed.
type QuerySummary struct {
	// Total counts every completed observation, including errors and cache hits.
	Total uint64

	// Slow, Anomalous, Failed and CacheHits count the corresponding observations
	// over the lifetime of the monitor.
	Slow, Anomalous, Failed, CacheHits uint64

	// Retained is the number of readable entries currently in the history ring.
	Retained int

	// BackendSamples counts retained successful, non-cached executions that
	// recorded a positive backend duration.
	BackendSamples int

	// BackendP50 and BackendP95 summarize BackendSamples rather than lifetime
	// history.
	BackendP50, BackendP95 time.Duration

	// QueueMean and ClientMean average their timing fields over retained entries.
	QueueMean, ClientMean time.Duration
}

// Summary reads the retained history without taking the writer lock or copying
// captured parameters. A canceled context returns lifetime counters only.
func (m *QueryMonitor) Summary(ctx context.Context) QuerySummary {
	summary := QuerySummary{
		Total:     m.history.newest.Load(),
		Slow:      m.slow.Load(),
		Anomalous: m.anomalous.Load(),
		Failed:    m.failed.Load(),
		CacheHits: m.cacheHits.Load(),
	}

	latency := make([]time.Duration, 0, len(m.history.entries))
	newest := m.history.newest.Load()
	count := min(uint64(len(m.history.entries)), newest)

	for offset := uint64(0); offset < count; offset++ {
		if ctx.Err() != nil {
			return QuerySummary{
				Total:     summary.Total,
				Slow:      summary.Slow,
				Anomalous: summary.Anomalous,
				Failed:    summary.Failed,
				CacheHits: summary.CacheHits,
			}
		}

		sequence := newest - offset
		entry := m.history.entries[(sequence-1)%uint64(len(m.history.entries))].Load()
		if entry == nil || entry.sequence != sequence {
			continue
		}

		observation := entry.observation
		summary.Retained++
		summary.QueueMean += (observation.QueueDuration - summary.QueueMean) / time.Duration(summary.Retained)
		summary.ClientMean += (observation.ClientDuration - summary.ClientMean) / time.Duration(summary.Retained)

		if !observation.CacheHit && !observation.Failed && observation.BackendDuration > 0 {
			latency = append(latency, observation.BackendDuration)
		}
	}

	slices.Sort(latency)
	summary.BackendSamples = len(latency)
	if len(latency) > 0 {
		summary.BackendP50 = latency[(len(latency)-1)/2]
		summary.BackendP95 = latency[(95*len(latency)+99)/100-1]
	}
	return summary
}
