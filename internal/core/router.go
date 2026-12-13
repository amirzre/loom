package core

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sync/atomic"
)

// QueryClass is a conservative, adapter-supplied execution classification.
// Anything that cannot be proven read-only must stay [Unknown] so it reaches
// the primary.
type QueryClass uint8

const (
	// Unknown requires the primary because read safety was not established.
	Unknown QueryClass = iota
	// Read is a supported read-only statement safe for a replica.
	Read
	// Write is a known mutating statement and requires the primary.
	Write
)

// String returns the bounded metric label for the class.
func (c QueryClass) String() string {
	switch c {
	case Read:
		return "read"
	case Write:
		return "write"
	default:
		return "unknown"
	}
}

// Role describes a target's configured responsibility. It never changes at
// runtime: an unavailable primary is not replaced by a replica.
type Role string

const (
	// Primary receives writes, unknown work, and explicit transactions.
	Primary Role = "primary"
	// Replica may receive independently routed reads.
	Replica Role = "replica"
)

// ErrNoReplica is returned when replicas are configured but none is available
// and the policy is to reject rather than fall back to the primary.
var ErrNoReplica = errors.New("router: no healthy replica")

// Target identifies one named backend pool.
type Target struct {
	// Name is a bounded configured identity, never a client-supplied value.
	Name string
	// Role determines routing eligibility.
	Role Role
	// Pool owns this target's connections.
	Pool *Pool
}

// RouterConfig describes the fixed target set built at startup.
// RouterConfig defines a fixed startup target set and initial routing policy.
type RouterConfig struct {
	// Targets contains exactly one primary and at most sixteen total targets.
	Targets []Target
	// RejectUnavailable rejects reads if configured replicas are unavailable.
	RejectUnavailable bool
	// EventualReads allows eligible reads to use replicas after a potential write.
	EventualReads bool
}

// routeTarget pairs an immutable target with its published health snapshot.
type routeTarget struct {
	Target
	health atomic.Pointer[HealthSnapshot]
}

// routerPolicy is replaced as one value so readers never observe a mixed update.
type routerPolicy struct {
	rejectUnavailable bool
	eventualReads     bool
}

// Router selects target pools for independent requests. It owns no goroutines
// and performs no I/O; sessions still enforce their own leases. Targets are
// immutable while policy and health are published atomically.
type Router struct {
	targets []*routeTarget
	primary Target
	next    atomic.Uint64
	policy  atomic.Pointer[routerPolicy]
}

// validTargetName matches bounded lowercase names suitable for metric labels.
var validTargetName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ValidTargetName reports whether name is acceptable as a target identity.
func ValidTargetName(name string) bool {
	return validTargetName.MatchString(name)
}

// NewRouter validates and copies the target set. Every target starts
// available; a later health signal may mark replicas unavailable.
func NewRouter(cfg RouterConfig) (*Router, error) {
	if len(cfg.Targets) < 1 || len(cfg.Targets) > 16 {
		return nil, fmt.Errorf("router: require 1-16 targets")
	}

	r := &Router{}
	r.policy.Store(&routerPolicy{
		rejectUnavailable: cfg.RejectUnavailable,
		eventualReads:     cfg.EventualReads,
	})
	names := make(map[string]bool, len(cfg.Targets))
	pools := make(map[*Pool]bool, len(cfg.Targets))
	primaries := 0

	for _, target := range cfg.Targets {
		if !ValidTargetName(target.Name) || names[target.Name] {
			return nil, fmt.Errorf("router: invalid or duplicate target name")
		}
		if target.Pool == nil || pools[target.Pool] {
			return nil, fmt.Errorf("router: target %q needs a unique pool", target.Name)
		}
		if target.Role != Primary && target.Role != Replica {
			return nil, fmt.Errorf("router: target %q has an invalid role", target.Name)
		}

		names[target.Name] = true
		pools[target.Pool] = true

		entry := &routeTarget{Target: target}
		entry.health.Store(&HealthSnapshot{Available: true})
		r.targets = append(r.targets, entry)

		if target.Role == Primary {
			r.primary = target
			primaries++
		}
	}

	if primaries != 1 {
		return nil, fmt.Errorf("router: exactly one primary required")
	}
	return r, nil
}

// PrimaryTarget returns the startup primary. There is no health-based promotion.
func (r *Router) PrimaryTarget() Target { return r.primary }

// Targets returns an independent copy of the configured identities.
func (r *Router) Targets() []Target {
	result := make([]Target, len(r.targets))
	for i, target := range r.targets {
		result[i] = target.Target
	}
	return result
}

// SetAvailable publishes eligibility for a configured target while preserving
// any recorded probe timestamps. Unknown names are ignored.
func (r *Router) SetAvailable(name string, available bool) {
	for _, target := range r.targets {
		if target.Name == name {
			state := *target.health.Load()
			state.Available = available
			target.health.Store(&state)
			return
		}
	}
}

// Available reports the last published availability of a configured target.
// Unknown names report false.
func (r *Router) Available(name string) bool {
	for _, target := range r.targets {
		if target.Name == name {
			return target.health.Load().Available
		}
	}
	return false
}

// Health returns a copy of the last published probe snapshot. Unknown names
// return the zero snapshot.
func (r *Router) Health(name string) HealthSnapshot {
	for _, target := range r.targets {
		if target.Name == name {
			return *target.health.Load()
		}
	}
	return HealthSnapshot{}
}

// SetPolicy atomically replaces both routing policies. It is safe to call while
// sessions select targets; the next admission observes either the old pair or
// the new pair, never a mixture. Existing leases are unaffected.
func (r *Router) SetPolicy(rejectUnavailable, eventualReads bool) {
	r.policy.Store(&routerPolicy{
		rejectUnavailable: rejectUnavailable,
		eventualReads:     eventualReads,
	})
}

// Select round-robins healthy replicas for Read; every other class uses the
// primary. Pinning is applied by the owning session before calling Select.
func (r *Router) Select(ctx context.Context, class QueryClass) (Target, error) {
	return r.selectPolicy(ctx, class, r.policy.Load())
}

func (r *Router) selectPolicy(
	ctx context.Context,
	class QueryClass,
	policy *routerPolicy,
) (Target, error) {
	if err := ctx.Err(); err != nil {
		return Target{}, fmt.Errorf("router: select: %w", err)
	}
	if class != Read {
		return r.primary, nil
	}

	var available [16]Target
	count, replicas := 0, 0

	for _, target := range r.targets {
		if target.Role != Replica {
			continue
		}
		replicas++
		if target.health.Load().Available {
			available[count] = target.Target
			count++
		}
	}

	if count > 0 {
		index := (r.next.Add(1) - 1) % uint64(count)
		return available[index], nil
	}
	if replicas > 0 && policy.rejectUnavailable {
		return Target{}, ErrNoReplica
	}
	return r.primary, nil
}

// RejectsUnavailable reports the current no-replica admission policy.
func (r *Router) RejectsUnavailable() bool { return r.policy.Load().rejectUnavailable }

// EventualReads reports whether reads after a potential write may use replicas.
func (r *Router) EventualReads() bool { return r.policy.Load().eventualReads }

// RoutingDecision captures the target and policy of one admission. Its fields
// remain stable across reloads, including a pre-dispatch acquisition fallback.
type RoutingDecision struct {
	// Target is the selected immutable backend identity.
	Target Target
	// Sticky indicates that an earlier potential write forces the primary.
	Sticky bool
	// AllowFallback permits primary fallback if replica acquisition fails.
	AllowFallback bool
}

// Decide snapshots both policies once for consistent stickiness, selection and
// fallback. Existing leases remain the session's responsibility.
func (r *Router) Decide(ctx context.Context, class QueryClass, wrote bool) (RoutingDecision, error) {
	policy := r.policy.Load()
	decision := RoutingDecision{
		Sticky:        wrote && !policy.eventualReads,
		AllowFallback: !policy.rejectUnavailable,
	}
	if decision.Sticky {
		class = Unknown
	}

	target, err := r.selectPolicy(ctx, class, policy)
	decision.Target = target
	return decision, err
}
