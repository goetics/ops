// Package contract defines the pure domain types, RunState state machine,
// validation rules, and typed error codes for the ops/v1 contract.
package contract

import (
	"encoding/json"
	"fmt"
)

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
	switch RunState(raw) {
	case StatePendingApproval:
		return StatePendingApproval, nil
	case StateQueued:
		return StateQueued, nil
	case StateRunning:
		return StateRunning, nil
	case StateSucceeded:
		return StateSucceeded, nil
	case StateFailed:
		return StateFailed, nil
	case StateCanceled:
		return StateCanceled, nil
	default:
		return "", NewError(ErrInvalidBackendResponse, fmt.Sprintf("unknown run state %q", raw))
	}
}

// IsValid reports whether s is a member of the closed RunState enum.
func (s RunState) IsValid() bool {
	switch s {
	case StatePendingApproval, StateQueued, StateRunning, StateSucceeded, StateFailed, StateCanceled:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether s is a terminal run state (succeeded, failed, canceled).
func (s RunState) IsTerminal() bool {
	switch s {
	case StateSucceeded, StateFailed, StateCanceled:
		return true
	default:
		return false
	}
}

// CanTransitionTo reports whether transitioning from s to next is legal.
// Invalid receivers, invalid targets, and self-transitions are always illegal;
// terminal states accept no transition at all.
func (s RunState) CanTransitionTo(next RunState) bool {
	if !s.IsValid() || !next.IsValid() || s == next {
		return false
	}
	switch s {
	case StatePendingApproval:
		switch next {
		case StateQueued, StateRunning, StateSucceeded, StateFailed, StateCanceled:
			return true
		}
	case StateQueued:
		switch next {
		case StateRunning, StateSucceeded, StateFailed, StateCanceled:
			return true
		}
	case StateRunning:
		switch next {
		case StateSucceeded, StateFailed, StateCanceled:
			return true
		}
	}
	return false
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
