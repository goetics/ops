package contract

import (
	"errors"
	"strconv"
	"strings"
)

// ErrorCode is a stable machine-readable error code propagated across ops boundaries.
type ErrorCode string

const (
	ErrInvalidConfig          ErrorCode = "invalid_config"
	ErrUnknownService         ErrorCode = "unknown_service"
	ErrUnknownAction          ErrorCode = "unknown_action"
	ErrInvalidParams          ErrorCode = "invalid_params"
	ErrInvalidIdentifier      ErrorCode = "invalid_identifier"
	ErrAuthFailed             ErrorCode = "auth_failed"
	ErrBackendUnreachable     ErrorCode = "backend_unreachable"
	ErrBackendTimeout         ErrorCode = "backend_timeout"
	ErrInvalidBackendResponse ErrorCode = "invalid_backend_response"
	ErrBackendError           ErrorCode = "backend_error"
	ErrLogsUnsupported        ErrorCode = "logs_unsupported"
	ErrPollingUnsupported     ErrorCode = "polling_unsupported"
	ErrWatcherCapacity        ErrorCode = "watcher_capacity_exceeded"
)

// OpsError is a structured domain/boundary error with stable Code and optional context.
type OpsError struct {
	Code       ErrorCode `json:"code"`
	Service    string    `json:"service,omitempty"`
	ActionID   string    `json:"action_id,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Message    string    `json:"message"`
	Retryable  bool      `json:"retryable,omitempty"`
	Cause      error     `json:"-"`
}

// Error implements the error interface. The result is non-empty and always
// contains Code and Message, plus any Service/ActionID/RunID/HTTPStatus context set.
func (e *OpsError) Error() string {
	if e == nil {
		return "<nil>"
	}
	var b strings.Builder
	b.WriteString("ops error")
	b.WriteString(" code=")
	b.WriteString(string(e.Code))
	b.WriteString(" message=")
	b.WriteString(e.Message)
	if e.Service != "" {
		b.WriteString(" service=")
		b.WriteString(e.Service)
	}
	if e.ActionID != "" {
		b.WriteString(" action_id=")
		b.WriteString(e.ActionID)
	}
	if e.RunID != "" {
		b.WriteString(" run_id=")
		b.WriteString(e.RunID)
	}
	if e.HTTPStatus != 0 {
		b.WriteString(" http_status=")
		b.WriteString(strconv.Itoa(e.HTTPStatus))
	}
	return b.String()
}

// Unwrap returns the underlying error cause for errors.Is / errors.As.
// It is nil-safe on a nil receiver.
func (e *OpsError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewError constructs an OpsError with the given code and message.
func NewError(code ErrorCode, message string) *OpsError {
	return &OpsError{Code: code, Message: message}
}

// IsCode reports whether err wraps an *OpsError with the given ErrorCode.
// The code of the outermost *OpsError in the chain wins; a deeper error with a
// different code is shadowed and does not match.
func IsCode(err error, code ErrorCode) bool {
	var opsErr *OpsError
	if !errors.As(err, &opsErr) || opsErr == nil {
		return false
	}
	return opsErr.Code == code
}
