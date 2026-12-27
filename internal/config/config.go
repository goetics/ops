// Package config loads and validates ops TOML configuration and resolves
// secret environment variable references without allowing inline secrets.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/goetics/ops/internal/contract"
)

// BackendType identifies the adapter implementation for a configured backend.
type BackendType string

const (
	BackendOpsV1           BackendType = "ops_v1"
	BackendCorral          BackendType = "corral"
	BackendSurgat          BackendType = "surgat"
	BackendWebhook         BackendType = "webhook"
	BackendForgejoDispatch BackendType = "forgejo_dispatch"
)

const (
	defaultTransport            = "stdio"
	defaultListenAddr           = "127.0.0.1:8080"
	defaultShutdownTimeoutSec   = 10
	defaultMaxConcurrentWatches = 64
	defaultMaxWatchDurationSec  = 1800
	defaultPollIntervalSec      = 5
	defaultMaxRetries           = 2
	defaultBackendTimeoutSec    = 15
	defaultDiscoveryTTLSec      = 300
	defaultActionMethod         = "POST"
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

// CorralJobSpec describes a follow-up job in a corral action.
type CorralJobSpec struct {
	Kind     string         `toml:"kind"`
	Key      string         `toml:"key"`
	Needs    []string       `toml:"needs"`
	Priority *int           `toml:"priority"`
	Args     map[string]any `toml:"args"`
}

// StaticActionConfig declares an action for statically configured adapters.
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
	Kind          string            `toml:"kind"`
	Key           string            `toml:"key"`
	Needs         []string          `toml:"needs"`
	Priority      *int              `toml:"priority"`
	Args          map[string]any    `toml:"args"`
	Then          []CorralJobSpec   `toml:"then"`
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
	var out []string
	if r == nil {
		return out
	}
	if r.ServerAuthToken != "" {
		out = append(out, r.ServerAuthToken)
	}
	if r.NotifyToken != "" {
		out = append(out, r.NotifyToken)
	}
	if r.NotifyHMACSecret != "" {
		out = append(out, r.NotifyHMACSecret)
	}
	for _, v := range r.BackendTokens {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Timeout returns the backend request timeout duration.
func (b *BackendConfig) Timeout() time.Duration {
	if b == nil {
		return 0
	}
	return time.Duration(b.TimeoutSec) * time.Second
}

// DiscoveryTTL returns the backend action-catalog cache TTL duration.
func (b *BackendConfig) DiscoveryTTL() time.Duration {
	if b == nil {
		return 0
	}
	return time.Duration(b.DiscoveryTTLSec) * time.Second
}

// invalidConfig builds the typed invalid-configuration error.
func invalidConfig(format string, args ...any) error {
	return &contract.OpsError{
		Code:    contract.ErrInvalidConfig,
		Message: fmt.Sprintf(format, args...),
	}
}

// env resolves name through getenv, falling back to os.Getenv for nil getenv.
func envFor(getenv func(string) string, name string) string {
	if getenv == nil {
		return os.Getenv(name)
	}
	return getenv(name)
}

// validURL reports whether s is an http/https URL with a non-empty host and no userinfo.
func validURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Hostname() == "" {
		return false
	}
	if u.User != nil {
		return false
	}
	return true
}

// validPath reports whether p is a parsable, clean URL path.
func validPath(p string) bool {
	if p == "" || strings.Contains(p, "..") {
		return false
	}
	u, err := url.Parse(p)
	if err != nil {
		return false
	}
	if strings.HasPrefix(p, "/") {
		return true
	}
	return u.Scheme == "" && u.Host == ""
}

// isLoopbackHost reports whether the host part of listenAddr is loopback.
func isLoopbackHost(addr string) bool {
	host := addr
	if strings.HasPrefix(host, "[") {
		end := strings.Index(host, "]")
		if end < 0 {
			return false
		}
		host = host[1:end]
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// inRange reports whether value lies within [min, max].
func inRange(value, min, max int) bool {
	return value >= min && value <= max
}

// definedKeys returns a generic view of the document for presence checks,
// propagating decode errors rather than silently defaulting fields.
func definedKeys(data []byte) (map[string]any, error) {
	var g map[string]any
	if _, err := toml.Decode(string(data), &g); err != nil {
		return nil, invalidConfig("invalid TOML: %v", err)
	}
	return g, nil
}

// mapLookupCI looks up key in m case-insensitively to match BurntSushi/toml's
// case-insensitive struct field matching.
func mapLookupCI(m map[string]any, key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

// tableKey reports whether key is present inside table of the generic view.
func tableKey(g map[string]any, table, key string) bool {
	raw, ok := mapLookupCI(g, table)
	if !ok {
		return false
	}
	t, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	_, present := mapLookupCI(t, key)
	return present
}

// backendElement returns the generic map for backends element i.
func backendElement(g map[string]any, i int) map[string]any {
	rawVal, ok := mapLookupCI(g, "backends")
	if !ok {
		return nil
	}
	switch raw := rawVal.(type) {
	case []map[string]any:
		if i >= len(raw) {
			return nil
		}
		return raw[i]
	case []any:
		if i >= len(raw) {
			return nil
		}
		e, ok := raw[i].(map[string]any)
		if !ok {
			return nil
		}
		return e
	}
	return nil
}

// elementKey reports whether key is present in the generic backends element map.
func elementKey(e map[string]any, key string) bool {
	_, present := mapLookupCI(e, key)
	return present
}

// resolveEnvOnce resolves name once via getenv and rejects empty values when name != "".
func resolveEnvOnce(getenv func(string) string, name, what string) (string, error) {
	if name == "" {
		return "", nil
	}
	v := envFor(getenv, name)
	if v == "" {
		return "", invalidConfig("%s environment variable %q is empty", what, name)
	}
	return v, nil
}

// isCredentialHeader reports whether an HTTP header name is credential-bearing
// and therefore forbidden in inline static_headers.
func isCredentialHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "cookie", "x-api-key", "api-key":
		return true
	}
	for _, sub := range []string{"token", "secret", "password", "auth", "key"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// validateIdentifier wraps contract identifier validation as an invalid-config error.
func validateIdentifier(kind, value string) error {
	if err := contract.ValidateIdentifier(kind, value); err != nil {
		return invalidConfig("%v", err)
	}
	return nil
}

// applyDefaults fills omitted numeric fields and validates their ranges.
func applyInt(dst *int, defined bool, def, min, max int, what string) error {
	if !defined {
		*dst = def
	}
	if !inRange(*dst, min, max) {
		return invalidConfig("%s %d outside [%d,%d]", what, *dst, min, max)
	}
	return nil
}

// validateStaticAction checks a statically declared action for its adapter kind.
func validateStaticAction(a *StaticActionConfig, kind BackendType) error {
	if err := validateIdentifier("action_id", a.ID); err != nil {
		return err
	}
	if a.Description == "" {
		return invalidConfig("action %q: description must not be empty", a.ID)
	}
	for k := range a.StaticHeaders {
		if isCredentialHeader(k) {
			return invalidConfig("action %q: credential-bearing header %q is forbidden in static_headers; use token_env", a.ID, k)
		}
	}
	switch kind {
	case BackendCorral:
		if err := validateCorralJob(a.ID, &a.Kind, &a.Key, a.Priority); err != nil {
			return err
		}
		for i := range a.Then {
			job := &a.Then[i]
			if err := validateCorralJob(fmt.Sprintf("%s then[%d]", a.ID, i), &job.Kind, &job.Key, job.Priority); err != nil {
				return err
			}
		}
	case BackendWebhook:
		if a.Method == "" {
			a.Method = defaultActionMethod
		}
		if a.Path == "" || !validPath(a.Path) {
			return invalidConfig("action %q: invalid path %q", a.ID, a.Path)
		}
	case BackendForgejoDispatch:
		if a.Owner == "" || a.Repo == "" || a.WorkflowID == "" {
			return invalidConfig("action %q: owner, repo, and workflow_id must not be empty", a.ID)
		}
	}
	return nil
}

func validateCorralJob(name string, kind, key *string, priority *int) error {
	*kind = strings.TrimSpace(*kind)
	if *kind == "" {
		return invalidConfig("action %q: kind must not be empty", name)
	}
	if *key == "" {
		*key = *kind
	}
	if priority != nil && (*priority < 0 || *priority > 9) {
		return invalidConfig("action %q: priority must be between 0 and 9", name)
	}
	return nil
}

// Parse decodes and validates raw TOML bytes using getenv to resolve *_env secrets.
// Rejects unknown/inline secret keys, invalid URLs, duplicate backend names,
// notify_on_complete=true outside ops_v1 and corral, missing token_env on forgejo_dispatch or corral,
// and non-loopback HTTP bind without auth_token_env (unless allow_unauthenticated=true).
func Parse(data []byte, getenv func(string) string) (*Config, *ResolvedSecrets, error) {
	var cfg Config
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, nil, invalidConfig("invalid TOML: %v", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		var names []string
		for _, k := range undecoded {
			names = append(names, k.String())
		}
		return nil, nil, invalidConfig("unknown or inline configuration keys: %s", strings.Join(names, ", "))
	}
	g, err := definedKeys(data)
	if err != nil {
		return nil, nil, err
	}
	secrets := &ResolvedSecrets{BackendTokens: map[string]string{}}

	// Server transport and listen address.
	if !tableKey(g, "server", "transport") {
		cfg.Server.Transport = defaultTransport
	}
	if cfg.Server.Transport != "stdio" && cfg.Server.Transport != "http" {
		return nil, nil, invalidConfig("server transport %q not allowed (stdio, http)", cfg.Server.Transport)
	}
	if cfg.Server.Transport == "http" && cfg.Server.ListenAddr == "" {
		cfg.Server.ListenAddr = defaultListenAddr
	}
	if err := applyInt(&cfg.Server.ShutdownTimeoutSec, tableKey(g, "server", "shutdown_timeout_sec"),
		defaultShutdownTimeoutSec, 1, 120, "server.shutdown_timeout_sec"); err != nil {
		return nil, nil, err
	}

	// Notify defaults, ranges, URL, and secret env references (resolved once).
	if err := applyInt(&cfg.Notify.MaxConcurrentWatches, tableKey(g, "notify", "max_concurrent_watches"),
		defaultMaxConcurrentWatches, 1, 1024, "notify.max_concurrent_watches"); err != nil {
		return nil, nil, err
	}
	if err := applyInt(&cfg.Notify.MaxWatchDurationSec, tableKey(g, "notify", "max_watch_duration_sec"),
		defaultMaxWatchDurationSec, 10, 86400, "notify.max_watch_duration_sec"); err != nil {
		return nil, nil, err
	}
	if err := applyInt(&cfg.Notify.PollIntervalSec, tableKey(g, "notify", "poll_interval_sec"),
		defaultPollIntervalSec, 1, 300, "notify.poll_interval_sec"); err != nil {
		return nil, nil, err
	}
	if err := applyInt(&cfg.Notify.MaxRetries, tableKey(g, "notify", "max_retries"),
		defaultMaxRetries, 0, 5, "notify.max_retries"); err != nil {
		return nil, nil, err
	}
	if cfg.Notify.URL != "" && !validURL(cfg.Notify.URL) {
		return nil, nil, invalidConfig("notify.url %q is not a valid http(s) URL", cfg.Notify.URL)
	}
	if secrets.NotifyToken, err = resolveEnvOnce(getenv, cfg.Notify.TokenEnv, "notify.token_env"); err != nil {
		return nil, nil, err
	}
	if secrets.NotifyHMACSecret, err = resolveEnvOnce(getenv, cfg.Notify.HMACSecretEnv, "notify.hmac_secret_env"); err != nil {
		return nil, nil, err
	}

	// HTTP server auth boundary (resolved once).
	if cfg.Server.AuthTokenEnv != "" {
		if cfg.Server.Transport == "http" {
			if secrets.ServerAuthToken, err = resolveEnvOnce(getenv, cfg.Server.AuthTokenEnv, "server.auth_token_env"); err != nil {
				return nil, nil, err
			}
		} else {
			secrets.ServerAuthToken = envFor(getenv, cfg.Server.AuthTokenEnv)
		}
	}
	if cfg.Server.Transport == "http" && secrets.ServerAuthToken == "" && !cfg.Server.AllowUnauthenticated && !isLoopbackHost(cfg.Server.ListenAddr) {
		return nil, nil, invalidConfig("non-loopback listen_addr %q requires auth_token_env or allow_unauthenticated", cfg.Server.ListenAddr)
	}

	// Backends.
	seen := map[string]bool{}
	for i := range cfg.Backends {
		b := &cfg.Backends[i]
		e := backendElement(g, i)
		if err := validateIdentifier("service", b.Name); err != nil {
			return nil, nil, err
		}
		if seen[b.Name] {
			return nil, nil, invalidConfig("duplicate backend name %q", b.Name)
		}
		seen[b.Name] = true
		switch b.Type {
		case BackendOpsV1, BackendCorral, BackendSurgat, BackendWebhook, BackendForgejoDispatch:
		default:
			return nil, nil, invalidConfig("backend %q: unknown type %q", b.Name, string(b.Type))
		}
		if !validURL(b.URL) {
			return nil, nil, invalidConfig("backend %q: url %q is not a valid http(s) URL", b.Name, b.URL)
		}
		if err := applyInt(&b.TimeoutSec, elementKey(e, "timeout_sec"),
			defaultBackendTimeoutSec, 1, 120, fmt.Sprintf("backend %q timeout_sec", b.Name)); err != nil {
			return nil, nil, err
		}
		if err := applyInt(&b.DiscoveryTTLSec, elementKey(e, "discovery_ttl_sec"),
			defaultDiscoveryTTLSec, 1, 86400, fmt.Sprintf("backend %q discovery_ttl_sec", b.Name)); err != nil {
			return nil, nil, err
		}
		if b.NotifyOnComplete {
			if b.Type != BackendOpsV1 && b.Type != BackendCorral {
				return nil, nil, invalidConfig("backend %q: notify_on_complete is only allowed on ops_v1 and corral backends", b.Name)
			}
			if cfg.Notify.URL == "" {
				return nil, nil, invalidConfig("backend %q: notify_on_complete requires notify.url", b.Name)
			}
		}
		if (b.Type == BackendForgejoDispatch || b.Type == BackendCorral) && strings.TrimSpace(b.TokenEnv) == "" {
			return nil, nil, invalidConfig("backend %q: token_env is required on %s", b.Name, b.Type)
		}
		if b.TokenEnv != "" {
			tok, err := resolveEnvOnce(getenv, b.TokenEnv, fmt.Sprintf("backend %q token_env", b.Name))
			if err != nil {
				return nil, nil, err
			}
			secrets.BackendTokens[b.Name] = tok
		}
		if b.Type == BackendWebhook || b.Type == BackendForgejoDispatch || b.Type == BackendCorral {
			if len(b.Actions) == 0 {
				return nil, nil, invalidConfig("backend %q: at least one action is required", b.Name)
			}
			actionIDs := make(map[string]bool, len(b.Actions))
			for j := range b.Actions {
				a := &b.Actions[j]
				if err := validateStaticAction(a, b.Type); err != nil {
					return nil, nil, err
				}
				if actionIDs[a.ID] {
					return nil, nil, invalidConfig("backend %q: duplicate action ID %q", b.Name, a.ID)
				}
				actionIDs[a.ID] = true
			}
		}
	}
	return &cfg, secrets, nil
}

// Load reads, parses, and validates a TOML config file using getenv to resolve *_env secrets.
// If getenv is nil, os.Getenv is used.
func Load(path string, getenv func(string) string) (*Config, *ResolvedSecrets, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, invalidConfig("read config: %v", err)
	}
	return Parse(data, getenv)
}
