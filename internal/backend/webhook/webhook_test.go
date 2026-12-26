package webhook_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/backend/webhook"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const (
	baseURL      = "https://example.com"
	token        = "test-token"
	schema       = `{"type":"object","properties":{"version":{"type":"string"}}}`
	dispatchPath = "/api/v1/repos/team/project/actions/workflows/release.yml/dispatches"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	return f(r)
}

func newAdapter(t *testing.T, kind config.BackendType, secret string, transport transportFunc) backend.Backend {
	t.Helper()
	cfg := config.BackendConfig{Name: "delivery", Type: kind, URL: baseURL, Actions: []config.StaticActionConfig{
		{ID: "preview", Description: "Preview release"},
		{ID: "release", Description: "Publish release", ParamsSchema: schema},
	}}
	if secret != "" {
		cfg.TokenEnv = "TEST_TOKEN"
	}
	client := backend.NewHTTPClient(0, transport)
	var adapter backend.Backend
	var err error
	if kind == config.BackendWebhook {
		cfg.Actions[0].Path = "/preview"
		cfg.Actions[1].Path = "/hooks/release"
		cfg.Actions[1].Method = http.MethodPut
		cfg.Actions[1].StaticHeaders = map[string]string{"X-Channel": "stable"}
		adapter, err = webhook.NewWebhook(cfg, secret, client)
	} else {
		for i := range cfg.Actions {
			cfg.Actions[i].Owner = "team"
			cfg.Actions[i].Repo = "project"
		}
		cfg.Actions[0].WorkflowID = "preview.yml"
		cfg.Actions[1].WorkflowID = "release.yml"
		cfg.Actions[1].DefaultRef = "stable"
		adapter, err = webhook.NewForgejoDispatch(cfg, secret, client)
	}
	if err != nil {
		t.Fatal(err)
	}
	if adapter.Name() != cfg.Name || adapter.Type() != kind {
		t.Fatalf("unexpected adapter name or type: %q, %q", adapter.Name(), adapter.Type())
	}
	return adapter
}

func expectRequest(t *testing.T, handle transportFunc) transportFunc {
	t.Helper()
	var calls atomic.Int32
	t.Cleanup(func() {
		if calls.Load() == 0 {
			t.Error("trigger sent no HTTP request")
		}
	})
	return func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return handle(r)
	}
}

func requireCode(t *testing.T, err error, codes ...contract.ErrorCode) *contract.OpsError {
	t.Helper()
	var opsErr *contract.OpsError
	if errors.As(err, &opsErr) && opsErr != nil {
		for _, code := range codes {
			if opsErr.Code == code {
				return opsErr
			}
		}
	}
	t.Fatalf("got %v, want OpsError with code in %v", err, codes)
	return nil
}

func TestStaticActions(t *testing.T) {
	for _, kind := range []config.BackendType{config.BackendWebhook, config.BackendForgejoDispatch} {
		t.Run(string(kind), func(t *testing.T) {
			adapter := newAdapter(t, kind, token, func(r *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				return nil, errors.New("unexpected request")
			})
			ctx := context.Background()
			manifest, err := adapter.Discover(ctx)
			if err != nil || manifest == nil || manifest.Service != "delivery" || len(manifest.Actions) != 2 {
				t.Fatalf("unexpected discovery: %+v, %v", manifest, err)
			}
			want := map[string]string{"preview": "Preview release", "release": "Publish release"}
			for _, action := range manifest.Actions {
				if action.Description != want[action.ID] || action.HumanGated || action.SupportsLogs {
					t.Errorf("unexpected action: %+v", action)
				}
				delete(want, action.ID)
				if action.ID == "release" {
					checkJSON(t, action.ParamsSchema, json.RawMessage(schema))
				}
			}
			if len(want) > 0 {
				t.Errorf("missing actions: %v", want)
			}
			_, err = adapter.TriggerRun(ctx, "missing", contract.TriggerRequest{RequestedBy: "tester", IdempotencyKey: "request-1"})
			requireCode(t, err, contract.ErrUnknownAction)
			_, err = adapter.GetRun(ctx, "run-1")
			requireCode(t, err, contract.ErrPollingUnsupported)
			_, err = adapter.GetRunLogs(ctx, "run-1", 10)
			requireCode(t, err, contract.ErrLogsUnsupported)
		})
	}
}

func checkJSON(t *testing.T, body []byte, want any) {
	t.Helper()
	expected, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got, expectedValue any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expected, &expectedValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expectedValue) {
		t.Errorf("got JSON %s, want %s", body, expected)
	}
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func checkRequest(t *testing.T, r *http.Request, method, path, auth string, body any) {
	t.Helper()
	if r.Method != method || r.URL.String() != baseURL+path {
		t.Errorf("got %s %s, want %s %s", r.Method, r.URL, method, path)
	}
	if r.Header.Get("Authorization") != auth || (auth == "" && len(r.Header.Values("Authorization")) != 0) {
		t.Error("unexpected authorization header")
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		t.Errorf("expected JSON content type, got %q", r.Header.Get("Content-Type"))
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	checkJSON(t, data, body)
}

func checkRun(t *testing.T, run *contract.RunStatus, err error, action string, state contract.RunState) {
	t.Helper()
	if err != nil || run == nil || run.State != state || run.ActionID != action || run.RunID == "" {
		t.Fatalf("unexpected run: %+v, %v", run, err)
	}
	if err := contract.ValidateIdentifier("run_id", run.RunID); err != nil {
		t.Errorf("invalid run ID: %v", err)
	}
}

func TestWebhookTrigger(t *testing.T) {
	req := contract.TriggerRequest{RequestedBy: "tester", IdempotencyKey: "request-1", Params: map[string]any{"version": "v1", "force": true}}
	normalized, err := contract.NormalizeTriggerRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	adapter := newAdapter(t, config.BackendWebhook, token, expectRequest(t, func(r *http.Request) (*http.Response, error) {
		checkRequest(t, r, http.MethodPut, "/hooks/release", "Bearer "+token, normalized)
		if r.Header.Get("X-Channel") != "stable" {
			t.Error("missing static header")
		}
		return response(202, `{"run_id":"remote-1","state":"running","action_id":"release","summary":"Publishing"}`), nil
	}))
	run, err := adapter.TriggerRun(context.Background(), "release", req)
	checkRun(t, run, err, "release", contract.StateRunning)
	if run.RunID != "remote-1" || run.Summary != "Publishing" {
		t.Errorf("unexpected remote status: %+v", run)
	}
}

func TestWebhookFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"no content", 204, ""},
		{"invalid JSON", 200, "ok"},
		{"missing ID", 201, `{"state":"running"}`},
		{"invalid ID", 200, `{"run_id":"bad/id","state":"running"}`},
		{"missing state", 200, `{"run_id":"remote-1"}`},
		{"invalid state", 200, `{"run_id":"remote-1","state":"unknown"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := contract.TriggerRequest{RequestedBy: "tester", IdempotencyKey: "request-1"}
			normalized, err := contract.NormalizeTriggerRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			adapter := newAdapter(t, config.BackendWebhook, "", expectRequest(t, func(r *http.Request) (*http.Response, error) {
				checkRequest(t, r, http.MethodPost, "/preview", "", normalized)
				return response(tc.status, tc.body), nil
			}))
			run, err := adapter.TriggerRun(context.Background(), "preview", req)
			checkRun(t, run, err, "preview", contract.StateSucceeded)
		})
	}
}

func TestForgejoDispatch(t *testing.T) {
	for _, tc := range []struct {
		name, action, path, ref string
		params                  map[string]any
		inputs                  map[string]string
		status                  int
	}{
		{"explicit ref", "release", dispatchPath, "feature", map[string]any{"ref": "feature", "count": 3, "force": true, "version": "v1"}, map[string]string{"count": "3", "force": "true", "version": "v1"}, 204},
		{"configured ref", "release", dispatchPath, "stable", map[string]any{"inputs": map[string]any{"version": "v2"}}, map[string]string{"version": "v2"}, 202},
		{"non-string ref", "release", dispatchPath, "stable", map[string]any{"ref": 42, "version": "v2"}, map[string]string{"version": "v2"}, 204},
		{"main fallback", "preview", "/api/v1/repos/team/project/actions/workflows/preview.yml/dispatches", "main", map[string]any{"version": "v3"}, map[string]string{"version": "v3"}, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := newAdapter(t, config.BackendForgejoDispatch, token, expectRequest(t, func(r *http.Request) (*http.Response, error) {
				checkRequest(t, r, http.MethodPost, tc.path, "token "+token, map[string]any{"ref": tc.ref, "inputs": tc.inputs})
				return response(tc.status, ""), nil
			}))
			run, err := adapter.TriggerRun(context.Background(), tc.action, contract.TriggerRequest{RequestedBy: "tester", IdempotencyKey: "request-1", Params: tc.params})
			checkRun(t, run, err, tc.action, contract.StateQueued)
		})
	}
}

func TestTriggerErrors(t *testing.T) {
	for _, kind := range []config.BackendType{config.BackendWebhook, config.BackendForgejoDispatch} {
		t.Run(string(kind), func(t *testing.T) {
			type errorCase struct {
				status int
				codes  []contract.ErrorCode
			}
			cases := []errorCase{
				{401, []contract.ErrorCode{contract.ErrAuthFailed}},
				{403, []contract.ErrorCode{contract.ErrAuthFailed}},
				{500, []contract.ErrorCode{contract.ErrBackendError}},
				{503, []contract.ErrorCode{contract.ErrBackendError}},
			}
			if kind == config.BackendWebhook {
				cases = append(cases, errorCase{307, []contract.ErrorCode{contract.ErrInvalidBackendResponse}})
			} else {
				cases = append(cases, errorCase{404, []contract.ErrorCode{contract.ErrUnknownAction, contract.ErrBackendError}})
			}
			for _, tc := range cases {
				t.Run(http.StatusText(tc.status), func(t *testing.T) {
					adapter := newAdapter(t, kind, token, expectRequest(t, func(r *http.Request) (*http.Response, error) {
						if r.URL.Path == "/redirected" {
							t.Error("followed redirect")
							return response(200, ""), nil
						}
						resp := response(tc.status, "")
						if tc.status == 307 {
							resp.Header.Set("Location", "/redirected")
						}
						return resp, nil
					}))
					_, err := adapter.TriggerRun(context.Background(), "release", contract.TriggerRequest{RequestedBy: "tester", IdempotencyKey: "request-1"})
					opsErr := requireCode(t, err, tc.codes...)
					if tc.status >= 500 && !opsErr.Retryable {
						t.Error("expected retryable backend error")
					}
				})
			}
		})
	}
}
