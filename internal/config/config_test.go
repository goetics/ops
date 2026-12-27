package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const (
	ops = `[[backends]]
name = "build"
type = "ops_v1"
url = "https://example.com/ops"
`
	notify = `[notify]
url = "http://example.com/notify"
`
	webhook = `[[backends]]
name = "hook"
type = "webhook"
url = "https://example.com"
`
	forgejo = `[[backends]]
name = "forge"
type = "forgejo_dispatch"
url = "https://example.com"
token_env = "FORGE_TOKEN"
`
	corral = `[[backends]]
name = "queue"
type = "corral"
url = "https://example.com"
token_env = "BUILD_TOKEN"
`
	action = `[[backends.actions]]
id = "run"
description = "Run job"
`
	hookAction  = action + "path = \"/run\"\n"
	forgeAction = action + `owner = "team"
repo = "project"
workflow_id = "build.yml"
`
)

func getenv(key string) string {
	return map[string]string{
		"SERVER_TOKEN": "server-value",
		"NOTIFY_TOKEN": "notify-value",
		"NOTIFY_HMAC":  "hmac-value",
		"BUILD_TOKEN":  "build-value",
		"FORGE_TOKEN":  "forge-value",
	}[key]
}

func parse(t *testing.T, data string) (*config.Config, *config.ResolvedSecrets) {
	t.Helper()
	cfg, secrets, err := config.Parse([]byte(data), getenv)
	if err != nil || cfg == nil || secrets == nil {
		t.Fatalf("expected configuration and resolved secrets, got error %v", err)
	}
	return cfg, secrets
}

func invalid(t *testing.T, data string) {
	t.Helper()
	_, _, err := config.Parse([]byte(data), getenv)
	if !contract.IsCode(err, contract.ErrInvalidConfig) {
		t.Fatalf("expected invalid_config, got %v", err)
	}
}

func TestDefaults(t *testing.T) {
	cfg, secrets := parse(t, ops)
	if cfg.Server.Transport != "stdio" || cfg.Server.ShutdownTimeoutSec != 10 {
		t.Errorf("server defaults: %+v", cfg.Server)
	}
	n := cfg.Notify
	if n.MaxConcurrentWatches != 64 || n.MaxWatchDurationSec != 1800 || n.PollIntervalSec != 5 || n.MaxRetries != 2 {
		t.Errorf("notify defaults: %+v", n)
	}
	if len(cfg.Backends) != 1 || cfg.Backends[0].TimeoutSec != 15 || cfg.Backends[0].DiscoveryTTLSec != 300 {
		t.Errorf("backend defaults: %+v", cfg.Backends)
	}
	if len(secrets.Values()) != 0 {
		t.Error("unexpected secrets")
	}
}

func TestBackendDurations(t *testing.T) {
	b := config.BackendConfig{TimeoutSec: 7, DiscoveryTTLSec: 123}
	if b.Timeout() != 7*time.Second || b.DiscoveryTTL() != 123*time.Second {
		t.Error("backend durations must use seconds")
	}
}

func TestNumericBounds(t *testing.T) {
	for _, tc := range []struct {
		key, section string
		min, max     int
		read         func(*config.Config) int
	}{
		{"shutdown_timeout_sec", "[server]\n", 1, 120, func(c *config.Config) int { return c.Server.ShutdownTimeoutSec }},
		{"max_concurrent_watches", "[notify]\n", 1, 1024, func(c *config.Config) int { return c.Notify.MaxConcurrentWatches }},
		{"max_watch_duration_sec", "[notify]\n", 10, 86400, func(c *config.Config) int { return c.Notify.MaxWatchDurationSec }},
		{"poll_interval_sec", "[notify]\n", 1, 300, func(c *config.Config) int { return c.Notify.PollIntervalSec }},
		{"max_retries", "[notify]\n", 0, 5, func(c *config.Config) int { return c.Notify.MaxRetries }},
		{"timeout_sec", ops, 1, 120, func(c *config.Config) int { return c.Backends[0].TimeoutSec }},
		{"discovery_ttl_sec", ops, 1, 86400, func(c *config.Config) int { return c.Backends[0].DiscoveryTTLSec }},
	} {
		for _, value := range []int{tc.min - 1, tc.min, tc.max, tc.max + 1} {
			t.Run(fmt.Sprintf("%s/%d", tc.key, value), func(t *testing.T) {
				data := fmt.Sprintf("%s%s = %d\n", tc.section, tc.key, value)
				if tc.section != ops {
					data += ops
				}
				if value < tc.min || value > tc.max {
					invalid(t, data)
					return
				}
				cfg, _ := parse(t, data)
				if got := tc.read(cfg); got != value {
					t.Errorf("got %d, want %d", got, value)
				}
			})
		}
	}
}

func TestStrictTOML(t *testing.T) {
	for name, data := range map[string]string{
		"unknown root":  "extra = true\n" + ops,
		"unknown table": ops + "[extra]\nvalue = 1",
		"server token":  "[server]\nauth_token = 'inline'\n" + ops,
		"backend token": ops + "token = 'inline'",
		"notify secret": notify + "secret = 'inline'\n" + ops,
		"notify hmac":   notify + "hmac_secret = 'inline'\n" + ops,
		"action key":    webhook + hookAction + "extra = true",
		"malformed":     ops + "bad = [",
		"wrong type":    ops + "timeout_sec = '15'",
	} {
		t.Run(name, func(t *testing.T) { invalid(t, data) })
	}
}

func TestHTTPServer(t *testing.T) {
	const http = "[server]\ntransport = 'http'\n"
	cfg, _ := parse(t, http+ops)
	if cfg.Server.ListenAddr != "127.0.0.1:8080" || cfg.Server.Transport != "http" {
		t.Errorf("HTTP defaults: %+v", cfg.Server)
	}
	invalid(t, "[server]\ntransport = 'unsupported'\n"+ops)
	for _, addr := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		t.Run(addr, func(t *testing.T) {
			data := http + fmt.Sprintf("listen_addr = %q\n", addr)
			cfg, _ := parse(t, data+ops)
			if cfg.Server.ListenAddr != addr {
				t.Errorf("got address %q", cfg.Server.ListenAddr)
			}
			invalid(t, data+"auth_token_env = 'MISSING'\n"+ops)
		})
	}
	for _, addr := range []string{"0.0.0.0:8080", ":8080", "100.64.0.1:8080", "[::]:8080"} {
		t.Run(addr, func(t *testing.T) {
			data := http + fmt.Sprintf("listen_addr = %q\n", addr)
			invalid(t, data+ops)
			invalid(t, data+"allow_unauthenticated = false\n"+ops)
			allow := data + "allow_unauthenticated = true\n"
			parse(t, allow+ops)
			invalid(t, allow+"auth_token_env = 'MISSING'\n"+ops)
			_, secrets := parse(t, data+"auth_token_env = 'SERVER_TOKEN'\n"+ops)
			if secrets.ServerAuthToken != getenv("SERVER_TOKEN") {
				t.Error("missing server token")
			}
		})
	}
}

func TestBackendIdentity(t *testing.T) {
	for _, name := range []string{"", "-bad", "bad/name", "bad..name", strings.Repeat("a", 129)} {
		invalid(t, strings.Replace(ops, "build", name, 1))
	}
	parse(t, strings.Replace(ops, "build", "Build.1:job_2-x", 1))
	invalid(t, ops+strings.Replace(ops, "ops_v1", "surgat", 1))
	invalid(t, strings.Replace(ops, "ops_v1", "unknown", 1))
}

func TestURLs(t *testing.T) {
	for _, url := range []string{"ftp://example.com", "/relative", "https:///path", "http://:8080", "https://example.com/%zz"} {
		t.Run(url, func(t *testing.T) {
			invalid(t, strings.Replace(ops, "https://example.com/ops", url, 1))
			invalid(t, strings.Replace(notify, "http://example.com/notify", url, 1)+ops)
		})
	}
	for _, url := range []string{"https://user@example.com", "http://user:pass@example.com"} {
		invalid(t, strings.Replace(ops, "https://example.com/ops", url, 1))
	}
	parse(t, strings.Replace(notify, "http:", "https:", 1)+strings.Replace(ops, "https:", "http:", 1))
}

func TestCorralConfig(t *testing.T) {
	cfg, secrets := parse(t, notify+corral+"notify_on_complete = true\n"+action+`kind = " build "
needs = ["source"]
priority = 0
args = { branch = "main" }
[[backends.actions.then]]
kind = "test"
priority = 9
needs = ["build"]
args = { suite = "unit" }
[[backends.actions.then]]
kind = "publish"
key = "release"
`)
	b := cfg.Backends[0]
	if b.Type != config.BackendCorral || !b.NotifyOnComplete {
		t.Fatal("corral notifications not enabled")
	}
	if secrets.BackendTokens[b.Name] != "build-value" || !slices.Contains(secrets.Values(), "build-value") {
		t.Fatal("corral token missing from resolved secrets")
	}
	a := b.Actions[0]
	if a.Kind != "build" || a.Key != "build" || !slices.Equal(a.Needs, []string{"source"}) ||
		a.Priority == nil || *a.Priority != 0 || a.Args["branch"] != "main" {
		t.Fatalf("unexpected root job %+v", a)
	}
	if len(a.Then) != 2 || a.Then[1].Key != "release" {
		t.Fatalf("unexpected chain %+v", a.Then)
	}
	next := a.Then[0]
	if next.Kind != "test" || next.Key != "test" || !slices.Equal(next.Needs, []string{"build"}) ||
		next.Priority == nil || *next.Priority != 9 || next.Args["suite"] != "unit" {
		t.Fatalf("unexpected follow-up %+v", next)
	}
}

func TestInvalidCorralConfig(t *testing.T) {
	const root = action + "kind = \"build\"\n"
	const then = "[[backends.actions.then]]\n"
	for name, data := range map[string]string{
		"missing token_env":     strings.Replace(corral, "token_env = \"BUILD_TOKEN\"\n", "", 1) + root,
		"unresolved token":      strings.Replace(corral, "BUILD_TOKEN", "MISSING", 1) + root,
		"empty actions":         corral,
		"empty kind":            corral + action + "kind = \"  \"\n",
		"negative priority":     corral + root + "priority = -1\n",
		"high priority":         corral + root + "priority = 10\n",
		"empty then.kind":       corral + root + then + "kind = \"\"\n",
		"invalid then.priority": corral + root + then + "kind = \"test\"\npriority = 10\n",
		"duplicate action":      corral + root + root,
		"missing notify.url":    corral + "notify_on_complete = true\n" + root,
	} {
		t.Run(name, func(t *testing.T) { invalid(t, data) })
	}
}

func TestNotifyOnComplete(t *testing.T) {
	const enabled = "notify_on_complete = true\n"
	cfg, _ := parse(t, notify+ops+enabled)
	if !cfg.Backends[0].NotifyOnComplete {
		t.Error("notify_on_complete was lost")
	}
	invalid(t, ops+enabled)
	invalid(t, "[notify]\nurl = ''\n"+ops+enabled)
	for kind, data := range map[string]string{
		"surgat":           strings.Replace(ops, "ops_v1", "surgat", 1) + enabled,
		"webhook":          webhook + enabled + hookAction,
		"forgejo_dispatch": forgejo + enabled + forgeAction,
	} {
		t.Run(kind, func(t *testing.T) { invalid(t, notify+data) })
	}
}

func TestTokenRequirements(t *testing.T) {
	for kind, backend := range map[string]string{
		"ops_v1":  ops,
		"surgat":  strings.Replace(ops, "ops_v1", "surgat", 1),
		"webhook": webhook,
	} {
		t.Run(kind, func(t *testing.T) {
			var actions string
			if kind == "webhook" {
				actions = hookAction
			}
			parse(t, backend+actions)
			invalid(t, backend+"token_env = 'MISSING'\n"+actions)
			cfg, secrets := parse(t, backend+"token_env = 'BUILD_TOKEN'\n"+actions)
			if secrets.BackendTokens[cfg.Backends[0].Name] != getenv("BUILD_TOKEN") {
				t.Error("missing backend token")
			}
		})
	}
	invalid(t, strings.Replace(forgejo, "token_env = \"FORGE_TOKEN\"\n", "", 1)+forgeAction)
	invalid(t, strings.Replace(forgejo, "FORGE_TOKEN", "MISSING", 1)+forgeAction)
	for _, key := range []string{"token_env", "hmac_secret_env"} {
		invalid(t, notify+key+" = 'MISSING'\n"+ops)
	}
}

func TestStaticActions(t *testing.T) {
	for kind, tc := range map[string]struct{ backend, valid string }{
		"webhook":          {webhook, hookAction},
		"forgejo_dispatch": {forgejo, forgeAction},
	} {
		t.Run(kind, func(t *testing.T) {
			cfg, _ := parse(t, tc.backend+tc.valid)
			if actions := cfg.Backends[0].Actions; len(actions) != 1 || actions[0].ID != "run" {
				t.Errorf("unexpected actions: %+v", actions)
			}
			invalid(t, tc.backend)
			for _, value := range []string{"run", "Run job", "/run", "team", "project", "build.yml"} {
				quoted := fmt.Sprintf("%q", value)
				if strings.Contains(tc.valid, quoted) {
					invalid(t, tc.backend+strings.Replace(tc.valid, quoted, `""`, 1))
				}
			}
			invalid(t, tc.backend+strings.Replace(tc.valid, `"run"`, `"bad..id"`, 1))
		})
	}
	invalid(t, webhook+action)
	invalid(t, webhook+action+"path = '/%zz'\n")
}

func TestResolvedValues(t *testing.T) {
	secrets := config.ResolvedSecrets{
		ServerAuthToken: "server", NotifyToken: "notify", NotifyHMACSecret: "hmac",
		BackendTokens: map[string]string{"a": "first", "b": "second", "c": ""},
	}
	got := secrets.Values()
	slices.Sort(got)
	if !slices.Equal(got, []string{"first", "hmac", "notify", "second", "server"}) {
		t.Errorf("unexpected resolved values: %q", got)
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ops.toml")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[server]
transport = "http"
auth_token_env = "SERVER_TOKEN"
` + notify + `token_env = "NOTIFY_TOKEN"
hmac_secret_env = "NOTIFY_HMAC"
` + ops + "token_env = 'BUILD_TOKEN'\n" + forgejo + forgeAction)
	cfg, secrets, err := config.Load(path, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Backends) != 2 || secrets.ServerAuthToken != getenv("SERVER_TOKEN") ||
		secrets.NotifyToken != getenv("NOTIFY_TOKEN") || secrets.NotifyHMACSecret != getenv("NOTIFY_HMAC") ||
		secrets.BackendTokens["build"] != getenv("BUILD_TOKEN") || secrets.BackendTokens["forge"] != getenv("FORGE_TOKEN") {
		t.Error("incorrect configuration or resolved secrets")
	}
	write(ops + "token = 'inline'\n")
	if _, _, err := config.Load(path, getenv); !contract.IsCode(err, contract.ErrInvalidConfig) {
		t.Fatalf("expected invalid_config, got %v", err)
	}
}
