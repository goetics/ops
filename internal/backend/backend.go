// Package backend defines the common Backend interface, deterministic Clock,
// strict HTTP helpers, and thread-safe singleflight Registry for ops backends.
package backend

import (
	"context"
	"time"

	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

// Clock provides injectable time for deterministic cache TTL and polling tests.
type Clock interface {
	Now() time.Time
}

// RealClock delegates to time.Now().
type RealClock struct{}

// Now returns time.Now().UTC().
func (RealClock) Now() time.Time { return time.Now().UTC() }

// Backend is the uniform adapter interface implemented by ops_v1, surgat,
// webhook, and forgejo_dispatch backends.
type Backend interface {
	Name() string
	Type() config.BackendType
	NotifyOnComplete() bool
	DiscoveryTTL() time.Duration
	Discover(ctx context.Context) (*contract.ActionManifest, error)
	TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error)
	GetRun(ctx context.Context, runID string) (*contract.RunStatus, error)
	GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error)
}

// ServiceInfo summarizes a registered backend's health and cached discovery state.
type ServiceInfo struct {
	Name             string             `json:"name"`
	Type             config.BackendType `json:"type"`
	Healthy          bool               `json:"healthy"`
	NotifyOnComplete bool               `json:"notify_on_complete"`
	ActionCount      int                `json:"action_count"`
	LastDiscoveredAt *time.Time         `json:"last_discovered_at,omitempty"`
	LastError        string             `json:"last_error,omitempty"`
}

// Registry manages configured backends and a thread-safe, singleflight TTL action catalog.
type Registry struct {
	// Populated by Slice 03 implementation.
	backends map[string]Backend
	order    []string
	clock    Clock
}

// NewRegistry constructs a Registry with the given backends and optional clock (RealClock if nil).
func NewRegistry(backends []Backend, clock Clock) *Registry {
	panic("not implemented")
}

// Warmup attempts initial discovery across all backends, isolating per-backend
// failures so healthy services remain available.
func (r *Registry) Warmup(ctx context.Context) {
	panic("not implemented")
}

// Get returns the backend registered under service or *contract.OpsError{Code: ErrUnknownService}.
func (r *Registry) Get(service string) (Backend, error) {
	panic("not implemented")
}

// ListServices returns a snapshot of all registered backends in registration order.
func (r *Registry) ListServices() []ServiceInfo {
	panic("not implemented")
}

// ListActions returns cached (or refreshed) ActionManifests for one service (if service != "")
// or all services (if service == ""). Concurrent refreshes for the same service are deduplicated.
func (r *Registry) ListActions(ctx context.Context, service string, refresh bool) ([]contract.ActionManifest, error) {
	panic("not implemented")
}
