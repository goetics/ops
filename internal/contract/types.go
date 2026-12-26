// Package contract defines the pure domain types, RunState state machine,
// validation rules, and typed error codes for the ops/v1 contract.
package contract

import "encoding/json"

// RunState represents the closed lifecycle state of an ops/v1 run.
type RunState string

const (
	StatePendingApproval RunState = "pending_approval"
	StateQueued          RunState = "queued"
	StateRunning         RunState = "running"
	StateSucceeded       RunState = "succeeded"
	StateFailed          RunState = "failed"
	StateCanceled        RunState = "canceled"
)

// ParseRunState parses a wire run state string, failing closed on unknown values.
func ParseRunState(raw string) (RunState, error) {
	panic("not implemented")
}

// IsValid reports whether s is a member of the closed RunState enum.
func (s RunState) IsValid() bool {
	panic("not implemented")
}

// IsTerminal reports whether s is a terminal run state (succeeded, failed, canceled).
func (s RunState) IsTerminal() bool {
	panic("not implemented")
}

// CanTransitionTo reports whether transitioning from s to next is legal.
func (s RunState) CanTransitionTo(next RunState) bool {
	panic("not implemented")
}

// ActionSpec describes a single operational action exposed by a service.
type ActionSpec struct {
	ID           string          `json:"id"`
	Description  string          `json:"description"`
	ParamsSchema json.RawMessage `json:"params_schema,omitempty"`
	HumanGated   bool            `json:"human_gated"`
	SupportsLogs bool            `json:"supports_logs,omitempty"`
}

// ActionManifest is the response payload of GET /ops/v1/actions.
type ActionManifest struct {
	Service string       `json:"service"`
	Actions []ActionSpec `json:"actions"`
}

// TriggerRequest is the request payload of POST /ops/v1/actions/{action_id}/runs.
type TriggerRequest struct {
	Params         map[string]any `json:"params,omitempty"`
	RequestedBy    string         `json:"requested_by"`
	IdempotencyKey string         `json:"idempotency_key"`
}

// RunStatus is the normalized status payload for POST .../runs and GET /ops/v1/runs/{run_id}.
type RunStatus struct {
	RunID      string   `json:"run_id"`
	ActionID   string   `json:"action_id,omitempty"`
	State      RunState `json:"state"`
	Summary    string   `json:"summary,omitempty"`
	ApproveURL *string  `json:"approve_url"`
	StartedAt  string   `json:"started_at,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

// RunLogs is the normalized payload of GET /ops/v1/runs/{run_id}/logs?tail=N.
type RunLogs struct {
	RunID     string   `json:"run_id"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
}
