package config_test

import (
	"testing"

	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

func TestReviewRegressions(t *testing.T) {
	t.Run("rejects credential-bearing static_headers", func(t *testing.T) {
		raw := `
[[backends]]
name = "hook"
type = "webhook"
url = "https://hook.example.ts.net"
[[backends.actions]]
id = "run"
description = "Run"
path = "/run"
[backends.actions.static_headers]
Authorization = "Bearer inline-secret"
`
		_, _, err := config.Parse([]byte(raw), func(string) string { return "" })
		if !contract.IsCode(err, contract.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for Authorization in static_headers, got %v", err)
		}
	})

	t.Run("case-insensitive TOML keys cannot bypass HTTP auth or range checks", func(t *testing.T) {
		raw := `
[server]
Transport = "http"
Listen_Addr = "0.0.0.0:8080"
`
		_, _, err := config.Parse([]byte(raw), func(string) string { return "" })
		if !contract.IsCode(err, contract.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for non-loopback HTTP with capitalized Transport, got %v", err)
		}

		rawTimeout := `
[[backends]]
name = "svc"
type = "ops_v1"
url = "https://svc.example.ts.net"
Timeout_Sec = 999
`
		_, _, err = config.Parse([]byte(rawTimeout), func(string) string { return "" })
		if !contract.IsCode(err, contract.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for out-of-range Timeout_Sec, got %v", err)
		}
	})

	t.Run("resolves env var once to prevent TOCTOU empty secret", func(t *testing.T) {
		raw := `
[server]
transport = "http"
listen_addr = "0.0.0.0:8080"
auth_token_env = "OPS_AUTH"
`
		calls := 0
		_, sec, err := config.Parse([]byte(raw), func(name string) string {
			if name == "OPS_AUTH" {
				calls++
				if calls == 1 {
					return "stable-secret"
				}
				return ""
			}
			return ""
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sec.ServerAuthToken != "stable-secret" {
			t.Fatalf("expected single-read resolved token, got %q (calls=%d)", sec.ServerAuthToken, calls)
		}
	})
}
