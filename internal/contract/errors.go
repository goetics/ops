package contract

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

// Error implements the error interface.
func (e *OpsError) Error() string {
	panic("not implemented")
}

// Unwrap returns the underlying error cause for errors.Is / errors.As.
func (e *OpsError) Unwrap() error {
	panic("not implemented")
}

// NewError constructs an OpsError with the given code and message.
func NewError(code ErrorCode, message string) *OpsError {
	panic("not implemented")
}

// IsCode reports whether err wraps an *OpsError with the given ErrorCode.
func IsCode(err error, code ErrorCode) bool {
	panic("not implemented")
}
