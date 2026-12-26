// Package webhook implements the generic HTTP webhook and forgejo_dispatch adapters.
package webhook

import (
	"context"
	"net/http"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var (
	_ backend.Backend = (*WebhookClient)(nil)
	_ backend.Backend = (*ForgejoClient)(nil)
)

// WebhookClient triggers statically configured HTTP webhook actions.
type WebhookClient struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

// NewWebhook constructs a generic HTTP webhook backend adapter.
func NewWebhook(cfg config.BackendConfig, token string, client *http.Client) (*WebhookClient, error) {
	panic("not implemented")
}

func (c *WebhookClient) Name() string                { return c.cfg.Name }
func (c *WebhookClient) Type() config.BackendType    { return config.BackendWebhook }
func (c *WebhookClient) NotifyOnComplete() bool      { return false }
func (c *WebhookClient) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

func (c *WebhookClient) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	panic("not implemented")
}

func (c *WebhookClient) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *WebhookClient) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *WebhookClient) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	panic("not implemented")
}

// ForgejoClient triggers statically configured Forgejo Actions workflow dispatches.
type ForgejoClient struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

// NewForgejoDispatch constructs a Forgejo Actions workflow dispatch adapter.
func NewForgejoDispatch(cfg config.BackendConfig, token string, client *http.Client) (*ForgejoClient, error) {
	panic("not implemented")
}

func (c *ForgejoClient) Name() string                { return c.cfg.Name }
func (c *ForgejoClient) Type() config.BackendType    { return config.BackendForgejoDispatch }
func (c *ForgejoClient) NotifyOnComplete() bool      { return false }
func (c *ForgejoClient) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

func (c *ForgejoClient) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	panic("not implemented")
}

func (c *ForgejoClient) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *ForgejoClient) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	panic("not implemented")
}

func (c *ForgejoClient) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	panic("not implemented")
}
