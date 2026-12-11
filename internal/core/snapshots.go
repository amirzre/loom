package core

import "time"

// PoolSnapshot is an immutable point-in-time capacity observation. Established
// excludes closing sockets and dial reservations, which are reported separately.
type PoolSnapshot struct {
	// Name identifies the configured pool.
	Name string `json:"name"`

	// MaxSize is the configured capacity ceiling.
	MaxSize int `json:"max_size"`

	// Established counts live entries (idle, checking, and in-use).
	Established int `json:"established"`

	// Idle counts available entries.
	Idle int `json:"idle"`

	// InUse counts leased entries.
	InUse int `json:"in_use"`

	// Checking counts entries undergoing health checks.
	Checking int `json:"checking"`

	// Closing counts sockets whose close has not completed.
	Closing int `json:"closing"`

	// Reservations counts pending dials consuming capacity.
	Reservations int `json:"reservations"`

	// Waiters counts queued acquisitions.
	Waiters int `json:"waiters"`

	// Closed indicates that shutdown has started.
	Closed bool `json:"closed"`
}

// Snapshot reads published pool state without acquiring the state mutex.
func (p *Pool) Snapshot() PoolSnapshot {
	value := p.snapshot.Load()
	if value == nil {
		return PoolSnapshot{}
	}
	return *value
}

// ServerSnapshot reports lifecycle information without acquiring proxy locks.
type ServerSnapshot struct {
	// Running indicates that the accept loop is active.
	Running bool `json:"running"`

	// ActiveClients includes accepted clients until handler cleanup finishes.
	ActiveClients int64 `json:"active_clients"`

	// UptimeSeconds is monotonic elapsed time since construction.
	UptimeSeconds float64 `json:"uptime_seconds"`
}

// Snapshot reads atomic lifecycle counters. Fields can advance independently.
func (s *Server) Snapshot() ServerSnapshot {
	return ServerSnapshot{
		Running:       s.running.Load(),
		ActiveClients: s.active.Load(),
		UptimeSeconds: time.Since(s.started).Seconds(),
	}
}
