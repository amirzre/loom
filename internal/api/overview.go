package api

import (
	"context"

	"github.com/amirzre/loom/internal/core"
)

// poolDTO is the JSON shape for one pool snapshot together with its routing
// role and health state.
type poolDTO struct {
	core.PoolSnapshot
	Role core.Role `json:"role"`
	core.HealthSnapshot
}

// poolSnapshots returns one row per configured pool target. Direct mode has no
// pools and therefore returns an empty slice.
func poolSnapshots(cfg Config) []poolDTO {
	rows := []poolDTO{}

	if cfg.Router != nil {
		for _, target := range cfg.Router.Targets() {
			rows = append(rows, poolDTO{
				PoolSnapshot:   target.Pool.Snapshot(),
				Role:           target.Role,
				HealthSnapshot: cfg.Router.Health(target.Name),
			})
		}
	} else if cfg.Pool != nil {
		rows = append(rows, poolDTO{
			PoolSnapshot:   cfg.Pool.Snapshot(),
			Role:           core.Primary,
			HealthSnapshot: core.HealthSnapshot{Available: true},
		})
	}

	return rows
}

// overviewDTO is the aggregate payload returned by /api/v1/overview for the
// dashboard's Overview page.
type overviewDTO struct {
	Instance string `json:"instance_id"`
	Version  string `json:"version"`
	core.ServerSnapshot

	Pooling        bool      `json:"pooling_enabled"`
	Total          uint64    `json:"total_queries"`
	Slow           uint64    `json:"slow_queries"`
	Anomalous      uint64    `json:"anomalous_queries"`
	Failed         uint64    `json:"failed_queries"`
	CacheHits      uint64    `json:"cache_hits"`
	Retained       int       `json:"retained_queries"`
	BackendSamples int       `json:"backend_samples"`
	P50MS          float64   `json:"backend_p50_ms"`
	P95MS          float64   `json:"backend_p95_ms"`
	QueueMeanMS    float64   `json:"queue_mean_ms"`
	ClientMeanMS   float64   `json:"client_mean_ms"`
	Pools          []poolDTO `json:"pools"`
}

// overview combines lock-free server, monitor and pool snapshots into a single
// read used by the dashboard. It never includes SQL text or parameter values.
func overview(ctx context.Context, cfg Config, instance string) overviewDTO {
	state := core.ServerSnapshot{}
	if cfg.Server != nil {
		state = cfg.Server.Snapshot()
	}

	summary := core.QuerySummary{}
	if cfg.Monitor != nil {
		summary = cfg.Monitor.Summary(ctx)
	}

	return overviewDTO{
		Instance:       instance,
		Version:        cfg.Version,
		ServerSnapshot: state,
		Pooling:        cfg.Pool != nil || cfg.Router != nil,
		Total:          summary.Total,
		Slow:           summary.Slow,
		Anomalous:      summary.Anomalous,
		Failed:         summary.Failed,
		CacheHits:      summary.CacheHits,
		Retained:       summary.Retained,
		BackendSamples: summary.BackendSamples,
		P50MS:          milliseconds(summary.BackendP50),
		P95MS:          milliseconds(summary.BackendP95),
		QueueMeanMS:    milliseconds(summary.QueueMean),
		ClientMeanMS:   milliseconds(summary.ClientMean),
		Pools:          poolSnapshots(cfg),
	}
}
