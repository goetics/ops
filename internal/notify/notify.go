// Package notify implements the bounded async run watcher pool and HMAC-SHA256
// signed hermes-bridge outbound webhook notifier.
package notify

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const (
	EventRunSucceeded    = "run.succeeded"
	EventRunFailed       = "run.failed"
	EventRunCanceled     = "run.canceled"
	EventRunWatchTimeout = "run.watch_timeout"
)

// TimerClock provides injectable time and cancellable sleeps for deterministic tests.
type TimerClock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// RealClock implements TimerClock using the standard time package.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

func (RealClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// WebhookPayload is the canonical JSON body sent to hermes-bridge (zero secrets).
type WebhookPayload struct {
	Event       string            `json:"event"`
	Service     string            `json:"service"`
	ActionID    string            `json:"action_id"`
	RunID       string            `json:"run_id"`
	State       contract.RunState `json:"state"`
	Summary     string            `json:"summary"`
	ApproveURL  *string           `json:"approve_url"`
	RequestedBy string            `json:"requested_by"`
	Timestamp   string            `json:"timestamp"`
}

// SignPayload returns "sha256=<hex(HMAC-SHA256(secret, rawBody))>".
func SignPayload(secret string, rawBody []byte) string {
	panic("not implemented")
}

// WebhookClient delivers signed completion/failure webhooks to hermes-bridge.
type WebhookClient struct {
	url         string
	bearerToken string
	hmacSecret  string
	maxRetries  int
	httpClient  *http.Client
	clock       TimerClock
}

// NewWebhookClient constructs a WebhookClient (uses backend.NewHTTPClient(10s, nil)
// and RealClock{} when nil).
func NewWebhookClient(url, bearerToken, hmacSecret string, maxRetries int, httpClient *http.Client, clock TimerClock) *WebhookClient {
	panic("not implemented")
}

// Send delivers payload with bounded retries (5xx/transport retry with 200ms*(attempt+1)
// backoff; 4xx never retries; drains response body up to 16 KiB). Never panics.
func (c *WebhookClient) Send(ctx context.Context, payload WebhookPayload) bool {
	panic("not implemented")
}

// Watcher polls async non-terminal runs on opt-in backends and notifies hermes-bridge.
type Watcher struct {
	cfg    config.NotifyConfig
	client *WebhookClient
	clock  TimerClock
	logger *slog.Logger
}

// NewWatcher constructs a bounded Watcher pool.
func NewWatcher(cfg config.NotifyConfig, client *WebhookClient, clock TimerClock, logger *slog.Logger) *Watcher {
	panic("not implemented")
}

// Watch registers an async run for polling if not already active and below capacity.
// Returns (true, nil) if newly started, (false, nil) if already watched (deduplicated),
// or (false, *contract.OpsError{Code: contract.ErrWatcherCapacity}) when full/closed.
func (w *Watcher) Watch(b backend.Backend, actionID, runID, requestedBy string) (bool, error) {
	panic("not implemented")
}

// ActiveCount returns the number of currently active run watches.
func (w *Watcher) ActiveCount() int {
	panic("not implemented")
}

// Close cancels all active watchers and waits for all goroutines to exit (or ctx.Done()).
func (w *Watcher) Close(ctx context.Context) error {
	panic("not implemented")
}
