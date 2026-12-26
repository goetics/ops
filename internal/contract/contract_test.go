package contract_test

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goetics/ops/internal/contract"
)

func requireCode(t *testing.T, err error, code contract.ErrorCode) {
	t.Helper()
	var opsErr *contract.OpsError
	if !errors.As(err, &opsErr) || opsErr == nil || opsErr.Code != code || !contract.IsCode(err, code) {
		t.Fatalf("got %v, want OpsError with code %s", err, code)
	}
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunState(t *testing.T) {
	states := []struct {
		state    contract.RunState
		wire     string
		terminal bool
		next     []contract.RunState
	}{
		{contract.StatePendingApproval, "pending_approval", false, []contract.RunState{"queued", "running", "succeeded", "failed", "canceled"}},
		{contract.StateQueued, "queued", false, []contract.RunState{"running", "succeeded", "failed", "canceled"}},
		{contract.StateRunning, "running", false, []contract.RunState{"succeeded", "failed", "canceled"}},
		{contract.StateSucceeded, "succeeded", true, nil},
		{contract.StateFailed, "failed", true, nil},
		{contract.StateCanceled, "canceled", true, nil},
	}
	invalid := []contract.RunState{"", "unknown", "RUNNING", "Queued", "running ", "cancelled"}
	all := append([]contract.RunState(nil), invalid...)
	allowed := make(map[contract.RunState][]contract.RunState)
	for _, tc := range states {
		all = append(all, tc.state)
		allowed[tc.state] = tc.next
		got, err := contract.ParseRunState(tc.wire)
		requireOK(t, err)
		if got != tc.state || string(got) != tc.wire || !got.IsValid() || got.IsTerminal() != tc.terminal {
			t.Errorf("incorrect state or classification for %q", tc.wire)
		}
	}
	for _, state := range invalid {
		_, err := contract.ParseRunState(string(state))
		requireCode(t, err, contract.ErrInvalidBackendResponse)
		if state.IsValid() || state.IsTerminal() {
			t.Errorf("unexpected classification for %q", state)
		}
	}
	for _, from := range all {
		for _, to := range all {
			if got := from.CanTransitionTo(to); got != slices.Contains(allowed[from], to) {
				t.Errorf("%q -> %q: got %t", from, to, got)
			}
		}
	}
}

func TestOpsError(t *testing.T) {
	const message = "sample detail"
	inner := contract.NewError(contract.ErrInvalidParams, message)
	if inner == nil || inner.Code != contract.ErrInvalidParams || inner.Message != message {
		t.Fatal("NewError did not preserve code and message")
	}
	if text := inner.Error(); !strings.Contains(text, string(inner.Code)) || !strings.Contains(text, message) {
		t.Error("Error() omitted code or message")
	}
	cause := errors.New("cause")
	inner.Cause = cause
	wrapped := fmt.Errorf("wrapper: %w", inner)
	var found *contract.OpsError
	if inner.Unwrap() != cause || !errors.Is(wrapped, cause) || !errors.As(wrapped, &found) || found != inner {
		t.Error("incorrect error chain")
	}
	requireCode(t, inner, contract.ErrInvalidParams)
	requireCode(t, wrapped, contract.ErrInvalidParams)
	outer := &contract.OpsError{Code: contract.ErrBackendError, Cause: wrapped}
	requireCode(t, outer, contract.ErrBackendError)
	if contract.IsCode(nil, inner.Code) || contract.IsCode(cause, inner.Code) ||
		contract.IsCode(outer, inner.Code) || contract.IsCode(wrapped, outer.Code) {
		t.Error("IsCode matched an absent or shadowed code")
	}
}

func TestValidateIdentifier(t *testing.T) {
	for _, kind := range []string{"service", "action_id", "run_id"} {
		for _, value := range []string{"a", "Z", "0", "A9.b_c:d-e", strings.Repeat("a", 128)} {
			requireOK(t, contract.ValidateIdentifier(kind, value))
		}
		for _, value := range []string{"", "-a", ".a", "_a", ":a", "a/b", "a..b", "a%2fb", "a%2Fb", "a b", "a\n", "a\rb", "a\tb", "a\\b", "a+", "é", strings.Repeat("a", 129)} {
			requireCode(t, contract.ValidateIdentifier(kind, value), contract.ErrInvalidIdentifier)
		}
	}
}

func TestNormalizeLogTail(t *testing.T) {
	for tail := 0; tail <= 500; tail++ {
		got, err := contract.NormalizeLogTail(tail)
		requireOK(t, err)
		want := tail
		if tail == 0 {
			want = 100
		}
		if got != want {
			t.Errorf("tail %d: got %d, want %d", tail, got, want)
		}
	}
	for _, tail := range []int{-1, 501} {
		_, err := contract.NormalizeLogTail(tail)
		requireCode(t, err, contract.ErrInvalidParams)
	}
}

func TestValidateManifest(t *testing.T) {
	requireCode(t, contract.ValidateManifest(nil), contract.ErrInvalidBackendResponse)
	m := contract.ActionManifest{Service: "svc", Actions: []contract.ActionSpec{
		{ID: "first", Description: "First"},
		{ID: "second", Description: "Second", ParamsSchema: []byte(`{"type":"object"}`)},
	}}
	requireOK(t, contract.ValidateManifest(&m))
	m.Service = "../svc"
	requireCode(t, contract.ValidateManifest(&m), contract.ErrInvalidIdentifier)
	m.Service = "svc"
	action := &m.Actions[1]
	action.ID = "bad/id"
	requireCode(t, contract.ValidateManifest(&m), contract.ErrInvalidIdentifier)
	action.ID = "first"
	if contract.ValidateManifest(&m) == nil {
		t.Error("accepted duplicate action ID")
	}
	action.ID = "second"
	action.Description = ""
	if contract.ValidateManifest(&m) == nil {
		t.Error("accepted empty description")
	}
	action.Description = "Second"
	for _, schema := range []string{"{}", "  {}\n", ""} {
		action.ParamsSchema = []byte(schema)
		requireOK(t, contract.ValidateManifest(&m))
	}
	for _, schema := range []string{"{", "{}{}", "[]", "null", "true", "42", `"text"`} {
		action.ParamsSchema = []byte(schema)
		if contract.ValidateManifest(&m) == nil {
			t.Errorf("accepted params_schema %q", schema)
		}
	}
}

func TestValidateRunStatus(t *testing.T) {
	requireCode(t, contract.ValidateRunStatus(nil), contract.ErrInvalidBackendResponse)
	status := contract.RunStatus{RunID: "run-1", State: contract.StatePendingApproval}
	requireOK(t, contract.ValidateRunStatus(&status))
	status.ActionID = "action"
	for _, url := range []string{"", "http://example.com", "https://example.com:443/approve?id=1"} {
		status.ApproveURL = &url
		requireOK(t, contract.ValidateRunStatus(&status))
	}
	status.ApproveURL = nil
	status.RunID = ""
	requireCode(t, contract.ValidateRunStatus(&status), contract.ErrInvalidIdentifier)
	status.RunID = "run-1"
	status.ActionID = "../action"
	requireCode(t, contract.ValidateRunStatus(&status), contract.ErrInvalidIdentifier)
	status.ActionID = ""
	status.State = "unknown"
	requireCode(t, contract.ValidateRunStatus(&status), contract.ErrInvalidBackendResponse)
	status.State = contract.StatePendingApproval
	for _, url := range []string{"ftp://example.com", "//example.com", "/approve", "http://", "https:///approve", "https://:443", "https://bad host"} {
		status.ApproveURL = &url
		if contract.ValidateRunStatus(&status) == nil {
			t.Errorf("accepted approve_url %q", url)
		}
	}
}

func TestNormalizeTriggerRequest(t *testing.T) {
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for _, req := range []contract.TriggerRequest{
		{}, {}, {RequestedBy: "caller"}, {IdempotencyKey: "key-1"}, {RequestedBy: "caller", IdempotencyKey: "key-2"},
	} {
		got, err := contract.NormalizeTriggerRequest(req)
		requireOK(t, err)
		want := req.RequestedBy
		if want == "" {
			want = "hermes"
		}
		if got.RequestedBy != want {
			t.Errorf("requested_by: got %q, want %q", got.RequestedBy, want)
		}
		if req.IdempotencyKey != "" {
			if got.IdempotencyKey != req.IdempotencyKey {
				t.Error("changed caller key")
			}
		} else {
			if !uuid.MatchString(got.IdempotencyKey) || seen[got.IdempotencyKey] {
				t.Errorf("invalid or repeated UUIDv4 %q", got.IdempotencyKey)
			}
			seen[got.IdempotencyKey] = true
		}
	}
}
