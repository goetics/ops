package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goetics/ops/assets"
	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
	"github.com/goetics/ops/internal/mcpserver"
	"github.com/goetics/ops/internal/notify"
	"github.com/goetics/ops/internal/redact"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const secret = "synthetic-private-value"

type fakeBackend struct {
	discoveries atomic.Int32
	triggers    atomic.Int32
	tail        atomic.Int32
}

func (*fakeBackend) Name() string                { return "worker" }
func (*fakeBackend) Type() config.BackendType    { return config.BackendOpsV1 }
func (*fakeBackend) NotifyOnComplete() bool      { return true }
func (*fakeBackend) DiscoveryTTL() time.Duration { return time.Hour }

func (b *fakeBackend) Discover(context.Context) (*contract.ActionManifest, error) {
	b.discoveries.Add(1)
	return &contract.ActionManifest{Service: b.Name(), Actions: []contract.ActionSpec{{
		ID: "build", Description: "Build a release", SupportsLogs: true,
		ParamsSchema: json.RawMessage(`{"type":"object","required":["target"],"properties":{"target":{"enum":["live","test"]}},"additionalProperties":false}`),
	}}}, nil
}

func (b *fakeBackend) TriggerRun(_ context.Context, action string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	b.triggers.Add(1)
	if action != "build" || req.RequestedBy != "operator" || req.IdempotencyKey != "key-1" || req.Params["target"] != "test" {
		return nil, contract.NewError(contract.ErrBackendError, "unexpected trigger request")
	}
	return &contract.RunStatus{RunID: "run-1", ActionID: action, State: contract.StateSucceeded, Summary: "built"}, nil
}

func (*fakeBackend) GetRun(_ context.Context, id string) (*contract.RunStatus, error) {
	if id != "run-1" {
		return nil, contract.NewError(contract.ErrBackendError, "upstream rejected "+secret)
	}
	return &contract.RunStatus{RunID: id, ActionID: "build", State: contract.StateSucceeded, Summary: "built"}, nil
}

func (b *fakeBackend) GetRunLogs(_ context.Context, id string, tail int) (*contract.RunLogs, error) {
	if id == "no-logs" {
		return nil, contract.NewError(contract.ErrLogsUnsupported, "logs unavailable for "+secret)
	}
	b.tail.Store(int32(tail))
	return &contract.RunLogs{RunID: id, Lines: []string{"built"}, Truncated: true}, nil
}

func TestNewRequiresRegistry(t *testing.T) {
	if _, err := mcpserver.New(mcpserver.Options{}); err == nil {
		t.Fatal("accepted nil registry")
	}
}

func newServer(t *testing.T, b *fakeBackend) *mcpserver.Server {
	t.Helper()
	watcher := notify.NewWatcher(config.NotifyConfig{}, nil, nil, nil)
	t.Cleanup(func() { watcher.Close(context.Background()) })
	s, err := mcpserver.New(mcpserver.Options{
		Version: "1.0.0", Registry: backend.NewRegistry([]backend.Backend{b}, nil),
		Watcher: watcher, Scrubber: redact.New(secret),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func call(t *testing.T, session *mcp.ClientSession, name string, args map[string]any, code contract.ErrorCode, dst any) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), secret) {
		t.Fatal("tool result leaked registered secret")
	}
	if result.IsError != (code != "") {
		t.Fatalf("%s returned isError=%v", name, result.IsError)
	}
	var data []byte
	if result.StructuredContent != nil {
		data, err = json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		for _, content := range result.Content {
			if txt, ok := content.(*mcp.TextContent); ok {
				data = append(data, txt.Text...)
			}
		}
	}
	if code != "" {
		var failure contract.OpsError
		if json.Unmarshal(data, &failure) != nil || failure.Code != code || strings.TrimSpace(failure.Message) == "" {
			t.Fatalf("%s expected %s and a message, got %s", name, code, data)
		}
		return
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatal(err)
	}
}

func TestInMemoryTools(t *testing.T) {
	b := &fakeBackend{}
	s := newServer(t, b)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	server, err := s.MCPServer().Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	var names []string
	for tool, err := range session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"ops_get_run", "ops_get_run_logs", "ops_list_actions", "ops_list_services", "ops_trigger_action"}) {
		t.Fatalf("unexpected tools %v", names)
	}

	var services struct{ Services []backend.ServiceInfo }
	call(t, session, "ops_list_services", map[string]any{}, "", &services)
	if len(services.Services) != 1 || services.Services[0].Name != "worker" || !services.Services[0].NotifyOnComplete {
		t.Fatalf("unexpected services %+v", services)
	}

	trigger := map[string]any{"service": "worker", "action_id": "build", "requested_by": "operator", "idempotency_key": "key-1"}
	for _, params := range []map[string]any{{}, {"target": secret}, {"target": "test", "extra": true}} {
		trigger["params"] = params
		call(t, session, "ops_trigger_action", trigger, contract.ErrInvalidParams, nil)
	}
	if b.triggers.Load() != 0 {
		t.Fatal("invalid params reached backend")
	}

	var actions struct{ Manifests []contract.ActionManifest }
	call(t, session, "ops_list_actions", map[string]any{"service": "worker", "refresh": true}, "", &actions)
	if len(actions.Manifests) != 1 || actions.Manifests[0].Service != "worker" || len(actions.Manifests[0].Actions) != 1 || actions.Manifests[0].Actions[0].ID != "build" || len(actions.Manifests[0].Actions[0].ParamsSchema) == 0 {
		t.Fatal("missing build manifest")
	}
	if b.discoveries.Load() < 2 {
		t.Fatal("refresh did not rediscover")
	}

	trigger["params"] = map[string]any{"target": "test"}
	var run struct {
		contract.RunStatus
		Watching *bool `json:"watching_for_notify"`
	}
	call(t, session, "ops_trigger_action", trigger, "", &run)
	if b.triggers.Load() != 1 || run.RunID != "run-1" || run.ActionID != "build" || run.State != contract.StateSucceeded || run.Summary != "built" || run.Watching == nil || *run.Watching {
		t.Fatalf("unexpected terminal trigger %+v", run)
	}

	args := map[string]any{"service": "worker", "run_id": "run-1"}
	var status contract.RunStatus
	call(t, session, "ops_get_run", args, "", &status)
	if status != run.RunStatus {
		t.Fatalf("unexpected status %+v", status)
	}
	args["tail"] = 7
	var logs contract.RunLogs
	call(t, session, "ops_get_run_logs", args, "", &logs)
	if b.tail.Load() != 7 || logs.RunID != "run-1" || !logs.Truncated || !slices.Equal(logs.Lines, []string{"built"}) {
		t.Fatalf("unexpected logs %+v", logs)
	}
	call(t, session, "ops_get_run_logs", map[string]any{"service": "worker", "run_id": "no-logs"}, contract.ErrLogsUnsupported, nil)
	call(t, session, "ops_get_run", map[string]any{"service": "worker", "run_id": "bad"}, contract.ErrBackendError, nil)
	call(t, session, "ops_get_run", map[string]any{"service": "missing", "run_id": "run-1"}, contract.ErrUnknownService, nil)
}

type bearerTransport struct{ base http.RoundTripper }

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+secret)
	return b.base.RoundTrip(req)
}

func TestStreamableHTTP(t *testing.T) {
	s := newServer(t, &fakeBackend{})
	host := httptest.NewServer(s.HTTPHandler(secret))
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	check := func(method, path, auth string, want int) {
		t.Helper()
		var body io.Reader
		if method == "POST" {
			body = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1.0.0"}}}`)
		}
		req, err := http.NewRequestWithContext(ctx, method, host.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %s got %d, want %d", method, path, resp.StatusCode, want)
		}
	}
	check("GET", "/healthz", "", http.StatusOK)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	for _, path := range []string{"/mcp", "/"} {
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: host.URL + path, HTTPClient: &http.Client{Transport: bearerTransport{host.Client().Transport}}}, nil)
		if err != nil {
			continue
		}
		defer session.Close()
		for _, auth := range []string{"", "Bearer wrong", "Basic " + secret, "Bearer " + secret + "x"} {
			check("POST", path, auth, http.StatusUnauthorized)
		}
		var services struct{ Services []backend.ServiceInfo }
		call(t, session, "ops_list_services", map[string]any{}, "", &services)
		if len(services.Services) != 1 || services.Services[0].Name != "worker" {
			t.Fatal("missing worker over HTTP")
		}
		return
	}
	t.Fatal("bearer-authenticated MCP connection failed on both routes")
}

func TestIcons(t *testing.T) {
	if len(assets.Icon256PNG) == 0 || len(assets.Icon256PNG) > 10*1024 {
		t.Fatalf("ops-icon-256.png size %d out of bounds (1..10240)", len(assets.Icon256PNG))
	}
	s := newServer(t, &fakeBackend{})
	host := httptest.NewServer(s.HTTPHandler(secret))
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Static icon routes must work unauthenticated for GET and HEAD, and reject POST with 405.
	routes := []struct {
		path string
		body []byte
		ct   string
	}{
		{"/favicon.ico", assets.FaviconICO, "image/x-icon"},
		{"/favicon.svg", assets.FaviconSVG, "image/svg+xml"},
		{"/apple-touch-icon.png", assets.Icon256PNG, "image/png"},
	}
	for _, tc := range routes {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, host.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != tc.ct || !bytes.Equal(got, tc.body) {
			t.Fatalf("GET %s: status=%d ct=%q len=%d", tc.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(got))
		}

		hreq, _ := http.NewRequestWithContext(ctx, http.MethodHead, host.URL+tc.path, nil)
		hresp, err := host.Client().Do(hreq)
		if err != nil {
			t.Fatal(err)
		}
		hbody, _ := io.ReadAll(hresp.Body)
		hresp.Body.Close()
		if hresp.StatusCode != http.StatusOK || len(hbody) != 0 {
			t.Fatalf("HEAD %s: status=%d len=%d", tc.path, hresp.StatusCode, len(hbody))
		}

		preq, _ := http.NewRequestWithContext(ctx, http.MethodPost, host.URL+tc.path, nil)
		presp, err := host.Client().Do(preq)
		if err != nil {
			t.Fatal(err)
		}
		presp.Body.Close()
		if presp.StatusCode != http.StatusMethodNotAllowed || presp.Header.Get("Allow") != "GET, HEAD" {
			t.Fatalf("POST %s: status=%d allow=%q", tc.path, presp.StatusCode, presp.Header.Get("Allow"))
		}
	}

	// MCP initialize must expose the embedded 256x256 PNG icon in ServerInfo.Icons.
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	initRes := session.InitializeResult()
	if initRes == nil || initRes.ServerInfo == nil || len(initRes.ServerInfo.Icons) == 0 {
		t.Fatalf("missing ServerInfo.Icons in initialize result: %+v", initRes)
	}
	ic := initRes.ServerInfo.Icons[0]
	const prefix = "data:image/png;base64,"
	if ic.MIMEType != "image/png" || !slices.Equal(ic.Sizes, []string{"256x256"}) || !strings.HasPrefix(ic.Source, prefix) {
		t.Fatalf("unexpected MCP icon metadata: %+v", ic)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ic.Source, prefix))
	if err != nil || !bytes.Equal(decoded, assets.Icon256PNG) {
		t.Fatalf("decoded MCP icon mismatch: err=%v len=%d", err, len(decoded))
	}
}
