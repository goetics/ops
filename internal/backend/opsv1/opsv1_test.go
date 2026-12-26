package opsv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

const testToken = "example-token"
const manifestJSON = `{"service":"example","actions":[{"id":"deploy","description":"Deploy","human_gated":true}]}`

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func testClient(t *testing.T, token, method, path string, reply http.HandlerFunc) *Client {
	t.Helper()
	var calls atomic.Int32
	transport := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		calls.Add(1)
		if r.URL.Scheme != "https" || r.URL.Host != "example.com" || r.Method != method || r.URL.RequestURI() != path {
			t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.RequestURI(), method, path)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		auth := r.Header.Values("Authorization")
		if token == "" && len(auth) != 0 || token != "" && (len(auth) != 1 || auth[0] != "Bearer "+token) {
			t.Error("unexpected Authorization header")
		}
		recorder := httptest.NewRecorder()
		reply(recorder, r)
		return recorder.Result(), nil
	})
	t.Cleanup(func() {
		if calls.Load() != 1 {
			t.Errorf("HTTP requests = %d, want 1", calls.Load())
		}
	})
	cfg := config.BackendConfig{Name: "example", Type: config.BackendOpsV1, URL: "https://example.com", TimeoutSec: 5}
	c, err := New(cfg, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.client == nil || c.client.Timeout != cfg.Timeout() {
		t.Fatalf("expected default HTTP client with timeout %v", cfg.Timeout())
	}
	c.client.Transport = transport
	return c
}

func response(status int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func requireCode(t *testing.T, err error, code contract.ErrorCode) *contract.OpsError {
	t.Helper()
	var got *contract.OpsError
	if !errors.As(err, &got) || got.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
	return got
}

func TestDiscover(t *testing.T) {
	for _, tc := range []struct {
		name, token, body string
		code              contract.ErrorCode
	}{
		{"bearer", testToken, manifestJSON, ""},
		{"anonymous", "", manifestJSON, ""},
		{"duplicate", testToken, `{"service":"example","actions":[{"id":"a","description":"First"},{"id":"a","description":"Second"}]}`, contract.ErrInvalidBackendResponse},
		{"invalid schema", testToken, `{"service":"example","actions":[{"id":"a","description":"Action","params_schema":[]}]}`, contract.ErrInvalidBackendResponse},
		{"malformed", testToken, "{", contract.ErrInvalidBackendResponse},
		{"oversize", testToken, manifestJSON + strings.Repeat(" ", int(backend.MaxManifestBytes)+1-len(manifestJSON)), contract.ErrInvalidBackendResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, tc.token, "GET", "/ops/v1/actions", response(200, "application/json", tc.body))
			got, err := c.Discover(t.Context())
			if tc.code != "" {
				requireCode(t, err, tc.code)
				return
			}
			want := &contract.ActionManifest{Service: "example", Actions: []contract.ActionSpec{{ID: "deploy", Description: "Deploy", HumanGated: true}}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("manifest = %+v, %v", got, err)
			}
		})
	}
}

func TestTriggerRun(t *testing.T) {
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for _, tc := range []struct {
		name   string
		status int
		req    contract.TriggerRequest
		body   string
	}{
		{"accepted", 202, contract.TriggerRequest{Params: map[string]any{"region": "west"}}, `{"run_id":"r1","state":"queued"}`},
		{"ok", 200, contract.TriggerRequest{RequestedBy: "operator", IdempotencyKey: "example-key"}, `{"run_id":"r1","action_id":"deploy","state":"queued"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, testToken, "POST", "/ops/v1/actions/deploy/runs", func(w http.ResponseWriter, r *http.Request) {
				media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || media != "application/json" {
					t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
				}
				var sent contract.TriggerRequest
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Error(err)
				}
				want := tc.req
				if want.IdempotencyKey == "" {
					if !uuid.MatchString(sent.IdempotencyKey) {
						t.Error("missing generated UUIDv4")
					}
					want.IdempotencyKey = sent.IdempotencyKey
					want.RequestedBy = contract.DefaultRequestedBy
				}
				if !reflect.DeepEqual(sent, want) {
					t.Errorf("request = %+v, want %+v", sent, want)
				}
				response(tc.status, "application/json", tc.body)(w, r)
			})
			got, err := c.TriggerRun(t.Context(), "deploy", tc.req)
			want := &contract.RunStatus{RunID: "r1", ActionID: "deploy", State: contract.StateQueued}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("status = %+v, %v", got, err)
			}
		})
	}
}

func TestGetRunStates(t *testing.T) {
	for _, state := range []contract.RunState{
		contract.StatePendingApproval, contract.StateQueued, contract.StateRunning,
		contract.StateSucceeded, contract.StateFailed, contract.StateCanceled,
	} {
		t.Run(string(state), func(t *testing.T) {
			body := fmt.Sprintf(`{"run_id":"r1","action_id":"deploy","state":%q}`, state)
			c := testClient(t, testToken, "GET", "/ops/v1/runs/r1", response(200, "application/json", body))
			got, err := c.GetRun(t.Context(), "r1")
			want := &contract.RunStatus{RunID: "r1", ActionID: "deploy", State: state}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("status = %+v, %v", got, err)
			}
		})
	}
}

func TestInvalidRunStatus(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"unknown state", `{"run_id":"r1","state":"unknown"}`},
		{"invalid approval URL", `{"run_id":"r1","state":"pending_approval","approve_url":"file:///example"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := response(200, "application/json", tc.body)
			c := testClient(t, testToken, "GET", "/ops/v1/runs/r1", reply)
			_, err := c.GetRun(t.Context(), "r1")
			requireCode(t, err, contract.ErrInvalidBackendResponse)
			c = testClient(t, testToken, "POST", "/ops/v1/actions/deploy/runs", reply)
			_, err = c.TriggerRun(t.Context(), "deploy", contract.TriggerRequest{})
			requireCode(t, err, contract.ErrInvalidBackendResponse)
		})
	}
}

func TestInvalidInputsBeforeHTTP(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			r.Body.Close()
		}
		t.Error("invalid input reached HTTP transport")
		return nil, errors.New("unexpected request")
	})}
	cfg := config.BackendConfig{Name: "example", Type: config.BackendOpsV1, URL: "https://example.com"}
	c, err := New(cfg, testToken, client)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "bad/id", "bad..id"} {
		_, err := c.TriggerRun(t.Context(), id, contract.TriggerRequest{})
		requireCode(t, err, contract.ErrInvalidIdentifier)
		_, err = c.GetRun(t.Context(), id)
		requireCode(t, err, contract.ErrInvalidIdentifier)
		_, err = c.GetRunLogs(t.Context(), id, 1)
		requireCode(t, err, contract.ErrInvalidIdentifier)
	}
	for _, tail := range []int{-1, contract.MaxLogTail + 1} {
		_, err := c.GetRunLogs(t.Context(), "r1", tail)
		requireCode(t, err, contract.ErrInvalidParams)
	}
}

func TestGetRunLogs(t *testing.T) {
	for _, tc := range []struct {
		name, media, body string
		tail, query       int
		lines             []string
		truncated         bool
	}{
		{"json", "application/json", `{"run_id":"r1","lines":["one","two"],"truncated":true}`, 0, contract.DefaultLogTail, []string{"one", "two"}, true},
		{"plain", "text/plain", "one\ntwo\n", contract.MaxLogTail, contract.MaxLogTail, []string{"one", "two"}, false},
		{"clamped", "text/plain; charset=utf-8", "one\ntwo\nthree\n", 2, 2, []string{"two", "three"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := fmt.Sprintf("/ops/v1/runs/r1/logs?tail=%d", tc.query)
			c := testClient(t, testToken, "GET", path, response(200, tc.media, tc.body))
			got, err := c.GetRunLogs(t.Context(), "r1", tc.tail)
			want := &contract.RunLogs{RunID: "r1", Lines: tc.lines, Truncated: tc.truncated}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("logs = %+v, %v", got, err)
			}
		})
	}
}

func TestGetRunLogsErrors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		media, body string
		code        contract.ErrorCode
	}{
		{"missing", 404, "text/plain", "", contract.ErrLogsUnsupported},
		{"unimplemented", 501, "text/plain", "", contract.ErrLogsUnsupported},
		{"oversize plain", 200, "text/plain", strings.Repeat("a", int(backend.MaxLogsBytes)+1), contract.ErrInvalidBackendResponse},
		{"oversize json", 200, "application/json", `{"run_id":"r1","lines":[]}` + strings.Repeat(" ", int(backend.MaxLogsBytes)), contract.ErrInvalidBackendResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, testToken, "GET", "/ops/v1/runs/r1/logs?tail=1", response(tc.status, tc.media, tc.body))
			_, err := c.GetRunLogs(t.Context(), "r1", 1)
			requireCode(t, err, tc.code)
		})
	}
}

func TestHTTPErrorMapping(t *testing.T) {
	for _, status := range []int{401, 403, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := testClient(t, testToken, "GET", "/ops/v1/actions", response(status, "text/plain", "example failure"))
			_, err := c.Discover(t.Context())
			if status < 500 {
				requireCode(t, err, contract.ErrAuthFailed)
			} else if !requireCode(t, err, contract.ErrBackendError).Retryable {
				t.Error("server error must be retryable")
			}
		})
	}
}

func TestRedirectRefused(t *testing.T) {
	c := testClient(t, testToken, "GET", "/ops/v1/actions", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			if r.Header.Get("Authorization") != "" {
				t.Error("redirect forwarded Authorization")
			}
			t.Error("redirect target received a request")
			w.WriteHeader(200)
			return
		}
		http.Redirect(w, r, "/redirect", http.StatusFound)
	})
	_, err := c.Discover(t.Context())
	requireCode(t, err, contract.ErrInvalidBackendResponse)
}
