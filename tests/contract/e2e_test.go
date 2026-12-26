package contract_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/backend/opsv1"
	"github.com/goetics/ops/internal/backend/surgat"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
	"github.com/goetics/ops/internal/mcpserver"
	"github.com/goetics/ops/internal/notify"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func e2eNative(t *testing.T) *httptest.Server {
	t.Helper()
	var queued atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /ops/v1/actions":
			io.WriteString(w, `{"service":"doppelganger","actions":[{"id":"sync","description":"Sync files","supports_logs":true,"params_schema":{"type":"object","required":["target"],"properties":{"target":{"type":"string"}}}}]}`)
		case "POST /ops/v1/actions/sync/runs":
			var req contract.TriggerRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Params["target"] != "archive" || req.RequestedBy != "operator" || req.IdempotencyKey != "sync-1" || !queued.CompareAndSwap(false, true) {
				t.Error("unexpected native trigger")
				http.Error(w, "bad trigger", 400)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"run_id":"run-1","action_id":"sync","state":"queued","summary":"waiting","approve_url":null}`)
		case "GET /ops/v1/runs/run-1":
			if !queued.Load() {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, `{"run_id":"run-1","action_id":"sync","state":"succeeded","summary":"synced","approve_url":null}`)
		case "GET /ops/v1/runs/run-1/logs":
			if !queued.Load() || r.URL.Query().Get("tail") != "2" {
				t.Error("unexpected log request")
				http.Error(w, "bad logs request", 400)
				return
			}
			io.WriteString(w, `{"run_id":"run-1","lines":["copy","done"],"truncated":true}`)
		default:
			t.Errorf("unexpected native route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func e2eSurgat(t *testing.T) *httptest.Server {
	t.Helper()
	var queued atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.Contains(path, "/approve") || strings.Contains(path, "/cancel") || strings.HasPrefix(path, "/api/webauthn/") {
			t.Errorf("forbidden surgat request %s %s", r.Method, path)
			http.Error(w, "forbidden", 403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + path {
		case "GET /api/config/public":
			io.WriteString(w, `{"origin":"https://surgat.example.com","default_scope":"site","scopes":["site"]}`)
		case "POST /api/jobs":
			var job struct {
				Scope string `json:"scope"`
			}
			if json.NewDecoder(r.Body).Decode(&job) != nil || job.Scope != "site" || !queued.CompareAndSwap(false, true) {
				t.Error("unexpected surgat job")
				http.Error(w, "bad job", 400)
				return
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"job_id":"job-1","state":"PENDING_CHECK","scope":"site"}`)
		default:
			t.Errorf("unexpected surgat route %s %s", r.Method, path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func e2eBridge(t *testing.T) (*notify.WebhookClient, <-chan notify.WebhookPayload) {
	t.Helper()
	const token = "synthetic-bridge-token"
	const key = "synthetic-signing-key"
	received := make(chan notify.WebhookPayload, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			http.Error(w, "read failed", 400)
			return
		}
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write(raw)
		want := fmt.Sprintf("sha256=%x", mac.Sum(nil))
		if r.Method != "POST" || r.Header.Get("X-Ops-Event") != "run.succeeded" ||
			r.Header.Get("Authorization") != "Bearer "+token ||
			!hmac.Equal([]byte(r.Header.Get("X-Ops-Signature-256")), []byte(want)) {
			t.Error("invalid hermes-bridge request or signature")
			http.Error(w, "invalid webhook", 401)
			return
		}
		var payload notify.WebhookPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Error(err)
			http.Error(w, "invalid JSON", 400)
			return
		}
		select {
		case received <- payload:
		default:
			t.Error("duplicate completion")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(s.Close)
	return notify.NewWebhookClient(s.URL, token, key, 0, s.Client(), nil), received
}

func TestMCPCompletionE2E(t *testing.T) {
	native, gate := e2eNative(t), e2eSurgat(t)
	doppelganger, err := opsv1.New(config.BackendConfig{Name: "doppelganger", Type: config.BackendOpsV1, URL: native.URL, NotifyOnComplete: true}, "", native.Client())
	if err != nil {
		t.Fatal(err)
	}
	deploy, err := surgat.New(config.BackendConfig{Name: "surgat", Type: config.BackendSurgat, URL: gate.URL}, "", gate.Client())
	if err != nil {
		t.Fatal(err)
	}
	bridge, received := e2eBridge(t)
	watcher := notify.NewWatcher(config.NotifyConfig{PollIntervalSec: 1}, bridge, nil, nil)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := watcher.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	s, err := mcpserver.New(mcpserver.Options{
		Version: "1.0.0", Registry: backend.NewRegistry([]backend.Backend{doppelganger, deploy}, nil), Watcher: watcher,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	server, err := s.MCPServer().Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	call := func(name string, args map[string]any, dst any) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("%s returned a tool error", name)
		}
		if res.StructuredContent != nil {
			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, dst); err != nil {
				t.Fatal(err)
			}
			return
		}
		for _, c := range res.Content {
			if txt, ok := c.(*mcp.TextContent); ok && json.Unmarshal([]byte(txt.Text), dst) == nil {
				return
			}
		}
		t.Fatalf("%s missing JSON result", name)
	}

	var services struct{ Services []backend.ServiceInfo }
	call("ops_list_services", map[string]any{}, &services)
	flags := map[string]bool{}
	for _, svc := range services.Services {
		flags[svc.Name] = svc.NotifyOnComplete
	}
	if notify, ok := flags["surgat"]; len(services.Services) != 2 || !flags["doppelganger"] || !ok || notify {
		t.Fatalf("unexpected services %+v", services)
	}

	var catalog struct{ Manifests []contract.ActionManifest }
	call("ops_list_actions", map[string]any{}, &catalog)
	actions := map[string]contract.ActionSpec{}
	for _, m := range catalog.Manifests {
		if len(m.Actions) != 1 {
			t.Fatalf("unexpected manifest for %s", m.Service)
		}
		actions[m.Service] = m.Actions[0]
	}
	if len(catalog.Manifests) != 2 || actions["doppelganger"].ID != "sync" || actions["surgat"].ID != "deploy" || !actions["surgat"].HumanGated {
		t.Fatal("missing sync or human-gated deploy")
	}

	type triggerResult struct {
		contract.RunStatus
		Watching *bool `json:"watching_for_notify"`
	}
	var run, job triggerResult
	call("ops_trigger_action", map[string]any{"service": "doppelganger", "action_id": "sync", "params": map[string]any{"target": "archive"}, "requested_by": "operator", "idempotency_key": "sync-1"}, &run)
	if run.RunID != "run-1" || run.ActionID != "sync" || run.State != contract.StateQueued || run.Summary != "waiting" || run.Watching == nil || !*run.Watching {
		t.Fatalf("unexpected sync response %+v", run)
	}
	call("ops_trigger_action", map[string]any{"service": "surgat", "action_id": "deploy", "params": map[string]any{"scope": "site"}}, &job)
	if job.RunID != "job-1" || job.ActionID != "deploy" || job.State != contract.StatePendingApproval || job.ApproveURL == nil || *job.ApproveURL != "https://surgat.example.com/#/jobs/job-1" || job.Watching == nil || *job.Watching {
		t.Fatalf("unexpected deploy response %+v", job)
	}

	// Require the watcher to observe completion before the client polls.
	select {
	case p := <-received:
		if p.Event != "run.succeeded" || p.Service != "doppelganger" || p.ActionID != "sync" || p.RunID != run.RunID || p.State != contract.StateSucceeded || p.Summary != "synced" || p.RequestedBy != "operator" {
			t.Fatalf("unexpected completion %+v", p)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for signed completion")
	}

	args := map[string]any{"service": "doppelganger", "run_id": run.RunID}
	var status contract.RunStatus
	call("ops_get_run", args, &status)
	if status.RunID != run.RunID || status.State != contract.StateSucceeded || status.Summary != "synced" {
		t.Fatalf("unexpected status %+v", status)
	}
	args["tail"] = 2
	var logs contract.RunLogs
	call("ops_get_run_logs", args, &logs)
	if logs.RunID != run.RunID || !logs.Truncated || !slices.Equal(logs.Lines, []string{"copy", "done"}) {
		t.Fatalf("unexpected logs %+v", logs)
	}
}
