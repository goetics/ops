package contract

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

// ValidateIdentifier validates service, action_id, and run_id values against
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$ to prevent path traversal and injection.
func ValidateIdentifier(kind, value string) error {
	panic("not implemented")
}

// NormalizeLogTail validates and normalizes a log tail count.
// If tail == 0, it returns DefaultLogTail; values outside [MinLogTail, MaxLogTail]
// return an *OpsError with ErrInvalidParams.
func NormalizeLogTail(tail int) (int, error) {
	panic("not implemented")
}

// ValidateManifest validates an ActionManifest parsed from a backend.
func ValidateManifest(m *ActionManifest) error {
	panic("not implemented")
}

// ValidateRunStatus validates a RunStatus parsed from a backend.
func ValidateRunStatus(s *RunStatus) error {
	panic("not implemented")
}

// NormalizeTriggerRequest fills default RequestedBy and validates/normalizes fields.
// If IdempotencyKey is empty, it generates a fresh RFC 4122 UUIDv4 string.
func NormalizeTriggerRequest(req TriggerRequest) (TriggerRequest, error) {
	panic("not implemented")
}
