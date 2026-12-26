// Package surgat implements the strictly read/queue-only surgat backend adapter.
// SECURITY INVARIANT: This package MUST NEVER call /approve, /cancel, or /api/webauthn/*.
package surgat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var _ backend.Backend = (*Client)(nil)

const (
	deployActionID   = "deploy"
	publicConfigPath = "/api/config/public"
	jobsPath         = "/api/jobs"
)

// Client bridges ops/v1 to surgat's read/queue-only HTTP endpoints.
type Client struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
	mu     sync.RWMutex
	origin string
}

// New constructs a read/queue-only surgat backend adapter.
func New(cfg config.BackendConfig, token string, client *http.Client) (*Client, error) {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if client == nil {
		client = backend.NewHTTPClient(cfg.Timeout(), nil)
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = refuseRedirect
	}
	return &Client{cfg: cfg, token: token, client: client}, nil
}

// refuseRedirect is the fail-closed redirect policy: bearer tokens are never
// forwarded to unexpected hosts, and redirects surface as invalid responses.
func refuseRedirect(req *http.Request, via []*http.Request) error {
	return &contract.OpsError{
		Code:    contract.ErrInvalidBackendResponse,
		Message: fmt.Sprintf("refusing HTTP redirect to %s", req.URL.Host),
	}
}

func (c *Client) Name() string                { return c.cfg.Name }
func (c *Client) Type() config.BackendType    { return config.BackendSurgat }
func (c *Client) NotifyOnComplete() bool      { return false }
func (c *Client) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

// publicConfig is the surgat /api/config/public response body.
type publicConfig struct {
	Origin        string   `json:"origin"`
	Repo          string   `json:"repo"`
	DefaultBranch string   `json:"default_branch"`
	DefaultScope  string   `json:"default_scope"`
	Scopes        []string `json:"scopes"`
}

// jobResponse is the shared surgat job payload shape for POST /api/jobs and GET /api/jobs/{run_id}.
type jobResponse struct {
	JobID       string `json:"job_id"`
	State       string `json:"state"`
	Scope       string `json:"scope"`
	CommitShort string `json:"commit_short"`
	Error       string `json:"error"`
}

// jobRequest is the queue-only trigger payload; empty fields are omitted.
type jobRequest struct {
	Scope string `json:"scope,omitempty"`
	Ref   string `json:"ref,omitempty"`
}

// base returns the backend URL without a trailing slash.
func (c *Client) base() string { return strings.TrimRight(c.cfg.URL, "/") }

// cachedOrigin returns the cached public-config origin, if any.
func (c *Client) cachedOrigin() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.origin
}

// storeOrigin caches the public-config origin.
func (c *Client) storeOrigin(origin string) {
	if origin == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.origin = origin
}

// resolveOrigin returns the origin used to build approve URLs: the cached
// value, the public config when available, or the configured URL as fallback.
func (c *Client) resolveOrigin(ctx context.Context) string {
	if origin := c.cachedOrigin(); origin != "" {
		return origin
	}
	if origin := c.fetchPublicOrigin(ctx); origin != "" {
		c.storeOrigin(origin)
		return origin
	}
	return c.cfg.URL
}

// fetchPublicOrigin reads /api/config/public and returns its origin field,
// or "" when the request fails or the backend omits origin.
func (c *Client) fetchPublicOrigin(ctx context.Context) string {
	status, body, err := c.do(ctx, http.MethodGet, publicConfigPath, backend.MaxManifestBytes, nil)
	if err != nil || status != http.StatusOK {
		return ""
	}
	var pub publicConfig
	if err := json.Unmarshal(body, &pub); err != nil {
		return ""
	}
	return pub.Origin
}

// approveURL formats the human approval URL for jobID from origin.
func approveURL(origin, jobID string) string {
	return strings.TrimRight(origin, "/") + "/#/jobs/" + jobID
}

// do performs one read/queue-only request with the optional bearer token and
// Accept header, reads the bounded body, and maps transport failures.
func (c *Client) do(ctx context.Context, method, path string, limit int64, send []byte) (int, []byte, error) {
	var reader io.Reader
	if send != nil {
		reader = bytes.NewReader(send)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, reader)
	if err != nil {
		return 0, nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: fmt.Sprintf("surgat request %s %s: %v", method, path, err)}
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if send != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, c.transportError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return resp.StatusCode, nil, nil
	}
	body, err := backend.ReadLimitedBody(resp.Body, limit)
	if err != nil {
		return resp.StatusCode, nil, c.transportError(err)
	}
	return resp.StatusCode, body, nil
}

// transportError maps client.Do failures, passing redirect refusals through.
func (c *Client) transportError(err error) error {
	if contract.IsCode(err, contract.ErrInvalidBackendResponse) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	code := contract.ErrBackendUnreachable
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		code = contract.ErrBackendTimeout
	}
	return &contract.OpsError{Code: code, Message: err.Error(), Retryable: true}
}

// statusError maps surgat HTTP statuses to ops/v1 error codes per the adapter contract.
func statusError(status int) *contract.OpsError {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &contract.OpsError{Code: contract.ErrAuthFailed, Message: fmt.Sprintf("surgat rejected request with status %d", status), HTTPStatus: status}
	case status == http.StatusBadRequest:
		return &contract.OpsError{Code: contract.ErrInvalidParams, Message: fmt.Sprintf("surgat rejected request with status %d", status), HTTPStatus: status}
	case status == http.StatusNotFound:
		return &contract.OpsError{Code: contract.ErrBackendError, Message: fmt.Sprintf("surgat resource not found with status %d", status), HTTPStatus: status}
	case status >= 500:
		return &contract.OpsError{Code: contract.ErrBackendError, Message: fmt.Sprintf("surgat failed with status %d", status), HTTPStatus: status, Retryable: true}
	case status >= 400:
		return &contract.OpsError{Code: contract.ErrBackendError, Message: fmt.Sprintf("surgat failed with status %d", status), HTTPStatus: status}
	default:
		return &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: fmt.Sprintf("surgat unexpected status %d", status), HTTPStatus: status}
	}
}

// decodeJob parses a bounded job response body.
func decodeJob(body []byte) (*jobResponse, error) {
	var resp jobResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat job response is not valid JSON: " + err.Error()}
	}
	return &resp, nil
}

// Discover reads surgat's public config and exposes the read/queue-only deploy action.
func (c *Client) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	status, body, err := c.do(ctx, http.MethodGet, publicConfigPath, backend.MaxManifestBytes, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, statusError(status)
	}
	var pub publicConfig
	if err := json.Unmarshal(body, &pub); err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat public config is not valid JSON: " + err.Error()}
	}
	c.storeOrigin(pub.Origin)

	properties := map[string]any{
		"ref": map[string]any{"type": "string"},
	}
	scope := map[string]any{"type": "string"}
	if len(pub.Scopes) > 0 {
		scope["enum"] = pub.Scopes
	}
	properties["scope"] = scope
	schema := map[string]any{"type": "object", "properties": properties}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat deploy params schema failed to encode: " + err.Error()}
	}
	action := contract.ActionSpec{
		ID:           deployActionID,
		Description:  "Queue a deploy job on surgat for human WebAuthn approval",
		ParamsSchema: raw,
		HumanGated:   true,
		SupportsLogs: false,
	}
	return &contract.ActionManifest{Service: c.cfg.Name, Actions: []contract.ActionSpec{action}}, nil
}

// triggerParams extracts the optional scope and ref strings, rejecting non-strings.
func triggerParams(params map[string]any) (scope, ref string, err error) {
	if v, ok := params["scope"]; ok {
		s, ok := v.(string)
		if !ok {
			return "", "", &contract.OpsError{Code: contract.ErrInvalidParams, Message: fmt.Sprintf("surgat deploy scope must be a string, got %T", v)}
		}
		scope = s
	}
	if v, ok := params["ref"]; ok {
		s, ok := v.(string)
		if !ok {
			return "", "", &contract.OpsError{Code: contract.ErrInvalidParams, Message: fmt.Sprintf("surgat deploy ref must be a string, got %T", v)}
		}
		ref = s
	}
	return scope, ref, nil
}

// TriggerRun queues a deploy job; it never approves or cancels anything.
func (c *Client) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	if actionID != deployActionID {
		return nil, &contract.OpsError{
			Code:     contract.ErrUnknownAction,
			Message:  fmt.Sprintf("surgat backend exposes only the %q action", deployActionID),
			ActionID: actionID,
		}
	}
	scope, ref, err := triggerParams(req.Params)
	if err != nil {
		return nil, err
	}
	origin := c.resolveOrigin(ctx)
	payload, err := json.Marshal(jobRequest{Scope: scope, Ref: ref})
	if err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat job request failed to encode: " + err.Error()}
	}
	status, body, err := c.do(ctx, http.MethodPost, jobsPath, backend.MaxStatusBytes, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, statusError(status)
	}
	resp, err := decodeJob(body)
	if err != nil {
		return nil, err
	}
	if resp.JobID == "" {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat job response is missing job_id"}
	}
	if err := contract.ValidateIdentifier("run_id", resp.JobID); err != nil {
		return nil, &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: "surgat job_id is invalid: " + err.Error()}
	}
	if resp.State != "" {
		if _, err := mapJobState(resp.State); err != nil {
			return nil, err
		}
	}
	approve := approveURL(origin, resp.JobID)
	summary := fmt.Sprintf("queued deploy job %s for human approval", resp.JobID)
	return &contract.RunStatus{
		RunID:      resp.JobID,
		ActionID:   deployActionID,
		State:      contract.StatePendingApproval,
		Summary:    summary,
		ApproveURL: &approve,
	}, nil
}

// GetRun polls one job's status through surgat's read-only endpoint.
func (c *Client) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	if err := contract.ValidateIdentifier("run_id", runID); err != nil {
		return nil, err
	}
	status, body, err := c.do(ctx, http.MethodGet, jobsPath+"/"+runID, backend.MaxStatusBytes, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, statusError(status)
	}
	resp, err := decodeJob(body)
	if err != nil {
		return nil, err
	}
	jobID := resp.JobID
	if jobID == "" {
		jobID = runID
	} else if jobID != runID {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Service: c.cfg.Name,
			RunID:   runID,
			Message: fmt.Sprintf("surgat returned mismatched job_id %q (want %q)", jobID, runID),
		}
	}
	state, err := mapJobState(resp.State)
	if err != nil {
		return nil, err
	}
	run := &contract.RunStatus{RunID: jobID, State: state}
	if state == contract.StatePendingApproval {
		origin := c.resolveOrigin(ctx)
		approve := approveURL(origin, jobID)
		run.ApproveURL = &approve
	}
	return run, nil
}

// mapJobState maps surgat job states onto ops/v1 run states.
func mapJobState(jobState string) (contract.RunState, error) {
	switch jobState {
	case "PENDING_CHECK", "AWAITING_APPLY":
		return contract.StatePendingApproval, nil
	case "CHECKING", "APPLYING":
		return contract.StateRunning, nil
	case "DONE":
		return contract.StateSucceeded, nil
	case "FAILED":
		return contract.StateFailed, nil
	case "EXPIRED", "SUPERSEDED":
		return contract.StateCanceled, nil
	default:
		return "", &contract.OpsError{Code: contract.ErrInvalidBackendResponse, Message: fmt.Sprintf("surgat job state %q is not mapped", jobState)}
	}
}

// GetRunLogs is unsupported: surgat is read/queue-only without log access.
func (c *Client) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	return nil, &contract.OpsError{Code: contract.ErrLogsUnsupported, Message: "surgat does not expose run logs"}
}
