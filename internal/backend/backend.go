// Package backend defines the common Backend interface, deterministic Clock,
// strict HTTP helpers, and thread-safe singleflight Registry for ops backends.
package backend

import (
	"context"
	"fmt"
	"sync"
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
	backends map[string]Backend
	order    []string
	clock    Clock

	mu       sync.Mutex
	services map[string]*serviceState
	cache    map[string]*cachedManifest
	flights  map[string]*discoveryFlight
}

// serviceState summarizes the latest discovery outcome for one backend.
type serviceState struct {
	healthy          bool
	actionCount      int
	lastDiscoveredAt *time.Time
	lastError        string
}

// cachedManifest is a discovered manifest plus the instant it was fetched.
type cachedManifest struct {
	manifest       *contract.ActionManifest
	lastDiscovered time.Time
}

// discoveryFlight is a single in-flight Discover call shared by concurrent callers.
type discoveryFlight struct {
	done     chan struct{}
	manifest *contract.ActionManifest
	err      error
}

// NewRegistry constructs a Registry with the given backends and optional clock (RealClock if nil).
func NewRegistry(backends []Backend, clock Clock) *Registry {
	if clock == nil {
		clock = RealClock{}
	}
	r := &Registry{
		backends: make(map[string]Backend, len(backends)),
		order:    make([]string, 0, len(backends)),
		clock:    clock,
		services: make(map[string]*serviceState),
		cache:    make(map[string]*cachedManifest),
		flights:  make(map[string]*discoveryFlight),
	}
	for _, b := range backends {
		if b == nil {
			continue
		}
		name := b.Name()
		if _, dup := r.backends[name]; dup {
			continue
		}
		r.backends[name] = b
		r.order = append(r.order, name)
	}
	return r
}

// Warmup attempts initial discovery across all backends, isolating per-backend
// failures so healthy services remain available.
func (r *Registry) Warmup(ctx context.Context) {
	for _, name := range r.registeredNames() {
		if b := r.lookup(name); b != nil {
			_, _ = r.discoverService(ctx, name, b, true)
		}
	}
}

// Get returns the backend registered under service or *contract.OpsError{Code: ErrUnknownService}.
func (r *Registry) Get(service string) (Backend, error) {
	r.mu.Lock()
	b := r.backends[service]
	r.mu.Unlock()
	if b == nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrUnknownService,
			Service: service,
			Message: fmt.Sprintf("unknown service %q", service),
		}
	}
	return b, nil
}

// ListServices returns a snapshot of all registered backends in registration order.
func (r *Registry) ListServices() []ServiceInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ServiceInfo, 0, len(r.order))
	for _, name := range r.order {
		b := r.backends[name]
		st := r.services[name]
		info := ServiceInfo{
			Name:             b.Name(),
			Type:             b.Type(),
			Healthy:          false,
			NotifyOnComplete: b.NotifyOnComplete(),
		}
		if st != nil {
			info.Healthy = st.healthy
			info.ActionCount = st.actionCount
			info.LastError = st.lastError
			if st.lastDiscoveredAt != nil {
				copied := *st.lastDiscoveredAt
				info.LastDiscoveredAt = &copied
			}
		}
		out = append(out, info)
	}
	return out
}

// ListActions returns cached (or refreshed) ActionManifests for one service (if service != "")
// or all services (if service == ""). Concurrent refreshes for the same service are deduplicated.
func (r *Registry) ListActions(ctx context.Context, service string, refresh bool) ([]contract.ActionManifest, error) {
	if service != "" {
		b, err := r.Get(service)
		if err != nil {
			return nil, err
		}
		manifest, err := r.discoverService(ctx, service, b, refresh)
		if err != nil {
			return nil, err
		}
		return []contract.ActionManifest{cloneManifest(manifest)}, nil
	}
	var out []contract.ActionManifest
	for _, name := range r.registeredNames() {
		b := r.lookup(name)
		if b == nil {
			continue
		}
		manifest, err := r.discoverService(ctx, name, b, refresh)
		if err != nil {
			// Isolate per-backend failures so healthy services still report their actions.
			continue
		}
		out = append(out, cloneManifest(manifest))
	}
	return out, nil
}

// registeredNames returns the registration order under lock.
func (r *Registry) registeredNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order...)
}

// lookup returns the backend registered under name, or nil.
func (r *Registry) lookup(name string) Backend {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.backends[name]
}

// discoverService returns the service manifest for one backend, reusing the TTL
// cache while it is valid, otherwise sharing a single in-flight Discover call
// with concurrent callers of the same service.
func (r *Registry) discoverService(ctx context.Context, name string, b Backend, refresh bool) (*contract.ActionManifest, error) {
	r.mu.Lock()
	entry := r.cache[name]
	if entry != nil && !refresh && r.clock.Now().Sub(entry.lastDiscovered) < b.DiscoveryTTL() {
		manifest := entry.manifest
		r.mu.Unlock()
		return manifest, nil
	}
	if r.flights == nil {
		r.flights = make(map[string]*discoveryFlight)
	}
	f := r.flights[name]
	joined := false
	if f == nil {
		f = &discoveryFlight{done: make(chan struct{})}
		r.flights[name] = f
	} else {
		joined = true
	}
	r.mu.Unlock()

	if joined {
		select {
		case <-f.done:
			manifest, err := f.manifest, f.err
			if err != nil {
				return nil, err
			}
			if manifest == nil {
				return nil, nilManifestError(name)
			}
			return manifest, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	// Run shared discovery with an independent context so one waiter canceling
	// does not abort other singleflight waiters.
	discCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	go func() {
		defer cancel()
		manifest, err := b.Discover(discCtx)
		if err == nil && manifest == nil {
			err = nilManifestError(name)
		}
		f.manifest = manifest
		f.err = err
		r.mu.Lock()
		r.recordLocked(name, manifest, err)
		delete(r.flights, name)
		r.mu.Unlock()
		close(f.done)
	}()

	select {
	case <-f.done:
		if f.err != nil {
			return nil, f.err
		}
		return f.manifest, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// nilManifestError reports a backend that discovered successfully without a manifest.
func nilManifestError(name string) error {
	return &contract.OpsError{
		Code:    contract.ErrInvalidBackendResponse,
		Message: fmt.Sprintf("backend %q returned nil manifest", name),
	}
}

// recordLocked persists a discovery outcome into health state and the TTL cache.
// The caller must hold r.mu.
func (r *Registry) recordLocked(name string, manifest *contract.ActionManifest, err error) {
	st := r.services[name]
	if st == nil {
		st = &serviceState{}
		r.services[name] = st
	}
	if err != nil {
		st.healthy = false
		st.lastError = err.Error()
		return
	}
	now := r.clock.Now()
	st.healthy = true
	st.lastError = ""
	st.actionCount = 0
	if manifest != nil {
		st.actionCount = len(manifest.Actions)
	}
	copied := now
	st.lastDiscoveredAt = &copied
	if manifest != nil {
		r.cache[name] = &cachedManifest{manifest: manifest, lastDiscovered: now}
	}
}

// cloneManifest deep-copies a manifest so callers cannot mutate cached state.
func cloneManifest(m *contract.ActionManifest) contract.ActionManifest {
	out := *m
	if m.Actions != nil {
		out.Actions = make([]contract.ActionSpec, len(m.Actions))
		copy(out.Actions, m.Actions)
		for i := range out.Actions {
			if len(out.Actions[i].ParamsSchema) > 0 {
				schema := make([]byte, len(out.Actions[i].ParamsSchema))
				copy(schema, out.Actions[i].ParamsSchema)
				out.Actions[i].ParamsSchema = schema
			}
		}
	}
	return out
}
