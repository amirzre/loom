package api

import (
	"time"

	"github.com/amirzre/loom/internal/core"
)

// queryDTO is the JSON shape returned by the query history endpoints.
type queryDTO struct {
	// Sequence is set only on live stream frames for cursor deduplication.
	Sequence    string               `json:"sequence,omitempty"`
	CacheHit    bool                 `json:"cache_hit"`
	CacheMiss   bool                 `json:"cache_miss"`
	Timestamp   time.Time            `json:"timestamp"`
	Fingerprint core.Fingerprint     `json:"fingerprint"`
	DurationMS  float64              `json:"duration_ms"`
	QueueMS     float64              `json:"queue_ms"`
	BackendMS   float64              `json:"backend_ms"`
	ClientMS    float64              `json:"client_ms"`
	Rows        int64                `json:"rows"`
	SessionID   string               `json:"session_id"`
	Backend     string               `json:"backend"`
	BackendID   string               `json:"backend_id"`
	Failed      bool                 `json:"failed"`
	Slow        bool                 `json:"slow"`
	Anomalous   bool                 `json:"anomalous"`
	Samples     int                  `json:"baseline_samples"`
	P50MS       float64              `json:"baseline_p50_ms"`
	P95MS       float64              `json:"baseline_p95_ms"`
	Parameters  core.QueryParameters `json:"parameters,omitempty"`
}

// toQueryDTO converts a stored observation without exposing raw SQL or errors.
func toQueryDTO(observation core.QueryObservation) queryDTO {
	return queryDTO{
		CacheHit:    observation.CacheHit,
		CacheMiss:   observation.CacheMiss,
		Timestamp:   observation.Timestamp,
		Fingerprint: observation.Fingerprint,
		DurationMS:  milliseconds(observation.Duration),
		QueueMS:     milliseconds(observation.QueueDuration),
		BackendMS:   milliseconds(observation.BackendDuration),
		ClientMS:    milliseconds(observation.ClientDuration),
		Rows:        observation.RowCount,
		SessionID:   observation.SessionID,
		Backend:     observation.Backend,
		BackendID:   observation.BackendID,
		Failed:      observation.Failed,
		Slow:        observation.Slow,
		Anomalous:   observation.Anomalous,
		Samples:     observation.Samples,
		P50MS:       milliseconds(observation.P50),
		P95MS:       milliseconds(observation.P95),
		Parameters:  observation.Parameters,
	}
}

// milliseconds converts a duration for JSON output.
func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}
