// Package redact provides secret-value, header, and URL credential scrubbing
// for structured slog handlers and error strings. Zero internal dependencies.
package redact

import "log/slog"

// Redacted is the canonical replacement token for scrubbed sensitive values.
const Redacted = "[REDACTED]"

// Scrubber redacts registered secrets, authorization headers, and URL credentials.
type Scrubber struct {
	secrets []string
}

// New constructs a Scrubber for the given secret values (empty values ignored).
func New(secrets ...string) *Scrubber {
	panic("not implemented")
}

// String returns in with all registered secrets, Bearer/token headers,
// URL userinfo, and sensitive query parameters replaced by Redacted.
func (s *Scrubber) String(in string) string {
	panic("not implemented")
}

// Error formats err and scrubs sensitive data (returns "" for nil).
func (s *Scrubber) Error(err error) string {
	panic("not implemented")
}

// WrapHandler wraps an slog.Handler so log messages and attributes are scrubbed
// before emission, and keys matching sensitive names are unconditionally redacted.
func (s *Scrubber) WrapHandler(h slog.Handler) slog.Handler {
	panic("not implemented")
}
