// Package corral enqueues configured job chains and polls their root jobs.
package corral

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var _ backend.Backend = (*Client)(nil)

type Client struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
}

func New(cfg config.BackendConfig, token string, client *http.Client) (*Client, error) {
	if client == nil {
		client = backend.NewHTTPClient(cfg.Timeout(), nil)
	} else {
		copied := *client
		copied.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
			return &contract.OpsError{
				Code:    contract.ErrInvalidBackendResponse,
				Message: fmt.Sprintf("refusing HTTP redirect to %s", req.URL.Host),
			}
		}
		client = &copied
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &Client{cfg: cfg, token: token, client: client}, nil
}

func (c *Client) Name() string                { return c.cfg.Name }
func (c *Client) Type() config.BackendType    { return config.BackendCorral }
func (c *Client) NotifyOnComplete() bool      { return c.cfg.NotifyOnComplete }
func (c *Client) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

func (c *Client) Discover(context.Context) (*contract.ActionManifest, error) {
	manifest := &contract.ActionManifest{Service: c.cfg.Name}
	for _, action := range c.cfg.Actions {
		spec := contract.ActionSpec{ID: action.ID, Description: action.Description}
		if action.ParamsSchema != "" {
			spec.ParamsSchema = json.RawMessage(action.ParamsSchema)
		}
		manifest.Actions = append(manifest.Actions, spec)
	}
	return manifest, nil
}

type jobRequest struct {
	Kind     string         `json:"kind"`
	Needs    []string       `json:"needs,omitempty"`
	Priority *int           `json:"priority,omitempty"`
	Args     map[string]any `json:"args,omitempty"`
	Key      string         `json:"key"`
	Then     []jobRequest   `json:"then,omitempty"`
}

type job struct {
	ID         int64   `json:"id"`
	Kind       string  `json:"kind"`
	State      string  `json:"state"`
	Worker     *string `json:"worker"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	ExitCode   *int    `json:"exit_code"`
}

func (c *Client) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	for _, action := range c.cfg.Actions {
		if action.ID != actionID {
			continue
		}
		payload := jobRequest{
			Kind: action.Kind, Key: cmp.Or(action.Key, action.Kind),
			Needs: action.Needs, Priority: action.Priority,
			Args: make(map[string]any, len(action.Args)+len(req.Params)),
		}
		maps.Copy(payload.Args, action.Args)
		maps.Copy(payload.Args, req.Params)
		for _, next := range action.Then {
			payload.Then = append(payload.Then, jobRequest{
				Kind: next.Kind, Key: cmp.Or(next.Key, next.Kind),
				Needs: next.Needs, Priority: next.Priority, Args: next.Args,
			})
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, &contract.OpsError{Code: contract.ErrInvalidParams, Service: c.Name(), ActionID: actionID, Message: "cannot encode job arguments"}
		}
		return c.request(ctx, http.MethodPost, "/jobs", body, actionID, "")
	}
	return nil, &contract.OpsError{Code: contract.ErrUnknownAction, Service: c.Name(), ActionID: actionID, Message: "unknown action"}
}

func (c *Client) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	if err := contract.ValidateIdentifier("run_id", runID); err != nil {
		return nil, err
	}
	return c.request(ctx, http.MethodGet, "/jobs/"+url.PathEscape(runID), nil, "", runID)
}

func (c *Client) GetRunLogs(_ context.Context, runID string, _ int) (*contract.RunLogs, error) {
	return nil, &contract.OpsError{
		Code: contract.ErrLogsUnsupported, Service: c.cfg.Name, RunID: runID,
		Message: "run logs are unsupported for this backend",
	}
}

// Avoid echoing response bodies or transport errors that may contain credentials.
func (c *Client) request(ctx context.Context, method, path string, body []byte, actionID, runID string) (*contract.RunStatus, error) {
	failure := &contract.OpsError{Service: c.Name(), ActionID: actionID, RunID: runID}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, transportError(failure, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, transportError(failure, err)
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	failure.HTTPStatus = code
	if code != http.StatusOK && !(method == http.MethodPost && code == http.StatusCreated) {
		failure.Code = contract.ErrBackendError
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			failure.Code = contract.ErrAuthFailed
		}
		failure.Retryable = code >= 500
		failure.Message = fmt.Sprintf("corral returned HTTP %d", code)
		return nil, failure
	}
	data, err := backend.ReadLimitedBody(resp.Body, backend.MaxStatusBytes)
	if err != nil {
		return nil, transportError(failure, err)
	}
	var j job
	if json.Unmarshal(data, &j) != nil {
		return nil, invalidResponse(failure, "invalid corral job JSON")
	}
	id := strconv.FormatInt(j.ID, 10)
	if j.ID <= 0 || contract.ValidateIdentifier("run_id", id) != nil || (runID != "" && id != runID) {
		return nil, invalidResponse(failure, "invalid or mismatched corral job ID")
	}
	status := &contract.RunStatus{RunID: id, ActionID: actionID}
	switch j.State {
	case "queued", "held":
		status.State = contract.StateQueued
	case "leased", "running":
		status.State = contract.StateRunning
	case "succeeded":
		status.State = contract.StateSucceeded
	case "failed":
		status.State = contract.StateFailed
	case "cancelled", "canceled":
		status.State = contract.StateCanceled
	default:
		return nil, invalidResponse(failure, "unknown corral job state")
	}
	if j.StartedAt != nil {
		status.StartedAt = *j.StartedAt
	}
	if j.FinishedAt != nil {
		status.FinishedAt = *j.FinishedAt
	}
	if method == http.MethodPost {
		status.Summary = "Corral job coalesced"
		if code == http.StatusCreated {
			status.Summary = "Corral job created"
		}
	}
	if contract.ValidateRunStatus(status) != nil {
		return nil, invalidResponse(failure, "invalid corral run status")
	}
	return status, nil
}

func invalidResponse(failure *contract.OpsError, message string) error {
	failure.Code = contract.ErrInvalidBackendResponse
	failure.Message = message
	return failure
}

func transportError(failure *contract.OpsError, err error) error {
	if contract.IsCode(err, contract.ErrInvalidBackendResponse) {
		return invalidResponse(failure, "invalid corral response")
	}
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		failure.Code = contract.ErrBackendTimeout
		failure.Message = "corral request timed out"
	} else {
		failure.Code = contract.ErrBackendUnreachable
		failure.Message = "corral request failed"
	}
	return failure
}
