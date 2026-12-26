// Package mcpserver exposes the ops MCP tool surface over stdio and Streamable HTTP
// transports, with JSON Schema parameter validation, secret redaction, and constant-time
// bearer authentication for HTTP deployments.
package mcpserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/notify"
	"github.com/goetics/ops/internal/redact"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// New constructs a Server registering the 5 stable ops MCP tools:
// ops_list_services, ops_list_actions, ops_trigger_action, ops_get_run, ops_get_run_logs.
func New(opts Options) (*Server, error) {
	panic("not implemented")
}

// MCPServer returns the underlying *mcp.Server (for in-memory/stdio/HTTP transports).
func (s *Server) MCPServer() *mcp.Server {
	return s.mcp
}

// RunStdio serves MCP over stdin/stdout until ctx is canceled or EOF.
func (s *Server) RunStdio(ctx context.Context) error {
	panic("not implemented")
}

// HTTPHandler returns an http.Handler serving Streamable HTTP MCP requests.
// If authToken != "", requests MUST carry a matching Authorization: Bearer <token>
// verified in constant time (returning 401 Unauthorized on mismatch/absence).
// Exposes GET /healthz without auth.
func (s *Server) HTTPHandler(authToken string) http.Handler {
	panic("not implemented")
}
