package corral_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/backend/corral"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const token = "synthetic-corral-secret"

func newClient(t *testing.T, handler http.HandlerFunc) (*corral.Client, config.BackendConfig) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	zero := 0
	cfg := config.BackendConfig{
		Name: "queue", Type: config.BackendCorral, URL: server.URL + "///",
		NotifyOnComplete: true, DiscoveryTTLSec: 30,
		Actions: []config.StaticActionConfig{{
			ID: "run", Description: "Build and test", ParamsSchema: `{"type":"object"}`,
			Kind: "build", Needs: []string{"source"}, Priority: &zero,
			Args: map[string]any{"branch": "main", "target": "all"},
			Then: []config.CorralJobSpec{
				{Kind: "test", Needs: []string{"build"}, Args: map[string]any{"suite": "unit"}},
				{Kind: "publish", Key: "release"},
			},
		}},
	}
	client, err := corral.New(cfg, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client, cfg
}

func checkError(t *testing.T, err error, code contract.ErrorCode, retryable bool) *contract.OpsError {
	t.Helper()
	var op *contract.OpsError
	if !errors.As(err, &op) || op.Code != code || op.Retryable != retryable {
		t.Fatalf("expected %s retryable=%v, got %v", code, retryable, err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatal("token leaked in error")
	}
	return op
}

func TestDiscover(t *testing.T) {
	client, cfg := newClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	m, err := client.Discover(t.Context())
	if err != nil || m.Service != cfg.Name || len(m.Actions) != 1 {
		t.Fatalf("manifest %+v, error %v", m, err)
	}
	a := m.Actions[0]
	if a.ID != "run" || a.Description != "Build and test" || a.HumanGated || a.SupportsLogs ||
		string(a.ParamsSchema) != cfg.Actions[0].ParamsSchema {
		t.Fatalf("unexpected action %+v", a)
	}
	if client.Name() != cfg.Name || client.Type() != config.BackendCorral ||
		!client.NotifyOnComplete() || client.DiscoveryTTL() != cfg.DiscoveryTTL() {
		t.Fatal("unexpected backend metadata")
	}
}

func TestTriggerRun(t *testing.T) {
	for summary, code := range map[string]int{"created": 201, "coalesced": 200} {
		t.Run(summary, func(t *testing.T) {
			client, cfg := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/jobs" || r.Header.Get("Authorization") != "Bearer "+token ||
					r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
					t.Error("unexpected POST request")
				}
				var got, want any
				err := json.NewDecoder(r.Body).Decode(&got)
				if err != nil {
					t.Error(err)
				}
				err = json.Unmarshal([]byte(`{
					"kind":"build","key":"build","needs":["source"],"priority":0,
					"args":{"branch":"dev","target":"all","debug":true},
					"then":[
						{"kind":"test","key":"test","needs":["build"],"args":{"suite":"unit"}},
						{"kind":"publish","key":"release"}
					]
				}`), &want)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("unexpected job %+v", got)
				}
				w.WriteHeader(code)
				io.WriteString(w, `{"id":42,"kind":"build","state":"queued","started_at":null}`)
			})
			original := maps.Clone(cfg.Actions[0].Args)
			status, err := client.TriggerRun(t.Context(), "run", contract.TriggerRequest{
				Params: map[string]any{"branch": "dev", "debug": true},
			})
			if err != nil || status.RunID != "42" || status.ActionID != "run" || status.State != contract.StateQueued ||
				!strings.Contains(status.Summary, summary) {
				t.Fatalf("status %+v, error %v", status, err)
			}
			if !maps.Equal(cfg.Actions[0].Args, original) {
				t.Fatal("trigger mutated configured args")
			}
		})
	}
}

func TestLocalErrors(t *testing.T) {
	client, _ := newClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	_, err := client.TriggerRun(t.Context(), "missing", contract.TriggerRequest{})
	checkError(t, err, contract.ErrUnknownAction, false)
	_, err = client.GetRun(t.Context(), "../42")
	checkError(t, err, contract.ErrInvalidIdentifier, false)
	_, err = client.GetRunLogs(t.Context(), "42", 5)
	op := checkError(t, err, contract.ErrLogsUnsupported, false)
	if op.Service != "queue" || op.RunID != "42" || op.Message != "run logs are unsupported for this backend" {
		t.Fatal(op)
	}
}

func TestGetRun(t *testing.T) {
	for state, want := range map[string]contract.RunState{
		"queued": contract.StateQueued, "held": contract.StateQueued,
		"leased": contract.StateRunning, "running": contract.StateRunning,
		"succeeded": contract.StateSucceeded, "failed": contract.StateFailed,
		"cancelled": contract.StateCanceled, "canceled": contract.StateCanceled,
	} {
		t.Run(state, func(t *testing.T) {
			client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/jobs/42" || r.Header.Get("Authorization") != "Bearer "+token ||
					r.Header.Get("Accept") != "application/json" {
					t.Error("unexpected GET request")
				}
				io.WriteString(w, `{"id":42,"state":"`+state+`","worker":"worker","started_at":"start","finished_at":"finish","exit_code":0}`)
			})
			status, err := client.GetRun(t.Context(), "42")
			if err != nil || status.RunID != "42" || status.State != want || status.StartedAt != "start" || status.FinishedAt != "finish" {
				t.Fatalf("status %+v, error %v", status, err)
			}
		})
	}
}

func TestHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		status    int
		code      contract.ErrorCode
		retryable bool
	}{
		{401, contract.ErrAuthFailed, false},
		{403, contract.ErrAuthFailed, false},
		{404, contract.ErrBackendError, false},
		{500, contract.ErrBackendError, true},
		{202, contract.ErrBackendError, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, token)
			})
			_, err := client.GetRun(t.Context(), "42")
			if checkError(t, err, tc.code, tc.retryable).HTTPStatus != tc.status {
				t.Error("missing HTTP status")
			}
			_, err = client.TriggerRun(t.Context(), "run", contract.TriggerRequest{})
			checkError(t, err, tc.code, tc.retryable)
		})
	}
}

func TestInvalidResponses(t *testing.T) {
	for name, body := range map[string]string{
		"unknown state": `{"id":42,"state":"` + token + `"}`,
		"zero ID":       `{"id":0,"state":"queued"}`,
		"negative ID":   `{"id":-1,"state":"queued"}`,
		"malformed":     token,
		"oversized":     `{"id":42,"state":"queued"}` + strings.Repeat(" ", int(backend.MaxStatusBytes)),
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			_, err := client.GetRun(t.Context(), "42")
			checkError(t, err, contract.ErrInvalidBackendResponse, false)
			_, err = client.TriggerRun(t.Context(), "run", contract.TriggerRequest{})
			checkError(t, err, contract.ErrInvalidBackendResponse, false)
		})
	}
	client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":43,"state":"succeeded"}`)
	})
	_, err := client.GetRun(t.Context(), "42")
	checkError(t, err, contract.ErrInvalidBackendResponse, false)
}

type failingTransport struct{}

func (failingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, errors.New(req.Header.Get("Authorization"))
}

func TestTransportErrorRedaction(t *testing.T) {
	client, err := corral.New(config.BackendConfig{URL: "https://example.com"}, token, &http.Client{Transport: failingTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetRun(context.Background(), "42")
	checkError(t, err, contract.ErrBackendUnreachable, false)
}

func TestInjectedClientRefusesRedirects(t *testing.T) {
	var redirected bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			redirected = true
			io.WriteString(w, `{"id":42,"state":"succeeded"}`)
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	injected := srv.Client()
	client, err := corral.New(config.BackendConfig{
		Name: "corral",
		Type: config.BackendCorral,
		URL:  srv.URL,
	}, token, injected)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetRun(t.Context(), "42")
	checkError(t, err, contract.ErrInvalidBackendResponse, false)
	if redirected {
		t.Fatal("injected client followed redirect")
	}
	if injected.CheckRedirect != nil {
		t.Fatal("corral.New mutated caller-supplied http.Client")
	}
}
