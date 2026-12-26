package redact

import (
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Redacted is the canonical replacement token for scrubbed sensitive values.
const Redacted = "[REDACTED]"

// sensitiveAttrWords are substrings (matched case-insensitively) that mark an
// attribute key as sensitive; such attributes are replaced unconditionally.
var sensitiveAttrWords = []string{"token", "secret", "password", "authorization", "api_key", "hmac"}

var (
	bearerRe        = regexp.MustCompile(`(?i)\b(bearer)(\s+)(\S+)`)
	tokenWordRe     = regexp.MustCompile(`(?i)\b(token)(\s+)(\S+)`)
	authorizationRe = regexp.MustCompile(`(?i)\b(authorization)\b(\s*:\s*)([^\n\r]*(?:\r?\n[ \t]+[^\n\r]*)*)`)
	userinfoRe      = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*://[^/\s?#]*`)
	queryParamRe    = regexp.MustCompile(`([?&])([^=&#\s]+)(=)([^&#\s]*)`)
)

var sensitiveQueryNames = map[string]bool{
	"token":     true,
	"secret":    true,
	"key":       true,
	"api_key":   true,
	"password":  true,
	"auth":      true,
	"sig":       true,
	"signature": true,
}

// Scrubber redacts registered secrets, authorization headers, and URL credentials.
type Scrubber struct {
	secrets []string
}

// New constructs a Scrubber for the given secret values (empty values ignored).
func New(secrets ...string) *Scrubber {
	seen := make(map[string]bool, len(secrets))
	var kept []string
	for _, sec := range secrets {
		if strings.TrimSpace(sec) == "" {
			continue
		}
		if seen[sec] {
			continue
		}
		seen[sec] = true
		kept = append(kept, sec)
	}
	sort.SliceStable(kept, func(i, j int) bool { return len(kept[i]) > len(kept[j]) })
	return &Scrubber{secrets: kept}
}

// registered returns the scrubber's secrets; nil receivers carry none.
func (s *Scrubber) registered() []string {
	if s == nil {
		return nil
	}
	return s.secrets
}

// scrubSecrets replaces every registered secret occurrence with Redacted in a
// single leftmost-longest pass so shorter substrings never mask longer ones.
func scrubSecrets(in string, secrets []string) string {
	if len(secrets) == 0 {
		return in
	}
	var b strings.Builder
	b.Grow(len(in))
	for i := 0; i < len(in); {
		bestLen := 0
		for _, sec := range secrets {
			if len(sec) > bestLen && strings.HasPrefix(in[i:], sec) {
				bestLen = len(sec)
			}
		}
		if bestLen > 0 {
			b.WriteString(Redacted)
			i += bestLen
			continue
		}
		b.WriteByte(in[i])
		i++
	}
	return b.String()
}

// redactUserinfo replaces user:pass@ (or user@) inside http(s) authorities.
func redactUserinfo(in string) string {
	return userinfoRe.ReplaceAllStringFunc(in, func(m string) string {
		at := strings.LastIndex(m, "@")
		if at < 0 {
			return m
		}
		after := strings.Index(m, "://")
		if after < 0 {
			return m
		}
		schemeEnd := after + len("://")
		if at <= schemeEnd {
			return m
		}
		return m[:schemeEnd] + Redacted + "@" + m[at+1:]
	})
}

// redactQueryParams replaces values of sensitive query parameters, including
// percent-encoded parameter names (e.g. ?%74oken=...).
func redactQueryParams(in string) string {
	return queryParamRe.ReplaceAllStringFunc(in, func(m string) string {
		sub := queryParamRe.FindStringSubmatch(m)
		if len(sub) != 5 || sub[4] == "" {
			return m
		}
		decodedKey, err := url.QueryUnescape(sub[2])
		if err != nil {
			decodedKey = sub[2]
		}
		if !sensitiveQueryNames[strings.ToLower(decodedKey)] {
			return m
		}
		return sub[1] + sub[2] + sub[3] + Redacted
	})
}

// String returns in with all registered secrets, Bearer/token headers,
// URL userinfo, and sensitive query parameters replaced by Redacted.
func (s *Scrubber) String(in string) string {
	out := scrubSecrets(in, s.registered())
	out = bearerRe.ReplaceAllString(out, "${1}${2}"+Redacted)
	out = tokenWordRe.ReplaceAllString(out, "${1}${2}"+Redacted)
	out = authorizationRe.ReplaceAllString(out, "${1}${2}"+Redacted)
	out = redactUserinfo(out)
	out = redactQueryParams(out)
	return out
}

// Error formats err and scrubs sensitive data (returns "" for nil).
func (s *Scrubber) Error(err error) string {
	if err == nil {
		return ""
	}
	return s.String(err.Error())
}

// sensitiveKey reports whether an attribute key is sensitive by word match.
func sensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, word := range sensitiveAttrWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// scrubAttrs returns attrs with sensitive values scrubbed.
func (s *Scrubber) scrubAttrs(attrs []slog.Attr) []slog.Attr {
	if len(attrs) == 0 {
		return attrs
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		out = append(out, s.scrubAttr(a))
	}
	return out
}

func (s *Scrubber) scrubAttr(a slog.Attr) slog.Attr {
	if sensitiveKey(a.Key) {
		return slog.Attr{Key: a.Key, Value: slog.StringValue(Redacted)}
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.Attr{Key: a.Key, Value: slog.StringValue(s.String(v.String()))}
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return slog.Attr{Key: a.Key, Value: slog.StringValue(s.Error(err))}
		}
	case slog.KindGroup:
		inner := v.Group()
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(s.scrubAttrs(inner)...)}
	}
	return a
}

// scrubHandler wraps an slog.Handler so records are scrubbed before emission.
type scrubHandler struct {
	next           slog.Handler
	s              *Scrubber
	sensitiveGroup bool
}

// WrapHandler wraps slog.Handler so log messages and attributes are scrubbed
// before emission, and keys matching sensitive names are unconditionally redacted.
func (s *Scrubber) WrapHandler(h slog.Handler) slog.Handler {
	return &scrubHandler{next: h, s: s}
}

func (h *scrubHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *scrubHandler) scrubAttrInContext(a slog.Attr) slog.Attr {
	if h.sensitiveGroup {
		v := a.Value.Resolve()
		if v.Kind() == slog.KindGroup {
			inner := v.Group()
			redacted := make([]slog.Attr, 0, len(inner))
			for _, child := range inner {
				redacted = append(redacted, h.scrubAttrInContext(child))
			}
			return slog.Attr{Key: a.Key, Value: slog.GroupValue(redacted...)}
		}
		return slog.Attr{Key: a.Key, Value: slog.StringValue(Redacted)}
	}
	return h.s.scrubAttr(a)
}

func (h *scrubHandler) Handle(ctx context.Context, r slog.Record) error {
	msg := h.s.String(r.Message)
	rec := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		rec.AddAttrs(h.scrubAttrInContext(a))
		return true
	})
	return h.next.Handle(ctx, rec)
}

func (h *scrubHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		out = append(out, h.scrubAttrInContext(a))
	}
	return &scrubHandler{next: h.next.WithAttrs(out), s: h.s, sensitiveGroup: h.sensitiveGroup}
}

func (h *scrubHandler) WithGroup(name string) slog.Handler {
	return &scrubHandler{
		next:           h.next.WithGroup(name),
		s:              h.s,
		sensitiveGroup: h.sensitiveGroup || sensitiveKey(name),
	}
}
