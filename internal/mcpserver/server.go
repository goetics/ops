// Package mcpserver exposes the ops MCP tool surface over stdio and Streamable HTTP
// transports, with JSON Schema parameter validation, secret redaction, and constant-time
// bearer authentication for HTTP deployments.
package mcpserver

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/goetics/ops/assets"
	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/contract"
	"github.com/goetics/ops/internal/notify"
	"github.com/goetics/ops/internal/redact"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Options configures a Server instance.
type Options struct {
	Version  string
	Registry *backend.Registry
	Watcher  *notify.Watcher
	Scrubber *redact.Scrubber
	Logger   *slog.Logger
}

// Server wraps an *mcp.Server bound to an ops backend Registry and optional Watcher.
type Server struct {
	mcp      *mcp.Server
	registry *backend.Registry
	watcher  *notify.Watcher
	scrubber *redact.Scrubber
	logger   *slog.Logger
}

// toolInputs mirror the stable MCP tool argument shapes.
type listServicesIn struct{}
type listActionsIn struct {
	Service string `json:"service,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
}
type triggerIn struct {
	Service        string         `json:"service"`
	ActionID       string         `json:"action_id"`
	Params         map[string]any `json:"params,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	RequestedBy    string         `json:"requested_by,omitempty"`
}
type getRunIn struct {
	Service string `json:"service"`
	RunID   string `json:"run_id"`
}
type getRunLogsIn struct {
	Service string `json:"service"`
	RunID   string `json:"run_id"`
	Tail    int    `json:"tail,omitempty"`
}

// triggerResult is the ops_trigger_action success payload.
type triggerResult struct {
	contract.RunStatus
	Watching bool `json:"watching_for_notify"`
}

// New constructs a Server registering the 5 stable ops MCP tools:
// ops_list_services, ops_list_actions, ops_trigger_action, ops_get_run, ops_get_run_logs.
func New(opts Options) (*Server, error) {
	if opts.Registry == nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidConfig, Message: "mcpserver: nil registry"}
	}
	version := opts.Version
	if version == "" {
		version = "0.1.0"
	}
	scrubber := opts.Scrubber
	if scrubber == nil {
		scrubber = redact.New()
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "ops",
		Version: version,
		Icons:   serverIcons(),
	}, nil)
	s := &Server{mcp: srv, registry: opts.Registry, watcher: opts.Watcher, scrubber: scrubber, logger: logger}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ops_list_services",
		Description: "List registered services with health and discovery state",
	}, s.handleListServices)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ops_list_actions",
		Description: "List action catalogs for one service or all services",
	}, s.handleListActions)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ops_trigger_action",
		Description: "Trigger an action run on a service",
	}, s.handleTriggerAction)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ops_get_run",
		Description: "Fetch the normalized status of one run",
	}, s.handleGetRun)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ops_get_run_logs",
		Description: "Fetch run logs with an optional tail count",
	}, s.handleGetRunLogs)
	return s, nil
}

// MCPServer returns the underlying *mcp.Server (for in-memory/stdio/HTTP transports).
func (s *Server) MCPServer() *mcp.Server {
	return s.mcp
}

// RunStdio serves MCP over stdin/stdout until ctx is canceled or EOF.
func (s *Server) RunStdio(ctx context.Context) error {
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// serverIcons returns the embedded 256x256 PNG icon as a data URI so MCP clients
// on both stdio and Streamable HTTP transports receive the ops icon.
func serverIcons() []mcp.Icon {
	if len(assets.Icon256PNG) == 0 {
		return nil
	}
	return []mcp.Icon{
		{
			Source:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(assets.Icon256PNG),
			MIMEType: "image/png",
			Sizes:    []string{"256x256"},
		},
	}
}

type iconAsset struct {
	body        []byte
	contentType string
}

var iconRoutes = map[string]iconAsset{
	"/favicon.ico":          {body: assets.FaviconICO, contentType: "image/x-icon"},
	"/favicon.svg":          {body: assets.FaviconSVG, contentType: "image/svg+xml"},
	"/apple-touch-icon.png": {body: assets.Icon256PNG, contentType: "image/png"},
}

// HTTPHandler returns an http.Handler serving Streamable HTTP MCP requests.
// If authToken != "", requests MUST carry a matching Authorization: Bearer <token>
// verified in constant time (returning 401 Unauthorized on mismatch/absence).
// Exposes GET /healthz and static icon routes (/favicon.ico, /favicon.svg,
// /apple-touch-icon.png) without auth.
func (s *Server) HTTPHandler(authToken string) http.Handler {
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp }, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"status":"ok"}`)
			return
		}
		if icon, ok := iconRoutes[r.URL.Path]; ok {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", icon.contentType)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(icon.body)
			}
			return
		}
		if authToken != "" {
			got := r.Header.Get("Authorization")
			want := "Bearer " + authToken
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		stream.ServeHTTP(w, r)
	})
}

// toolError renders a domain error as a redacted IsError tool result.
func (s *Server) toolError(err error) *mcp.CallToolResult {
	code := contract.ErrBackendError
	message := ""
	var opsErr *contract.OpsError
	if errors.As(err, &opsErr) && opsErr != nil {
		code = opsErr.Code
		message = opsErr.Message
	}
	if message == "" {
		message = err.Error()
		if message == "" {
			message = string(code)
		}
	}
	payload := struct {
		Code    contract.ErrorCode `json:"code"`
		Message string             `json:"message"`
	}{Code: code, Message: s.scrubber.String(message)}
	raw, merr := json.Marshal(payload)
	if merr != nil {
		raw = []byte(`{"code":"invalid_config","message":"tool error encoding failed"}`)
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}},
	}
}

// scrubValue recursively redacts all string leaves before JSON serialization so
// JSON-escaped secrets are caught and JSON delimiters are never corrupted.
func (s *Server) scrubValue(v any) any {
	switch x := v.(type) {
	case string:
		return s.scrubber.String(x)
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = s.scrubValue(elem)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[s.scrubber.String(k)] = s.scrubValue(val)
		}
		return out
	default:
		return v
	}
}

// toolResult renders a success payload as JSON with string values scrubbed prior to serialization.
func (s *Server) toolResult(v any) *mcp.CallToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return s.toolError(contract.NewError(contract.ErrInvalidBackendResponse, "result encoding failed: "+err.Error()))
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err == nil {
		if scrubbedRaw, merr := json.Marshal(s.scrubValue(decoded)); merr == nil {
			raw = scrubbedRaw
		}
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}},
	}
}

func (s *Server) handleListServices(_ context.Context, _ *mcp.CallToolRequest, _ listServicesIn) (*mcp.CallToolResult, any, error) {
	services := s.registry.ListServices()
	if services == nil {
		services = []backend.ServiceInfo{}
	}
	return s.toolResult(map[string]any{"services": services}), nil, nil
}

func (s *Server) handleListActions(ctx context.Context, _ *mcp.CallToolRequest, in listActionsIn) (*mcp.CallToolResult, any, error) {
	manifests, err := s.registry.ListActions(ctx, in.Service, in.Refresh)
	if err != nil {
		return s.toolError(err), nil, nil
	}
	if manifests == nil {
		manifests = []contract.ActionManifest{}
	}
	return s.toolResult(map[string]any{"manifests": manifests}), nil, nil
}

// validateParams checks in.Params against the action's ParamsSchema.
func (s *Server) validateParams(schema json.RawMessage, params map[string]any) error {
	if params == nil {
		params = map[string]any{}
	}
	var schemaDoc map[string]any
	if err := json.Unmarshal(schema, &schemaDoc); err != nil {
		return contract.NewError(contract.ErrInvalidParams, "params schema is not valid JSON: "+err.Error())
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("params.json", schemaDoc); err != nil {
		return contract.NewError(contract.ErrInvalidParams, "params schema resource failed: "+err.Error())
	}
	sch, err := compiler.Compile("params.json")
	if err != nil {
		return contract.NewError(contract.ErrInvalidParams, "params schema compile failed: "+err.Error())
	}
	if err := sch.Validate(params); err != nil {
		return contract.NewError(contract.ErrInvalidParams, "invalid params: "+err.Error())
	}
	return nil
}

func (s *Server) handleTriggerAction(ctx context.Context, _ *mcp.CallToolRequest, in triggerIn) (*mcp.CallToolResult, any, error) {
	b, err := s.registry.Get(in.Service)
	if err != nil {
		return s.toolError(err), nil, nil
	}
	manifests, err := s.registry.ListActions(ctx, in.Service, false)
	if err != nil {
		return s.toolError(err), nil, nil
	}
	var action *contract.ActionSpec
	for i := range manifests {
		for j := range manifests[i].Actions {
			if manifests[i].Actions[j].ID == in.ActionID {
				action = &manifests[i].Actions[j]
				break
			}
		}
		if action != nil {
			break
		}
	}
	if action == nil {
		return s.toolError(contract.NewError(contract.ErrUnknownAction, "unknown action "+in.ActionID+" on service "+in.Service)), nil, nil
	}
	if len(action.ParamsSchema) > 0 {
		params := in.Params
		if params == nil {
			params = map[string]any{}
		}
		if verr := s.validateParams(action.ParamsSchema, params); verr != nil {
			return s.toolError(verr), nil, nil
		}
	}
	req := contract.TriggerRequest{
		Params:         in.Params,
		RequestedBy:    in.RequestedBy,
		IdempotencyKey: in.IdempotencyKey,
	}
	normReq, nerr := contract.NormalizeTriggerRequest(req)
	if nerr != nil {
		return s.toolError(nerr), nil, nil
	}
	st, terr := b.TriggerRun(ctx, in.ActionID, normReq)
	if terr != nil {
		return s.toolError(terr), nil, nil
	}
	if st == nil {
		return s.toolError(contract.NewError(contract.ErrInvalidBackendResponse, "backend returned nil run status")), nil, nil
	}
	watching := false
	if s.watcher != nil && b.NotifyOnComplete() && (st.State == contract.StateQueued || st.State == contract.StateRunning) {
		_, werr := s.watcher.Watch(b, in.ActionID, st.RunID, normReq.RequestedBy)
		if werr != nil {
			s.logger.Warn("run watch registration failed", "service", in.Service, "action", in.ActionID, "run_id", st.RunID, "error", werr.Error())
			watching = false
		} else {
			watching = true
		}
	}
	return s.toolResult(triggerResult{RunStatus: *st, Watching: watching}), nil, nil
}

func (s *Server) handleGetRun(ctx context.Context, _ *mcp.CallToolRequest, in getRunIn) (*mcp.CallToolResult, any, error) {
	b, err := s.registry.Get(in.Service)
	if err != nil {
		return s.toolError(err), nil, nil
	}
	st, gerr := b.GetRun(ctx, in.RunID)
	if gerr != nil {
		return s.toolError(gerr), nil, nil
	}
	if st == nil {
		return s.toolError(contract.NewError(contract.ErrInvalidBackendResponse, "backend returned nil run status")), nil, nil
	}
	return s.toolResult(st), nil, nil
}

func (s *Server) handleGetRunLogs(ctx context.Context, _ *mcp.CallToolRequest, in getRunLogsIn) (*mcp.CallToolResult, any, error) {
	b, err := s.registry.Get(in.Service)
	if err != nil {
		return s.toolError(err), nil, nil
	}
	logs, lerr := b.GetRunLogs(ctx, in.RunID, in.Tail)
	if lerr != nil {
		return s.toolError(lerr), nil, nil
	}
	if logs == nil {
		return s.toolError(contract.NewError(contract.ErrInvalidBackendResponse, "backend returned nil run logs")), nil, nil
	}
	return s.toolResult(logs), nil, nil
}
