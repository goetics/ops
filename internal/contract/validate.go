package contract

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
)

const (
	// DefaultLogTail is the default number of log lines requested when tail is omitted.
	DefaultLogTail = 100
	// MinLogTail is the minimum permitted log tail line count.
	MinLogTail = 1
	// MaxLogTail is the maximum permitted log tail line count.
	MaxLogTail = 500
	// DefaultRequestedBy is the default caller identity when requested_by is omitted.
	DefaultRequestedBy = "hermes"
)

// identifierPattern is the strict identifier grammar shared by service,
// action_id, and run_id: one alphanumeric character followed by up to 127
// characters from [a-zA-Z0-9._:-]. The separate ".." scan below rejects path
// traversal sequences the grammar alone would admit.
var identifierPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

// ValidateIdentifier validates service, action_id, and run_id values against
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$ to prevent path traversal and injection.
func ValidateIdentifier(kind, value string) error {
	if !identifierPattern.MatchString(value) || strings.Contains(value, "..") {
		return &OpsError{
			Code:    ErrInvalidIdentifier,
			Message: fmt.Sprintf("invalid %s %q: must match ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$ with no %q sequence", kind, value, ".."),
		}
	}
	return nil
}

// NormalizeLogTail validates and normalizes a log tail count.
// If tail == 0, it returns DefaultLogTail; values outside [MinLogTail, MaxLogTail]
// return an *OpsError with ErrInvalidParams.
func NormalizeLogTail(tail int) (int, error) {
	switch {
	case tail == 0:
		return DefaultLogTail, nil
	case tail >= MinLogTail && tail <= MaxLogTail:
		return tail, nil
	default:
		return 0, &OpsError{
			Code:    ErrInvalidParams,
			Message: fmt.Sprintf("log tail %d outside [%d,%d]", tail, MinLogTail, MaxLogTail),
		}
	}
}

// ValidateManifest validates an ActionManifest parsed from a backend.
func ValidateManifest(m *ActionManifest) error {
	if m == nil {
		return NewError(ErrInvalidBackendResponse, "nil action manifest")
	}
	if err := ValidateIdentifier("service", m.Service); err != nil {
		return err
	}
	seen := make(map[string]bool, len(m.Actions))
	for i := range m.Actions {
		action := &m.Actions[i]
		if err := ValidateIdentifier("action_id", action.ID); err != nil {
			return err
		}
		if seen[action.ID] {
			return NewError(ErrInvalidBackendResponse, fmt.Sprintf("duplicate action id %q", action.ID))
		}
		seen[action.ID] = true
		if action.Description == "" {
			return NewError(ErrInvalidBackendResponse, fmt.Sprintf("action %q has empty description", action.ID))
		}
		if len(action.ParamsSchema) > 0 {
			dec := json.NewDecoder(bytes.NewReader(action.ParamsSchema))
			dec.UseNumber()
			var decoded any
			if err := dec.Decode(&decoded); err != nil {
				return NewError(ErrInvalidBackendResponse, fmt.Sprintf("action %q params_schema is not valid JSON", action.ID))
			}
			if err := dec.Decode(&struct{}{}); err != io.EOF {
				return NewError(ErrInvalidBackendResponse, fmt.Sprintf("action %q params_schema has trailing data", action.ID))
			}
			if _, ok := decoded.(map[string]any); !ok {
				return NewError(ErrInvalidBackendResponse, fmt.Sprintf("action %q params_schema is not a JSON object", action.ID))
			}
		}
	}
	return nil
}

// ValidateRunStatus validates a RunStatus parsed from a backend.
func ValidateRunStatus(s *RunStatus) error {
	if s == nil {
		return NewError(ErrInvalidBackendResponse, "nil run status")
	}
	if err := ValidateIdentifier("run_id", s.RunID); err != nil {
		return err
	}
	if _, err := ParseRunState(string(s.State)); err != nil {
		return err
	}
	if s.ActionID != "" {
		if err := ValidateIdentifier("action_id", s.ActionID); err != nil {
			return err
		}
	}
	if s.ApproveURL != nil && *s.ApproveURL != "" {
		parsed, err := url.Parse(*s.ApproveURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
			return NewError(ErrInvalidBackendResponse, fmt.Sprintf("approve_url %q must be http(s) with a non-empty host", *s.ApproveURL))
		}
	}
	return nil
}

// newUUIDv4 returns a cryptographically random RFC 4122 version 4 UUID string.
func newUUIDv4() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40 // version 4
	raw[8] = (raw[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

// NormalizeTriggerRequest fills default RequestedBy and validates/normalizes fields.
// If IdempotencyKey is empty, it generates a fresh RFC 4122 UUIDv4 string.
func NormalizeTriggerRequest(req TriggerRequest) (TriggerRequest, error) {
	out := req
	if out.RequestedBy == "" {
		out.RequestedBy = DefaultRequestedBy
	}
	if out.IdempotencyKey == "" {
		key, err := newUUIDv4()
		if err != nil {
			return TriggerRequest{}, err
		}
		out.IdempotencyKey = key
	}
	return out, nil
}
