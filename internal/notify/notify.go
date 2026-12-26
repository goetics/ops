// Package notify implements the bounded async run watcher pool and HMAC-SHA256
// signed hermes-bridge outbound webhook notifier.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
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
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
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
// and RealClock{} when nil). Negative maxRetries is clamped to zero.
func NewWebhookClient(url, bearerToken, hmacSecret string, maxRetries int, httpClient *http.Client, clock TimerClock) *WebhookClient {
	if httpClient == nil {
		httpClient = backend.NewHTTPClient(10*time.Second, nil)
	}
	if clock == nil {
		clock = RealClock{}
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	return &WebhookClient{
		url:         url,
		bearerToken: bearerToken,
		hmacSecret:  hmacSecret,
		maxRetries:  maxRetries,
		httpClient:  httpClient,
		clock:       clock,
	}
}

// Send delivers payload with bounded retries (5xx/transport retry with 200ms*(attempt+1)
// backoff; 4xx never retries; drains response body up to 16 KiB). Never panics.
func (c *WebhookClient) Send(ctx context.Context, payload WebhookPayload) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
	}()
	if c == nil || c.url == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	retries := c.maxRetries
	if retries < 0 {
		retries = 0
	}
	hc := c.httpClient
	if hc == nil {
		hc = http.DefaultClient
	}
	clock := c.clock
	if clock == nil {
		clock = RealClock{}
	}
	total := retries + 1
	for attempt := 0; attempt < total; attempt++ {
		if ctx.Err() != nil {
			return false
		}
		success, retryable := c.attempt(ctx, hc, rawBody, payload)
		if success {
			return true
		}
		if !retryable || attempt == total-1 || ctx.Err() != nil {
			return false
		}
		if err := clock.Sleep(ctx, time.Duration(attempt+1)*200*time.Millisecond); err != nil {
			return false
		}
	}
	return false
}

// attempt performs one POST attempt and reports success and whether the failure
// is retryable (5xx or transport error). The response body is drained up to
// 16 KiB and closed on every attempt before classifying the status code.
func (c *WebhookClient) attempt(ctx context.Context, hc *http.Client, rawBody []byte, payload WebhookPayload) (bool, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(rawBody))
	if err != nil {
		return false, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ops-Event", payload.Event)
	if c.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearerToken)
	}
	if c.hmacSecret != "" {
		req.Header.Set("X-Ops-Signature-256", SignPayload(c.hmacSecret, rawBody))
	}
	resp, err := hc.Do(req)
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
		_ = resp.Body.Close()
	}
	if err != nil {
		return false, true
	}
	if resp == nil {
		return false, false
	}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		return true, false
	case code >= 400 && code < 500:
		return false, false
	case code >= 500:
		return false, true
	default:
		return false, false
	}
}

// Watcher polls async non-terminal runs on opt-in backends and notifies hermes-bridge.
type Watcher struct {
	cfg    config.NotifyConfig
	client *WebhookClient
	clock  TimerClock
	logger *slog.Logger

	mu        sync.Mutex
	active    map[string]struct{}
	closed    bool
	wg        sync.WaitGroup
	rootCtx   context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	doneCh    chan struct{}
}

// NewWatcher constructs a bounded Watcher pool with sane defaults for zero
// config values (64 concurrent watches, 5s poll interval, 30m watch cap),
// RealClock{} and slog.Default() when nil.
func NewWatcher(cfg config.NotifyConfig, client *WebhookClient, clock TimerClock, logger *slog.Logger) *Watcher {
	if cfg.MaxConcurrentWatches <= 0 {
		cfg.MaxConcurrentWatches = 64
	}
	if cfg.PollIntervalSec <= 0 {
		cfg.PollIntervalSec = 5
	}
	if cfg.MaxWatchDurationSec <= 0 {
		cfg.MaxWatchDurationSec = 1800
	}
	if clock == nil {
		clock = RealClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	rootCtx, cancel := context.WithCancel(context.Background())
	return &Watcher{
		cfg:     cfg,
		client:  client,
		clock:   clock,
		logger:  logger,
		active:  make(map[string]struct{}),
		rootCtx: rootCtx,
		cancel:  cancel,
		doneCh:  make(chan struct{}),
	}
}

// Watch registers an async run for polling if not already active and below capacity.
// Returns (true, nil) if newly started, (false, nil) if already watched (deduplicated),
// or (false, *contract.OpsError{Code: contract.ErrWatcherCapacity}) when full/closed.
func (w *Watcher) Watch(b backend.Backend, actionID, runID, requestedBy string) (bool, error) {
	if b == nil || !b.NotifyOnComplete() {
		return false, nil
	}
	key := b.Name() + "\x00" + runID
	w.mu.Lock()
	if w.closed {
		err := &contract.OpsError{
			Code:    contract.ErrWatcherCapacity,
			Service: b.Name(),
			RunID:   runID,
			Message: "watcher is closed",
		}
		w.mu.Unlock()
		return false, err
	}
	if _, dup := w.active[key]; dup {
		w.mu.Unlock()
		return false, nil
	}
	if len(w.active) >= w.cfg.MaxConcurrentWatches {
		err := &contract.OpsError{
			Code:    contract.ErrWatcherCapacity,
			Service: b.Name(),
			RunID:   runID,
			Message: fmt.Sprintf("watcher capacity exceeded: %d active watches", len(w.active)),
		}
		w.mu.Unlock()
		return false, err
	}
	w.active[key] = struct{}{}
	w.wg.Add(1)
	w.mu.Unlock()
	go w.watchLoop(b, actionID, runID, requestedBy, key)
	return true, nil
}

// watchLoop polls one run until terminal, timed out, unsupported, or canceled.
func (w *Watcher) watchLoop(b backend.Backend, actionID, runID, requestedBy, key string) {
	defer func() {
		w.mu.Lock()
		delete(w.active, key)
		w.mu.Unlock()
		w.wg.Done()
	}()
	ctx := w.rootCtx
	start := w.clock.Now()
	maxDur := time.Duration(w.cfg.MaxWatchDurationSec) * time.Second
	basePoll := time.Duration(w.cfg.PollIntervalSec) * time.Second
	errBackoff := basePoll

	deliver := func(event string, state contract.RunState, summary string, approveURL *string) {
		payload := WebhookPayload{
			Event:       event,
			Service:     b.Name(),
			ActionID:    actionID,
			RunID:       runID,
			State:       state,
			Summary:     summary,
			RequestedBy: requestedBy,
			Timestamp:   w.clock.Now().UTC().Format(time.RFC3339),
		}
		if approveURL != nil {
			copied := *approveURL
			payload.ApproveURL = &copied
		}
		if w.client != nil {
			if !w.client.Send(ctx, payload) {
				w.logger.Warn("hermes-bridge webhook delivery failed",
					"event", event, "service", b.Name(), "run_id", runID)
			}
		}
	}

	for {
		st, err := b.GetRun(ctx, runID)
		if ctx.Err() != nil {
			return
		}
		elapsed := w.clock.Now().Sub(start)
		var delay time.Duration
		if err != nil {
			if contract.IsCode(err, contract.ErrPollingUnsupported) {
				w.logger.Warn("run polling unsupported, stopping watch",
					"service", b.Name(), "run_id", runID,
					"error", err.Error())
				return
			}
			if elapsed >= maxDur {
				state := contract.RunState("")
				if st != nil {
					state = st.State
				}
				summary := fmt.Sprintf("run %s on service %s did not finish within %s", runID, b.Name(), maxDur)
				deliver(EventRunWatchTimeout, state, summary, nil)
				return
			}
			errBackoff = min(errBackoff*2, 30*time.Second)
			delay = errBackoff
		} else {
			errBackoff = basePoll
			delay = basePoll
			if elapsed >= maxDur {
				state := contract.RunState("")
				if st != nil {
					state = st.State
				}
				summary := fmt.Sprintf("run %s on service %s did not reach a terminal state within %s", runID, b.Name(), maxDur)
				deliver(EventRunWatchTimeout, state, summary, nil)
				return
			}
			if st != nil && st.State.IsTerminal() {
				event := EventRunWatchTimeout
				switch st.State {
				case contract.StateSucceeded:
					event = EventRunSucceeded
				case contract.StateFailed:
					event = EventRunFailed
				case contract.StateCanceled:
					event = EventRunCanceled
				}
				deliver(event, st.State, st.Summary, st.ApproveURL)
				return
			}
		}
		if remaining := maxDur - elapsed; remaining > 0 && delay > remaining {
			delay = remaining
		}
		if err := w.clock.Sleep(ctx, delay); err != nil {
			return
		}
	}
}

// ActiveCount returns the number of currently active run watches.
func (w *Watcher) ActiveCount() int {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.active)
}

// Close cancels all active watchers and waits for all goroutines to exit (or ctx.Done()).
func (w *Watcher) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
	w.closeOnce.Do(func() {
		if w.doneCh == nil {
			return
		}
		go func() {
			w.wg.Wait()
			close(w.doneCh)
		}()
	})
	if w.doneCh == nil {
		return nil
	}
	select {
	case <-w.doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
