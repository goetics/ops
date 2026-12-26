package redact_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/goetics/ops/internal/redact"
)

func TestRegisteredSecrets(t *testing.T) {
	s := redact.New("", " \t", "part", "part-full", "part")
	const input = "before  part-full / part / part-full\tafter"
	want := "before  [REDACTED] / [REDACTED] / [REDACTED]\tafter"
	if got := s.String(input); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPatternScrubbing(t *testing.T) {
	for _, tc := range []struct{ name, input, public string }{
		{"bearer", "send bEaReR private123 now", "now"},
		{"token", "send ToKeN private123 now", "now"},
		{"authorization", "aUtHoRiZaTiOn: Basic private123\nnext", "next"},
		{"userinfo", "https://alice:private123@example.com/path", "example.com/path"},
		{"http userinfo", "http://alice:private123@example.com/path", "example.com/path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range []*redact.Scrubber{nil, redact.New()} {
				got := s.String(tc.input)
				if strings.Contains(got, "private123") || strings.Contains(got, "alice") ||
					!strings.Contains(got, redact.Redacted) || !strings.Contains(got, tc.public) {
					t.Errorf("unexpected scrubbed text %q", got)
				}
			}
		})
	}
}

func TestSensitiveQueryParameters(t *testing.T) {
	var s *redact.Scrubber
	for _, key := range []string{"token", "secret", "key", "api_key", "password", "auth", "sig", "signature"} {
		t.Run(key, func(t *testing.T) {
			input := "https://example.com/path?" + key + "=private123&page=2&" + key + "=private456"
			got := s.String(input)
			if strings.Contains(got, "private") || strings.Count(got, redact.Redacted) != 2 ||
				!strings.Contains(got, "https://example.com/path") || !strings.Contains(got, "page=2") {
				t.Errorf("unexpected scrubbed URL %q", got)
			}
		})
	}
}

func TestPreservePublicText(t *testing.T) {
	const input = "public https://example.com/page?monkey=banana&mode=read #42"
	if got := redact.New().String(input); got != input {
		t.Fatalf("got %q, want %q", got, input)
	}
}

func TestError(t *testing.T) {
	s := redact.New("private123")
	for _, scrubber := range []*redact.Scrubber{s, nil} {
		if got := scrubber.Error(nil); got != "" {
			t.Errorf("nil error returned %q", got)
		}
	}
	if got := s.Error(errors.New("failed for private123")); got != "failed for "+redact.Redacted {
		t.Errorf("unexpected error text %q", got)
	}
	var nilScrubber *redact.Scrubber
	if got := nilScrubber.Error(errors.New("Bearer private123")); strings.Contains(got, "private123") || !strings.Contains(got, redact.Redacted) {
		t.Errorf("unexpected error text %q", got)
	}
}

func TestWrapHandler(t *testing.T) {
	var buf bytes.Buffer
	handler := redact.New("private123").WrapHandler(slog.NewJSONHandler(&buf, nil))
	logger := slog.New(handler).With("context", "for private123", "sessionToKeN", "unregistered").
		WithGroup("request").With("clientSECRET", "unregistered")
	logger.Info("start private123",
		slog.String("detail", "value private123"),
		slog.Any("err", errors.New("failed private123")),
		slog.Group("nested", slog.Group("fields",
			slog.String("public", "keep"),
			slog.String("url", "https://example.com/?sig=private456"),
			slog.Int("dbPasswordVersion", 42),
			slog.String("AuthorizationHeader", "unregistered"),
			slog.String("serviceAPI_KEY", "unregistered"),
			slog.Bool("useHmac", true),
		)),
	)
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	group := func(parent map[string]any, key string) map[string]any {
		value, ok := parent[key].(map[string]any)
		if !ok {
			t.Fatalf("missing group %q", key)
		}
		return value
	}
	check := func(attrs map[string]any, key, want string) {
		if got := attrs[key]; got != want {
			t.Errorf("%s = %v, want %q", key, got, want)
		}
	}
	check(record, "msg", "start "+redact.Redacted)
	check(record, "context", "for "+redact.Redacted)
	check(record, "sessionToKeN", redact.Redacted)
	request := group(record, "request")
	check(request, "clientSECRET", redact.Redacted)
	check(request, "detail", "value "+redact.Redacted)
	check(request, "err", "failed "+redact.Redacted)
	fields := group(group(request, "nested"), "fields")
	check(fields, "public", "keep")
	for _, key := range []string{"dbPasswordVersion", "AuthorizationHeader", "serviceAPI_KEY", "useHmac"} {
		check(fields, key, redact.Redacted)
	}
	if url, ok := fields["url"].(string); !ok || strings.Contains(url, "private456") || !strings.Contains(url, redact.Redacted) {
		t.Errorf("unexpected nested URL %q", url)
	}
}
