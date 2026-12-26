// Package surgat implements the strictly read/queue-only surgat backend adapter.
// SECURITY INVARIANT: This package MUST NEVER call /approve, /cancel, or /api/webauthn/*.
package surgat

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var _ backend.Backend = (*Client)(nil)

// Client bridges ops/v1 to surgat's read/queue-only HTTP endpoints.
type Client struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
	mu     sync.RWMutex
	origin string
}

// New constructs a read/queue-only surgat backend adapter.
func New(cfg config.BackendConfig, token string, client *http.Client) (*Client, error) {
	panic("not implemented")
}

func (c *Client) Name() string                { return c.cfg.Name }
func (c *Client) Type() config.BackendType    { return config.BackendSurgat }
func (c *Client) NotifyOnComplete() bool      { return false }
func (c *Client) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

func (c *Client) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	panic("not implemented")
}

func (c *Client) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *Client) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *Client) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	panic("not implemented")
}
