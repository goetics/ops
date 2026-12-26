// Package config loads and validates ops TOML configuration and resolves
// secret environment variable references without allowing inline secrets.
package config

import "time"

// BackendType identifies the adapter implementation for a configured backend.
type BackendType string

const (
	BackendOpsV1           BackendType = "ops_v1"
	BackendSurgat          BackendType = "surgat"
	BackendWebhook         BackendType = "webhook"
	BackendForgejoDispatch BackendType = "forgejo_dispatch"
)

// Config is the validated root configuration for ops.
type Config struct {
	Server   ServerConfig    `toml:"server"`
	Notify   NotifyConfig    `toml:"notify"`
	Backends []BackendConfig `toml:"backends"`
}

// ServerConfig configures the MCP server transport and inbound auth boundary.
type ServerConfig struct {
	Transport            string `toml:"transport"`
	ListenAddr           string `toml:"listen_addr"`
	AuthTokenEnv         string `toml:"auth_token_env"`
	AllowUnauthenticated bool   `toml:"allow_unauthenticated"`
	ShutdownTimeoutSec   int    `toml:"shutdown_timeout_sec"`
}

// NotifyConfig configures the optional outbound hermes-bridge webhook notifier.
type NotifyConfig struct {
	URL                  string `toml:"url"`
	TokenEnv             string `toml:"token_env"`
	HMACSecretEnv        string `toml:"hmac_secret_env"`
	MaxConcurrentWatches int    `toml:"max_concurrent_watches"`
	MaxWatchDurationSec  int    `toml:"max_watch_duration_sec"`
	PollIntervalSec      int    `toml:"poll_interval_sec"`
	MaxRetries           int    `toml:"max_retries"`
}

// BackendConfig configures a single operational backend service.
type BackendConfig struct {
	Name             string               `toml:"name"`
	Type             BackendType          `toml:"type"`
	URL              string               `toml:"url"`
	TokenEnv         string               `toml:"token_env"`
	NotifyOnComplete bool                 `toml:"notify_on_complete"`
	TimeoutSec       int                  `toml:"timeout_sec"`
	DiscoveryTTLSec  int                  `toml:"discovery_ttl_sec"`
	Actions          []StaticActionConfig `toml:"actions"`
}

// StaticActionConfig declares an action for non-discoverable adapters
// (webhook and forgejo_dispatch).
type StaticActionConfig struct {
	ID            string            `toml:"id"`
	Description   string            `toml:"description"`
	Method        string            `toml:"method"`
	Path          string            `toml:"path"`
	ParamsSchema  string            `toml:"params_schema"`
	StaticHeaders map[string]string `toml:"static_headers"`
	Owner         string            `toml:"owner"`
	Repo          string            `toml:"repo"`
	WorkflowID    string            `toml:"workflow_id"`
	DefaultRef    string            `toml:"default_ref"`
}

// ResolvedSecrets holds secret values loaded exclusively from environment variables.
type ResolvedSecrets struct {
	ServerAuthToken  string
	NotifyToken      string
	NotifyHMACSecret string
	BackendTokens    map[string]string
}

// Values returns all non-empty resolved secret values (for redact.New).
func (r *ResolvedSecrets) Values() []string {
	panic("not implemented")
}

// Timeout returns the backend request timeout duration.
func (b *BackendConfig) Timeout() time.Duration {
	panic("not implemented")
}

// DiscoveryTTL returns the backend action-catalog cache TTL duration.
func (b *BackendConfig) DiscoveryTTL() time.Duration {
	panic("not implemented")
}

// Load reads, parses, and validates a TOML config file using getenv to resolve *_env secrets.
// If getenv is nil, os.Getenv is used.
func Load(path string, getenv func(string) string) (*Config, *ResolvedSecrets, error) {
	panic("not implemented")
}

// Parse decodes and validates raw TOML bytes using getenv to resolve *_env secrets.
// Rejects unknown/inline secret keys, invalid URLs, duplicate backend names,
// notify_on_complete=true on non-ops_v1 backends, missing token_env on forgejo_dispatch,
// and non-loopback HTTP bind without auth_token_env (unless allow_unauthenticated=true).
func Parse(data []byte, getenv func(string) string) (*Config, *ResolvedSecrets, error) {
	panic("not implemented")
}
