package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const webhookURL = "https://example.com/events"

func signature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return fmt.Sprintf("sha256=%x", mac.Sum(nil))
}

func TestSignPayload(t *testing.T) {
	for _, body := range [][]byte{nil, []byte(" { \"x\": 1 }\n"), {0, 255, 10}} {
		if got, want := SignPayload("key", body), signature("key", body); got != want {
			t.Errorf("SignPayload(%q) = %q, want %q", body, got, want)
		}
	}
}

type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	delays  []time.Duration
	blocked chan struct{}
	resumed chan struct{}
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("offset", 7200))}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if c.blocked != nil {
		close(c.blocked)
		<-ctx.Done()
		close(c.resumed)
		return ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(c.delays) >= 500 || d <= 0 {
		return errors.New("invalid or excessive sleeps")
	}
	c.delays = append(c.delays, d)
	c.now = c.now.Add(d)
	return nil
}

func (c *fakeClock) sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.delays)
}

type request struct {
	method, url string
	header      http.Header
	body        []byte
}

type transport struct {
	mu       sync.Mutex
	statuses []int
	requests []request
}

func (tr *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil {
		return nil, errors.New("missing body")
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	index := len(tr.requests)
	tr.requests = append(tr.requests, request{r.Method, r.URL.String(), r.Header.Clone(), body})
	if index >= len(tr.statuses) || tr.statuses[index] == 0 {
		return nil, errors.New("transport failure")
	}
	return &http.Response{StatusCode: tr.statuses[index], Body: io.NopCloser(strings.NewReader(""))}, nil
}

func (tr *transport) recorded() []request {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.requests)
}

func TestWebhookDefaults(t *testing.T) {
	client := NewWebhookClient("", "", "", 0, nil, nil)
	if client.httpClient == nil || client.httpClient.Timeout != 10*time.Second {
		t.Fatal("expected default HTTP client with 10s timeout")
	}
	if _, ok := client.clock.(RealClock); !ok {
		t.Errorf("default clock = %T, want RealClock", client.clock)
	}
}

func TestWebhookSend(t *testing.T) {
	payload := WebhookPayload{Event: "run.failed", RunID: "r1", Summary: "a < b & \"é\"\n"}
	for _, tc := range []struct {
		name, url, token, secret string
		retries                  int
		statuses                 []int
		success                  bool
		delays                   []time.Duration
	}{
		{"disabled", "", "token", "key", 2, nil, false, nil},
		{"anonymous", webhookURL, "", "", 2, []int{200}, true, nil},
		{"bearer", webhookURL, "token", "", 2, []int{202}, true, nil},
		{"signature", webhookURL, "", "key", 2, []int{299}, true, nil},
		{"recovery", webhookURL, "token", "key", 2, []int{503, 0, 204}, true, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}},
		{"exhausted", webhookURL, "token", "key", 2, []int{0, 500, 599}, false, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}},
		{"no retries", webhookURL, "", "", 0, []int{502}, false, nil},
		{"unauthorized", webhookURL, "token", "key", 2, []int{401}, false, nil},
		{"rate limited", webhookURL, "", "", 2, []int{429}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newClock()
			tr := &transport{statuses: tc.statuses}
			client := NewWebhookClient(tc.url, tc.token, tc.secret, tc.retries, &http.Client{Transport: tr}, clock)
			if got := client.Send(context.Background(), payload); got != tc.success {
				t.Errorf("Send = %v, want %v", got, tc.success)
			}
			if got := clock.sleeps(); !slices.Equal(got, tc.delays) {
				t.Errorf("sleeps = %v, want %v", got, tc.delays)
			}
			requests := tr.recorded()
			if len(requests) != len(tc.statuses) {
				t.Errorf("attempts = %d, want %d", len(requests), len(tc.statuses))
			}
			for i, r := range requests {
				if r.method != "POST" || r.url != tc.url {
					t.Errorf("attempt %d: %s %s", i+1, r.method, r.url)
				}
				var got WebhookPayload
				if err := json.Unmarshal(r.body, &got); err != nil || !reflect.DeepEqual(got, payload) {
					t.Errorf("attempt %d: payload = %+v, error = %v", i+1, got, err)
				}
				want := make(http.Header)
				want.Set("Content-Type", "application/json")
				want.Set("X-Ops-Event", payload.Event)
				if tc.token != "" {
					want.Set("Authorization", "Bearer "+tc.token)
				}
				if tc.secret != "" {
					want.Set("X-Ops-Signature-256", signature(tc.secret, r.body))
				}
				for _, name := range []string{"Content-Type", "X-Ops-Event", "Authorization", "X-Ops-Signature-256"} {
					_, present := r.header[http.CanonicalHeaderKey(name)]
					if !slices.Equal(r.header.Values(name), want.Values(name)) || (want.Get(name) == "" && present) {
						t.Errorf("attempt %d: incorrect %s", i+1, name)
					}
				}
			}
		})
	}
}

type pollBackend struct {
	backend.Backend
	name     string
	disabled bool
	poll     func(context.Context, string) (*contract.RunStatus, error)
}

func (b *pollBackend) Name() string           { return b.name }
func (b *pollBackend) NotifyOnComplete() bool { return !b.disabled }
func (b *pollBackend) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	return b.poll(ctx, runID)
}

func newTestWatcher(t *testing.T, cfg config.NotifyConfig) (*Watcher, *fakeClock, *transport) {
	t.Helper()
	clock := newClock()
	tr := &transport{statuses: []int{204}}
	client := NewWebhookClient(webhookURL, "", "", 0, &http.Client{Transport: tr}, clock)
	w := NewWatcher(cfg, client, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := w.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return w, clock, tr
}

func watch(t *testing.T, w *Watcher, b backend.Backend, runID string, want bool) {
	t.Helper()
	if got, err := w.Watch(b, "build", runID, "operator"); got != want || err != nil {
		t.Fatalf("Watch(%q) = (%v, %v), want (%v, nil)", runID, got, err, want)
	}
}

func requireCapacity(t *testing.T, w *Watcher, b backend.Backend) {
	t.Helper()
	started, err := w.Watch(b, "build", "extra", "operator")
	var opsErr *contract.OpsError
	if started || !errors.As(err, &opsErr) || opsErr.Code != contract.ErrWatcherCapacity {
		t.Fatalf("Watch at capacity = (%v, %v), want watcher capacity error", started, err)
	}
}

// Wall time bounds a broken implementation. Only the fake clock advances polling.
func awaitIdle(t *testing.T, w *Watcher) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for w.ActiveCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("watch did not finish")
		}
		runtime.Gosched()
	}
}

func TestWatcherOptOut(t *testing.T) {
	w, _, tr := newTestWatcher(t, config.NotifyConfig{})
	watch(t, w, nil, "r1", false)
	disabled := &pollBackend{name: "ci", disabled: true, poll: func(context.Context, string) (*contract.RunStatus, error) {
		t.Error("unexpected poll")
		return nil, contract.NewError(contract.ErrPollingUnsupported, "unsupported")
	}}
	watch(t, w, disabled, "r1", false)
	if w.ActiveCount() != 0 || len(tr.recorded()) != 0 {
		t.Fatal("opted-out watch started")
	}
}

func TestWatcherCloseDuringSleep(t *testing.T) {
	w, clock, tr := newTestWatcher(t, config.NotifyConfig{})
	clock.blocked = make(chan struct{})
	clock.resumed = make(chan struct{})
	b := &pollBackend{name: "ci", poll: func(context.Context, string) (*contract.RunStatus, error) {
		return &contract.RunStatus{RunID: "r1", State: contract.StateRunning}, nil
	}}
	watch(t, w, b, "r1", true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	select {
	case <-clock.blocked:
	case <-ctx.Done():
		t.Fatal("watch never entered Sleep")
	}
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-clock.resumed:
	default:
		t.Fatal("Close returned before Sleep exited")
	}
	if w.ActiveCount() != 0 || len(tr.recorded()) != 0 {
		t.Fatal("canceled watch remained active or sent a webhook")
	}
}

func TestWatcherCapacityAndClose(t *testing.T) {
	for _, limit := range []int{3, 0, -1} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			w, _, tr := newTestWatcher(t, config.NotifyConfig{MaxConcurrentWatches: limit})
			capacity := limit
			if capacity <= 0 {
				capacity = 64
			}
			var entered, exited atomic.Int32
			poll := func(ctx context.Context, _ string) (*contract.RunStatus, error) {
				entered.Add(1)
				defer exited.Add(1)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			first := &pollBackend{name: "ci", poll: poll}
			second := &pollBackend{name: "deploy", poll: poll}
			watch(t, w, first, "r1", true)
			watch(t, w, &pollBackend{name: "ci", poll: poll}, "r1", false)
			watch(t, w, second, "r1", true)
			for i := 2; i < capacity; i++ {
				watch(t, w, first, fmt.Sprint(i), true)
			}
			requireCapacity(t, w, first)
			if got := w.ActiveCount(); got != capacity {
				t.Fatalf("ActiveCount = %d, want %d", got, capacity)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for int(entered.Load()) < capacity {
				if ctx.Err() != nil {
					t.Fatal("polls did not start")
				}
				runtime.Gosched()
			}
			if err := w.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if int(exited.Load()) != capacity || w.ActiveCount() != 0 || len(tr.recorded()) != 0 {
				t.Fatal("Close did not drain all polls cleanly")
			}
			requireCapacity(t, w, first)
		})
	}
}

func delivered(t *testing.T, tr *transport, clock *fakeClock, event string) WebhookPayload {
	t.Helper()
	requests := tr.recorded()
	if len(requests) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(requests))
	}
	var payload WebhookPayload
	if err := json.Unmarshal(requests[0].body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Event != event || requests[0].header.Get("X-Ops-Event") != event ||
		payload.Timestamp != clock.Now().UTC().Format(time.RFC3339) ||
		payload.Service != "ci" || payload.ActionID != "build" || payload.RunID != "r1" || payload.RequestedBy != "operator" {
		t.Errorf("unexpected delivery: %+v", payload)
	}
	return payload
}

func TestWatcherTerminal(t *testing.T) {
	for _, tc := range []struct {
		state contract.RunState
		event string
	}{
		{contract.StateSucceeded, "run.succeeded"},
		{contract.StateFailed, "run.failed"},
		{contract.StateCanceled, "run.canceled"},
	} {
		t.Run(tc.event, func(t *testing.T) {
			w, clock, tr := newTestWatcher(t, config.NotifyConfig{PollIntervalSec: 3})
			var calls atomic.Int32
			b := &pollBackend{name: "ci", poll: func(_ context.Context, id string) (*contract.RunStatus, error) {
				if id != "r1" {
					t.Errorf("GetRun ID = %q", id)
				}
				state := tc.state
				switch calls.Add(1) {
				case 1:
					state = contract.StateQueued
				case 2:
					state = contract.StateRunning
				}
				return &contract.RunStatus{RunID: id, ActionID: "build", State: state, Summary: "result"}, nil
			}}
			watch(t, w, b, "r1", true)
			awaitIdle(t, w)
			if got := clock.sleeps(); calls.Load() != 3 || !slices.Equal(got, []time.Duration{3 * time.Second, 3 * time.Second}) {
				t.Errorf("polls = %d, sleeps = %v", calls.Load(), got)
			}
			if p := delivered(t, tr, clock, tc.event); p.State != tc.state || p.Summary != "result" {
				t.Errorf("terminal status = %+v", p)
			}
		})
	}
}

func TestWatcherPollingUnsupported(t *testing.T) {
	w, clock, tr := newTestWatcher(t, config.NotifyConfig{})
	var calls atomic.Int32
	b := &pollBackend{name: "ci", poll: func(context.Context, string) (*contract.RunStatus, error) {
		calls.Add(1)
		return nil, contract.NewError(contract.ErrPollingUnsupported, "unsupported")
	}}
	watch(t, w, b, "r1", true)
	awaitIdle(t, w)
	if calls.Load() != 1 || len(clock.sleeps()) != 0 || len(tr.recorded()) != 0 {
		t.Fatal("unsupported polling must stop immediately")
	}
}

func TestWatcherTransientRecovery(t *testing.T) {
	w, clock, tr := newTestWatcher(t, config.NotifyConfig{PollIntervalSec: 5})
	var calls atomic.Int32
	b := &pollBackend{name: "ci", poll: func(context.Context, string) (*contract.RunStatus, error) {
		if calls.Add(1) <= 8 {
			return nil, &contract.OpsError{Code: contract.ErrBackendTimeout, Retryable: true}
		}
		return &contract.RunStatus{RunID: "r1", State: contract.StateSucceeded}, nil
	}}
	watch(t, w, b, "r1", true)
	awaitIdle(t, w)
	delays := clock.sleeps()
	if calls.Load() != 9 || len(delays) != 8 {
		t.Fatalf("polls = %d, sleeps = %v", calls.Load(), delays)
	}
	for i, d := range delays {
		if d > 30*time.Second || (i > 0 && d < delays[i-1]) {
			t.Errorf("invalid backoff: %v", delays)
		}
	}
	if delays[0] == delays[len(delays)-1] {
		t.Errorf("backoff did not increase: %v", delays)
	}
	delivered(t, tr, clock, "run.succeeded")
}

func TestWatcherTimeout(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cfg                config.NotifyConfig
		interval, duration time.Duration
		transient          bool
	}{
		{"default", config.NotifyConfig{}, 5 * time.Second, 1800 * time.Second, false},
		{"negative", config.NotifyConfig{PollIntervalSec: -1, MaxWatchDurationSec: -1}, 5 * time.Second, 1800 * time.Second, false},
		{"running", config.NotifyConfig{PollIntervalSec: 2, MaxWatchDurationSec: 10}, 2 * time.Second, 10 * time.Second, false},
		{"errors", config.NotifyConfig{PollIntervalSec: 2, MaxWatchDurationSec: 60}, 0, 60 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, clock, tr := newTestWatcher(t, tc.cfg)
			start := clock.Now()
			b := &pollBackend{name: "ci", poll: func(context.Context, string) (*contract.RunStatus, error) {
				if tc.transient {
					return nil, &contract.OpsError{Code: contract.ErrBackendUnreachable, Retryable: true}
				}
				return &contract.RunStatus{RunID: "r1", State: contract.StateRunning}, nil
			}}
			watch(t, w, b, "r1", true)
			awaitIdle(t, w)
			delivered(t, tr, clock, "run.watch_timeout")
			delays := clock.sleeps()
			if len(delays) < 2 {
				t.Fatalf("expected repeated polls, sleeps = %v", delays)
			}
			for _, d := range delays {
				if d > 30*time.Second || (!tc.transient && d != tc.interval) {
					t.Errorf("unexpected poll delay %v", d)
				}
			}
			if elapsed := clock.Now().Sub(start); elapsed < tc.duration || elapsed > tc.duration+delays[len(delays)-1] {
				t.Errorf("timeout after %v, want %v", elapsed, tc.duration)
			}
		})
	}
}
