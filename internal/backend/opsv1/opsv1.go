// Package opsv1 implements the native ops/v1 HTTP backend adapter.
package opsv1

import (
	"context"
	"net/http"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var _ backend.Backend = (*Client)(nil)

// Client speaks the native ops/v1 REST JSON contract.
type Client struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

// New constructs a native ops/v1 backend client.
func New(cfg config.BackendConfig, token string, client *http.Client) (*Client, error) {
	panic("not implemented")
}

func (c *Client) Name() string                { return c.cfg.Name }
func (c *Client) Type() config.BackendType    { return config.BackendOpsV1 }
func (c *Client) NotifyOnComplete() bool      { return c.cfg.NotifyOnComplete }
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
