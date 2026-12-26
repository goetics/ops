package redact_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/goetics/ops/internal/redact"
)

func TestReviewRegressions(t *testing.T) {
	s := redact.New()

	t.Run("folded Authorization header continuation is redacted", func(t *testing.T) {
		in := "Authorization: Basic\r\n dXNlcjpzZWNyZXQ=\r\nX-Other: ok"
		got := s.String(in)
		if strings.Contains(got, "dXNlcjpzZWNyZXQ=") {
			t.Fatalf("folded continuation leaked: %q", got)
		}
		if !strings.Contains(got, "X-Other: ok") {
			t.Fatalf("non-sensitive header lost: %q", got)
		}
	})

	t.Run("percent-encoded query key is redacted", func(t *testing.T) {
		in := "https://svc.example.ts.net/api?%74oken=private123&ok=1"
		got := s.String(in)
		if strings.Contains(got, "private123") {
			t.Fatalf("percent-encoded query param leaked: %q", got)
		}
		if !strings.Contains(got, "ok=1") {
			t.Fatalf("non-sensitive query param lost: %q", got)
		}
	})

	t.Run("WithGroup sensitive name redacts child attrs", func(t *testing.T) {
		var buf bytes.Buffer
		h := s.WrapHandler(slog.NewJSONHandler(&buf, nil))
		logger := slog.New(h).WithGroup("password")
		logger.Info("auth", "value", "hunter2")
		out := buf.String()
		if strings.Contains(out, "hunter2") {
			t.Fatalf("WithGroup sensitive child leaked: %s", out)
		}
		if !strings.Contains(out, redact.Redacted) {
			t.Fatalf("expected redaction marker in %s", out)
		}
	})
}
