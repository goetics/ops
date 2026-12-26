// Package webhook implements the generic HTTP webhook and forgejo_dispatch adapters.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var (
	_ backend.Backend = (*WebhookClient)(nil)
	_ backend.Backend = (*ForgejoClient)(nil)
)

// WebhookClient triggers statically configured HTTP webhook actions.
type WebhookClient struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

// NewWebhook constructs a generic HTTP webhook backend adapter.
func NewWebhook(cfg config.BackendConfig, token string, client *http.Client) (*WebhookClient, error) {
	if client == nil {
		client = backend.NewHTTPClient(cfg.Timeout(), nil)
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &WebhookClient{cfg: cfg, token: token, client: client}, nil
}

func (c *WebhookClient) Name() string                { return c.cfg.Name }
func (c *WebhookClient) Type() config.BackendType    { return config.BackendWebhook }
func (c *WebhookClient) NotifyOnComplete() bool      { return false }
func (c *WebhookClient) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

// Discover returns the statically configured action catalog without any network calls.
func (c *WebhookClient) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	manifest := &contract.ActionManifest{Service: c.cfg.Name}
	for i := range c.cfg.Actions {
		action := &c.cfg.Actions[i]
		spec := contract.ActionSpec{
			ID:           action.ID,
			Description:  action.Description,
			HumanGated:   false,
			SupportsLogs: false,
		}
		if action.ParamsSchema != "" {
			spec.ParamsSchema = json.RawMessage(action.ParamsSchema)
		}
		manifest.Actions = append(manifest.Actions, spec)
	}
	return manifest, nil
}

func (c *WebhookClient) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	action, ok := staticAction(c.cfg.Actions, actionID)
	if !ok {
		return nil, unknownActionError(c.cfg.Name, actionID)
	}
	normalized, err := contract.NormalizeTriggerRequest(req)
	if err != nil {
		return nil, err
	}
	target := joinURL(c.cfg.URL, action.Path)
	method := action.Method
	if method == "" {
		method = http.MethodPost
	}
	body, err := json.Marshal(normalized)
	if err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: fmt.Sprintf("encoding trigger request: %v", err)}
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, requestError(err)
	}
	applyWebhookHeaders(httpReq.Header, c.token, action.StaticHeaders)
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, authError(c.cfg.Name, actionID, resp.StatusCode)
	case resp.StatusCode >= 500:
		return nil, backendError(c.cfg.Name, actionID, resp.StatusCode, true)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, backendError(c.cfg.Name, actionID, resp.StatusCode, false)
	}
	data, readErr := backend.ReadLimitedBody(resp.Body, backend.MaxStatusBytes)
	if readErr != nil {
		return nil, readResponseError(readErr)
	}
	if run, ok := remoteRunStatus(data, actionID); ok {
		return run, nil
	}
	return syntheticRun("wh-", actionID, normalized.IdempotencyKey, contract.StateSucceeded, fmt.Sprintf("webhook action %q completed without a remote run status", actionID)), nil
}

func (c *WebhookClient) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	return nil, pollingUnsupported(c.cfg.Name, runID)
}

func (c *WebhookClient) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	return nil, logsUnsupported(c.cfg.Name, runID)
}

// ForgejoClient triggers statically configured Forgejo Actions workflow dispatches.
type ForgejoClient struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

// NewForgejoDispatch constructs a Forgejo Actions workflow dispatch adapter.
func NewForgejoDispatch(cfg config.BackendConfig, token string, client *http.Client) (*ForgejoClient, error) {
	if client == nil {
		client = backend.NewHTTPClient(cfg.Timeout(), nil)
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &ForgejoClient{cfg: cfg, token: token, client: client}, nil
}

func (c *ForgejoClient) Name() string                { return c.cfg.Name }
func (c *ForgejoClient) Type() config.BackendType    { return config.BackendForgejoDispatch }
func (c *ForgejoClient) NotifyOnComplete() bool      { return false }
func (c *ForgejoClient) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

// Discover returns the statically configured workflow dispatch catalog without any network calls.
func (c *ForgejoClient) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	manifest := &contract.ActionManifest{Service: c.cfg.Name}
	for i := range c.cfg.Actions {
		action := &c.cfg.Actions[i]
		spec := contract.ActionSpec{
			ID:           action.ID,
			Description:  action.Description,
			HumanGated:   false,
			SupportsLogs: false,
		}
		if action.ParamsSchema != "" {
			spec.ParamsSchema = json.RawMessage(action.ParamsSchema)
		}
		manifest.Actions = append(manifest.Actions, spec)
	}
	return manifest, nil
}

func (c *ForgejoClient) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	action, ok := staticAction(c.cfg.Actions, actionID)
	if !ok {
		return nil, unknownActionError(c.cfg.Name, actionID)
	}
	normalized, err := contract.NormalizeTriggerRequest(req)
	if err != nil {
		return nil, err
	}
	ref := dispatchRef(req.Params, action.DefaultRef)
	inputs := dispatchInputs(req.Params)
	body, err := json.Marshal(dispatchBody{Ref: ref, Inputs: inputs})
	if err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: fmt.Sprintf("encoding dispatch request: %v", err)}
	}
	target := fmt.Sprintf("%s/api/v1/repos/%s/%s/actions/workflows/%s/dispatches",
		c.cfg.URL, url.PathEscape(action.Owner), url.PathEscape(action.Repo), url.PathEscape(action.WorkflowID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, requestError(err)
	}
	applyDispatchHeaders(httpReq.Header, c.token)
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, authError(c.cfg.Name, actionID, resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return nil, unknownActionError(c.cfg.Name, actionID)
	case resp.StatusCode >= 500:
		return nil, backendError(c.cfg.Name, actionID, resp.StatusCode, true)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, backendError(c.cfg.Name, actionID, resp.StatusCode, false)
	}
	return syntheticRun("fj-", actionID, normalized.IdempotencyKey, contract.StateQueued, fmt.Sprintf("forgejo workflow dispatch queued for action %q", actionID)), nil
}

func (c *ForgejoClient) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	return nil, pollingUnsupported(c.cfg.Name, runID)
}

func (c *ForgejoClient) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	return nil, logsUnsupported(c.cfg.Name, runID)
}

// staticAction returns the configured action with the given ID, if any.
func staticAction(actions []config.StaticActionConfig, actionID string) (*config.StaticActionConfig, bool) {
	for i := range actions {
		if actions[i].ID == actionID {
			return &actions[i], true
		}
	}
	return nil, false
}

// joinURL joins base and path with exactly one slash between them.
func joinURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	path = strings.TrimLeft(path, "/")
	if base == "" {
		return "/" + path
	}
	return base + "/" + path
}

// applyWebhookHeaders sets the JSON content headers, static action headers, and bearer auth.
func applyWebhookHeaders(h http.Header, token string, static map[string]string) {
	for k, v := range static {
		h.Set(k, v)
	}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
}

// applyDispatchHeaders sets the Forgejo dispatch JSON content headers and token auth.
func applyDispatchHeaders(h http.Header, token string) {
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	h.Set("Authorization", "token "+token)
}

// requestError maps a transport-level failure to the contract error codes.
func requestError(err error) *contract.OpsError {
	var opsErr *contract.OpsError
	if errors.As(err, &opsErr) && opsErr != nil {
		return opsErr
	}
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return &contract.OpsError{
			Code:    contract.ErrBackendTimeout,
			Message: fmt.Sprintf("backend request timed out: %v", err),
		}
	}
	return &contract.OpsError{
		Code:    contract.ErrBackendUnreachable,
		Message: fmt.Sprintf("backend unreachable: %v", err),
	}
}

// readResponseError maps a response body read failure.
func readResponseError(err error) *contract.OpsError {
	var opsErr *contract.OpsError
	if errors.As(err, &opsErr) && opsErr != nil {
		return opsErr
	}
	return &contract.OpsError{
		Code:    contract.ErrBackendUnreachable,
		Message: fmt.Sprintf("reading backend response failed: %v", err),
	}
}

func unknownActionError(service, actionID string) *contract.OpsError {
	return &contract.OpsError{
		Code:     contract.ErrUnknownAction,
		Service:  service,
		ActionID: actionID,
		Message:  fmt.Sprintf("unknown action %q", actionID),
	}
}

func authError(service, actionID string, status int) *contract.OpsError {
	return &contract.OpsError{
		Code:       contract.ErrAuthFailed,
		Service:    service,
		ActionID:   actionID,
		HTTPStatus: status,
		Message:    fmt.Sprintf("backend rejected credentials with HTTP %d", status),
	}
}

func backendError(service, actionID string, status int, retryable bool) *contract.OpsError {
	return &contract.OpsError{
		Code:       contract.ErrBackendError,
		Service:    service,
		ActionID:   actionID,
		HTTPStatus: status,
		Retryable:  retryable,
		Message:    fmt.Sprintf("backend returned HTTP %d", status),
	}
}

func pollingUnsupported(service, runID string) *contract.OpsError {
	return &contract.OpsError{
		Code:    contract.ErrPollingUnsupported,
		Service: service,
		RunID:   runID,
		Message: "run polling is unsupported for this backend",
	}
}

func logsUnsupported(service, runID string) *contract.OpsError {
	return &contract.OpsError{
		Code:    contract.ErrLogsUnsupported,
		Service: service,
		RunID:   runID,
		Message: "run logs are unsupported for this backend",
	}
}

// syntheticRun builds the locally synthesized run status, ensuring RunID always
// satisfies contract.ValidateIdentifier even if idempotencyKey has special chars.
func syntheticRun(prefix, actionID, idempotencyKey string, state contract.RunState, summary string) *contract.RunStatus {
	runID := prefix + idempotencyKey
	if contract.ValidateIdentifier("run_id", runID) != nil {
		norm, err := contract.NormalizeTriggerRequest(contract.TriggerRequest{})
		if err == nil && contract.ValidateIdentifier("run_id", prefix+norm.IdempotencyKey) == nil {
			runID = prefix + norm.IdempotencyKey
		} else {
			runID = prefix + "synthetic"
		}
	}
	return &contract.RunStatus{
		RunID:    runID,
		ActionID: actionID,
		State:    state,
		Summary:  summary,
	}
}

// remoteRunStatus decodes a 2xx webhook body into a validated remote run status.
func remoteRunStatus(data []byte, actionID string) (*contract.RunStatus, bool) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false
	}
	var run contract.RunStatus
	if err := json.Unmarshal(data, &run); err != nil {
		return nil, false
	}
	if contract.ValidateIdentifier("run_id", run.RunID) != nil {
		return nil, false
	}
	if !run.State.IsValid() {
		return nil, false
	}
	if run.ActionID == "" {
		run.ActionID = actionID
	}
	if contract.ValidateRunStatus(&run) != nil {
		return nil, false
	}
	return &run, true
}

// dispatchRef resolves the workflow ref: explicit param, action default, or main.
func dispatchRef(params map[string]any, defaultRef string) string {
	if s, ok := params["ref"].(string); ok && s != "" {
		return s
	}
	if defaultRef != "" {
		return defaultRef
	}
	return "main"
}

// dispatchInputs stringifies the inputs map and every other non-ref parameter.
func dispatchInputs(params map[string]any) map[string]string {
	inputs := map[string]string{}
	consumed := false
	if raw, ok := params["inputs"]; ok {
		switch m := raw.(type) {
		case map[string]any:
			for k, v := range m {
				inputs[k] = stringifyParam(v)
			}
			consumed = true
		case map[string]string:
			for k, v := range m {
				inputs[k] = v
			}
			consumed = true
		}
	}
	for k, v := range params {
		if k == "ref" {
			continue
		}
		if k == "inputs" && consumed {
			continue
		}
		inputs[k] = stringifyParam(v)
	}
	return inputs
}

// stringifyParam renders a parameter value as a workflow input string.
func stringifyParam(v any) string {
	return fmt.Sprintf("%v", v)
}

// dispatchBody is the Forgejo workflow dispatch payload.
type dispatchBody struct {
	Ref    string            `json:"ref"`
	Inputs map[string]string `json:"inputs"`
}
