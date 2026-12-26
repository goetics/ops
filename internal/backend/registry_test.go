package backend

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

type registryClock struct{ now time.Time }

func (c *registryClock) Now() time.Time { return c.now }

type registryBackend struct {
	Backend
	name    string
	calls   atomic.Int32
	err     error
	release chan struct{}
}

func (b *registryBackend) Name() string                { return b.name }
func (b *registryBackend) Type() config.BackendType    { return config.BackendOpsV1 }
func (b *registryBackend) NotifyOnComplete() bool      { return true }
func (b *registryBackend) DiscoveryTTL() time.Duration { return time.Minute }

func (b *registryBackend) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	call := b.calls.Add(1)
	if b.release != nil {
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if b.err != nil {
		return nil, b.err
	}
	return &contract.ActionManifest{
		Service: b.name,
		Actions: []contract.ActionSpec{{ID: fmt.Sprintf("action-%d", call), Description: "Example action"}},
	}, nil
}

func TestRegistryWarmup(t *testing.T) {
	clock := &registryClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	backends := []Backend{
		&registryBackend{name: "zeta"},
		&registryBackend{name: "broken", err: contract.NewError(contract.ErrBackendError, "discovery failed")},
		&registryBackend{name: "alpha"},
	}
	r := NewRegistry(backends, clock)
	for _, b := range backends {
		got, err := r.Get(b.Name())
		if err != nil || got != b {
			t.Fatalf("Get(%q) = %v, %v", b.Name(), got, err)
		}
	}
	if _, err := r.Get("missing"); !contract.IsCode(err, contract.ErrUnknownService) {
		t.Errorf("Get unknown service: %v", err)
	}
	for _, refresh := range []bool{false, true} {
		if _, err := r.ListActions(t.Context(), "missing", refresh); !contract.IsCode(err, contract.ErrUnknownService) {
			t.Errorf("ListActions unknown service, refresh=%v: %v", refresh, err)
		}
	}

	r.Warmup(t.Context())
	services := r.ListServices()
	if len(services) != len(backends) {
		t.Fatalf("services: %+v", services)
	}
	for i, service := range services {
		b := backends[i].(*registryBackend)
		if b.calls.Load() != 1 || service.Name != b.name || service.Type != b.Type() || service.NotifyOnComplete != b.NotifyOnComplete() {
			t.Errorf("service %d: %+v, discovery calls=%d", i, service, b.calls.Load())
		}
		if b.err != nil {
			if service.Healthy || service.LastError == "" {
				t.Errorf("failed service: %+v", service)
			}
		} else if !service.Healthy || service.LastError != "" || service.ActionCount != 1 ||
			service.LastDiscoveredAt == nil || !service.LastDiscoveredAt.Equal(clock.now) {
			t.Errorf("healthy service: %+v", service)
		}
	}
	services[0].Name = "changed"
	if r.ListServices()[0].Name != "zeta" {
		t.Error("ListServices exposed mutable registry state")
	}
}

func TestRegistryDefaultClockAndAllActions(t *testing.T) {
	r := NewRegistry([]Backend{&registryBackend{name: "zeta"}, &registryBackend{name: "alpha"}}, nil)
	before := time.Now()
	r.Warmup(t.Context())
	after := time.Now()
	for _, s := range r.ListServices() {
		if s.LastDiscoveredAt == nil || s.LastDiscoveredAt.Before(before) || s.LastDiscoveredAt.After(after) {
			t.Errorf("unexpected discovery time for %s: %v", s.Name, s.LastDiscoveredAt)
		}
	}
	got, err := r.ListActions(t.Context(), "", false)
	if err != nil || len(got) != 2 || got[0].Service != "zeta" || got[1].Service != "alpha" {
		t.Fatalf("all actions: %+v, %v", got, err)
	}
}

func TestRegistryDiscoveryTTL(t *testing.T) {
	clock := &registryClock{now: time.Unix(1000, 0)}
	b := &registryBackend{name: "example"}
	r := NewRegistry([]Backend{b}, clock)
	r.Warmup(t.Context())
	for _, step := range []struct {
		advance time.Duration
		refresh bool
		want    int32
	}{
		{0, false, 1},
		{b.DiscoveryTTL() - time.Second, false, 1},
		{2 * time.Second, false, 2},
		{0, true, 3},
		{0, false, 3},
	} {
		clock.now = clock.now.Add(step.advance)
		got, err := r.ListActions(t.Context(), b.name, step.refresh)
		if err != nil || len(got) != 1 || got[0].Service != b.name || len(got[0].Actions) != 1 ||
			got[0].Actions[0].ID != fmt.Sprintf("action-%d", step.want) || b.calls.Load() != step.want {
			t.Fatalf("step %+v: got %+v, %v, calls=%d", step, got, err, b.calls.Load())
		}
	}
}

func TestRegistryConcurrentRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &registryBackend{name: "example", release: make(chan struct{})}
		r := NewRegistry([]Backend{b}, nil)
		const callers = 16
		done := make(chan struct{}, callers)
		for range callers {
			go func() {
				defer func() { done <- struct{}{} }()
				got, err := r.ListActions(t.Context(), b.name, true)
				if err != nil || len(got) != 1 || len(got[0].Actions) != 1 || got[0].Actions[0].ID != "action-1" {
					t.Errorf("refresh: %+v, %v", got, err)
				}
			}()
		}
		// Hold discovery until every caller has blocked or returned.
		synctest.Wait()
		close(b.release)
		for range callers {
			<-done
		}
		if calls := b.calls.Load(); calls != 1 {
			t.Errorf("Discover called %d times for %d concurrent refreshes", calls, callers)
		}
	})
}
