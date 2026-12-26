package surgat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/goetics/ops/internal/backend/surgat"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const (
	publicConfig = "GET /api/config/public"
	queueJob     = "POST /api/jobs"
	readJob      = "GET /api/jobs/job-42"
	origin       = "https://deploy.example.com/"
	approval     = "https://deploy.example.com/#/jobs/job-42"
)

type jobSpy struct {
	mu        sync.Mutex
	calls     []string
	forbidden int
}

func (s *jobSpy) check(t *testing.T, want ...string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.calls, want) {
		t.Errorf("requests = %v, want %v", s.calls, want)
	}
}

func newClient(t *testing.T, token, publicOrigin, state string, status int, params map[string]any) (*surgat.Client, *jobSpy, string) {
	t.Helper()
	spy := &jobSpy{}
	t.Cleanup(func() {
		spy.mu.Lock()
		defer spy.mu.Unlock()
		if spy.forbidden != 0 {
			t.Errorf("approval, cancellation or WebAuthn requests = %d, want zero", spy.forbidden)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		call := r.Method + " " + path
		spy.mu.Lock()
		spy.calls = append(spy.calls, call)
		if strings.Contains(path, "/approve") || strings.Contains(path, "/cancel") || strings.HasPrefix(path, "/api/webauthn/") {
			spy.forbidden++
		}
		spy.mu.Unlock()

		auth := r.Header.Values("Authorization")
		if (token == "" && len(auth) != 0) || (token != "" && !slices.Equal(auth, []string{"Bearer " + token})) {
			t.Errorf("%s sent incorrect Authorization header", call)
		}
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case publicConfig:
			cfg := map[string]any{
				"repo": "example/app", "default_branch": "main", "default_scope": "stage",
				"scopes": []string{"stage", "prod"},
			}
			if publicOrigin != "" {
				cfg["origin"] = publicOrigin
			}
			json.NewEncoder(w).Encode(cfg)
			return
		case queueJob:
			decoder := json.NewDecoder(r.Body)
			var body map[string]any
			if err := decoder.Decode(&body); err != nil || body == nil || decoder.Decode(new(any)) != io.EOF {
				t.Error("expected a single JSON object")
			}
			for key, value := range body {
				if key != "scope" && key != "ref" {
					t.Errorf("unexpected job field %q", key)
				} else if want, ok := params[key]; ok && value != want {
					t.Errorf("incorrect job field %q", key)
				}
			}
			for key := range params {
				if _, ok := body[key]; !ok {
					t.Errorf("missing job field %q", key)
				}
			}
			w.WriteHeader(status)
		case readJob:
		default:
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{
			"job_id": "job-42", "state": state, "scope": "stage", "commit_short": "abc1234",
		})
	}))
	t.Cleanup(server.Close)
	cfg := config.BackendConfig{Name: "release", Type: config.BackendSurgat, URL: server.URL, TimeoutSec: 5}
	client, err := surgat.New(cfg, token, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client, spy, cfg.URL
}

func checkRun(t *testing.T, run *contract.RunStatus, err error, state contract.RunState, approveURL string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if run == nil || run.RunID != "job-42" || run.State != state {
		t.Fatalf("run = %+v, want job-42 in state %s", run, state)
	}
	if approveURL != "" && (run.ApproveURL == nil || *run.ApproveURL != approveURL) {
		t.Errorf("expected approval URL %q, got %+v", approveURL, run)
	}
}

func TestNeverApprove(t *testing.T) {
	for _, token := range []string{"", "test-token"} {
		name := "anonymous"
		if token != "" {
			name = "bearer"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			params := map[string]any{"scope": "stage", "ref": "feature/demo"}
			client, spy, _ := newClient(t, token, origin, "AWAITING_APPLY", http.StatusCreated, params)
			defer spy.check(t, publicConfig, queueJob, readJob)

			manifest, err := client.Discover(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if manifest == nil || manifest.Service != "release" || len(manifest.Actions) != 1 {
				t.Fatalf("unexpected manifest %+v", manifest)
			}
			action := manifest.Actions[0]
			if action.ID != "deploy" || !action.HumanGated || action.SupportsLogs || strings.TrimSpace(action.Description) == "" {
				t.Errorf("unexpected deploy action %+v", action)
			}
			var schema struct {
				Type       string
				Required   []string
				Properties map[string]struct {
					Type string
					Enum []string
				}
			}
			if err := json.Unmarshal(action.ParamsSchema, &schema); err != nil {
				t.Fatal(err)
			}
			scopes := schema.Properties["scope"].Enum
			slices.Sort(scopes)
			if schema.Type != "object" || !slices.Equal(scopes, []string{"prod", "stage"}) ||
				schema.Properties["ref"].Type != "string" || slices.Contains(schema.Required, "ref") {
				t.Errorf("unexpected deploy schema %s", action.ParamsSchema)
			}

			run, err := client.TriggerRun(ctx, "deploy", contract.TriggerRequest{Params: params})
			checkRun(t, run, err, contract.StatePendingApproval, approval)
			run, err = client.GetRun(ctx, "job-42")
			checkRun(t, run, err, contract.StatePendingApproval, approval)
			logs, err := client.GetRunLogs(ctx, "job-42", 10)
			if logs != nil || !contract.IsCode(err, contract.ErrLogsUnsupported) {
				t.Errorf("logs = %+v, error = %v, want ErrLogsUnsupported", logs, err)
			}
		})
	}
}

func TestColdTrigger(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
		status int
		params map[string]any
	}{
		{"public origin", origin, http.StatusOK, map[string]any{"ref": "main"}},
		{"configured URL", "", http.StatusCreated, map[string]any{"scope": "stage"}},
		{"no params", origin, http.StatusCreated, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, spy, base := newClient(t, "test-token", tc.origin, "CHECKING", tc.status, tc.params)
			run, err := client.TriggerRun(context.Background(), "deploy", contract.TriggerRequest{Params: tc.params})
			want := approval
			if tc.origin == "" {
				want = base + "/#/jobs/job-42"
			}
			checkRun(t, run, err, contract.StatePendingApproval, want)
			spy.mu.Lock()
			defer spy.mu.Unlock()
			if len(spy.calls) != 2 || !slices.Contains(spy.calls, publicConfig) || !slices.Contains(spy.calls, queueJob) {
				t.Errorf("cold trigger requests = %v", spy.calls)
			}
		})
	}
}

func TestGetRunStates(t *testing.T) {
	for state, want := range map[string]contract.RunState{
		"PENDING_CHECK":  contract.StatePendingApproval,
		"AWAITING_APPLY": contract.StatePendingApproval,
		"CHECKING":       contract.StateRunning,
		"APPLYING":       contract.StateRunning,
		"DONE":           contract.StateSucceeded,
		"FAILED":         contract.StateFailed,
		"EXPIRED":        contract.StateCanceled,
		"SUPERSEDED":     contract.StateCanceled,
		"UNKNOWN":        "",
	} {
		t.Run(state, func(t *testing.T) {
			client, spy, _ := newClient(t, "", origin, state, http.StatusOK, nil)
			ctx := context.Background()
			if _, err := client.Discover(ctx); err != nil {
				t.Fatal(err)
			}
			defer spy.check(t, publicConfig, readJob)
			run, err := client.GetRun(ctx, "job-42")
			if want == "" {
				if run != nil || !contract.IsCode(err, contract.ErrInvalidBackendResponse) {
					t.Errorf("run = %+v, error = %v, want ErrInvalidBackendResponse", run, err)
				}
				return
			}
			var url string
			if want == contract.StatePendingApproval {
				url = approval
			}
			checkRun(t, run, err, want, url)
		})
	}
}

func TestRejectBeforeHTTP(t *testing.T) {
	client, spy, _ := newClient(t, "", origin, "DONE", http.StatusOK, nil)
	defer spy.check(t)
	ctx := context.Background()
	for _, action := range []string{"approve", "cancel", "Deploy", ""} {
		if _, err := client.TriggerRun(ctx, action, contract.TriggerRequest{}); !contract.IsCode(err, contract.ErrUnknownAction) {
			t.Errorf("action %q returned %v, want ErrUnknownAction", action, err)
		}
	}
	for _, id := range []string{"", "job-42/approve", "job-42/cancel", "../webauthn/start"} {
		if _, err := client.GetRun(ctx, id); !contract.IsCode(err, contract.ErrInvalidIdentifier) {
			t.Errorf("run ID %q returned %v, want ErrInvalidIdentifier", id, err)
		}
	}
}
