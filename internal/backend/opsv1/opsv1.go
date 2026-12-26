// Package opsv1 implements the native ops/v1 HTTP backend adapter.
package opsv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
)

var _ backend.Backend = (*Client)(nil)

// Client speaks the native ops/v1 REST JSON contract.
type Client struct {
	cfg    config.BackendConfig
	token  string
	client *http.Client
	base   string
}

// New constructs a native ops/v1 backend client.
func New(cfg config.BackendConfig, token string, client *http.Client) (*Client, error) {
	if client == nil {
		client = backend.NewHTTPClient(cfg.Timeout(), nil)
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &Client{
		cfg:    cfg,
		token:  token,
		client: client,
		base:   cfg.URL,
	}, nil
}

func (c *Client) Name() string                { return c.cfg.Name }
func (c *Client) Type() config.BackendType    { return config.BackendOpsV1 }
func (c *Client) NotifyOnComplete() bool      { return c.cfg.NotifyOnComplete }
func (c *Client) DiscoveryTTL() time.Duration { return c.cfg.DiscoveryTTL() }

// send issues the request with the contract headers and maps transport failures
// to typed contract errors.
func (c *Client) send(ctx context.Context, method, path, contentType string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("invalid backend request %s %s: %v", method, path, err),
		}
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if resp != nil {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
		}
		return nil, roundTripError(err)
	}
	return resp, nil
}

// roundTripError maps transport-level failures, preserving redirect refusals.
func roundTripError(err error) error {
	var refused *contract.OpsError
	if errors.As(err, &refused) {
		return refused
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return &contract.OpsError{
			Code:      contract.ErrBackendTimeout,
			Message:   fmt.Sprintf("backend request timed out: %v", err),
			Retryable: true,
			Cause:     err,
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &contract.OpsError{
			Code:      contract.ErrBackendTimeout,
			Message:   "backend request deadline exceeded",
			Retryable: true,
			Cause:     err,
		}
	}
	return &contract.OpsError{
		Code:      contract.ErrBackendUnreachable,
		Message:   fmt.Sprintf("backend unreachable: %v", err),
		Retryable: true,
		Cause:     err,
	}
}

// httpError maps a non-success HTTP status to the contract error code.
func httpError(status int) *contract.OpsError {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &contract.OpsError{
			Code:       contract.ErrAuthFailed,
			Message:    fmt.Sprintf("backend refused request (HTTP %d)", status),
			HTTPStatus: status,
		}
	case status >= 500:
		return &contract.OpsError{
			Code:       contract.ErrBackendError,
			Message:    fmt.Sprintf("backend error (HTTP %d)", status),
			HTTPStatus: status,
			Retryable:  true,
		}
	default:
		return &contract.OpsError{
			Code:       contract.ErrBackendError,
			Message:    fmt.Sprintf("backend error (HTTP %d)", status),
			HTTPStatus: status,
		}
	}
}

// readLimited reads the response body under limit, mapping read failures.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := backend.ReadLimitedBody(r, limit)
	if err != nil {
		var oversize *contract.OpsError
		if errors.As(err, &oversize) {
			return nil, oversize
		}
		return nil, roundTripError(err)
	}
	return data, nil
}

func (c *Client) Discover(ctx context.Context) (*contract.ActionManifest, error) {
	resp, err := c.send(ctx, http.MethodGet, "/ops/v1/actions", "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpError(resp.StatusCode)
	}
	data, err := readLimited(resp.Body, backend.MaxManifestBytes)
	if err != nil {
		return nil, err
	}
	var manifest contract.ActionManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("invalid action manifest: %v", err),
			Cause:   err,
		}
	}
	if err := contract.ValidateManifest(&manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func (c *Client) TriggerRun(ctx context.Context, actionID string, req contract.TriggerRequest) (*contract.RunStatus, error) {
	if err := contract.ValidateIdentifier("action_id", actionID); err != nil {
		return nil, err
	}
	normalized, err := contract.NormalizeTriggerRequest(req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(normalized)
	if err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidParams,
			Message: "trigger request is not serializable",
			Cause:   err,
		}
	}
	path := fmt.Sprintf("/ops/v1/actions/%s/runs", actionID)
	resp, err := c.send(ctx, http.MethodPost, path, "application/json", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		if resp.StatusCode == http.StatusNotFound {
			return nil, &contract.OpsError{
				Code:       contract.ErrUnknownAction,
				Message:    fmt.Sprintf("unknown action %q", actionID),
				ActionID:   actionID,
				HTTPStatus: resp.StatusCode,
			}
		}
		return nil, httpError(resp.StatusCode)
	}
	data, err := readLimited(resp.Body, backend.MaxStatusBytes)
	if err != nil {
		return nil, err
	}
	var status contract.RunStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("invalid run status: %v", err),
			Cause:   err,
		}
	}
	if status.ActionID == "" {
		status.ActionID = actionID
	} else if status.ActionID != actionID {
		return nil, &contract.OpsError{
			Code:     contract.ErrInvalidBackendResponse,
			Service:  c.cfg.Name,
			ActionID: actionID,
			Message:  fmt.Sprintf("backend returned mismatched action_id %q (want %q)", status.ActionID, actionID),
		}
	}
	if err := contract.ValidateRunStatus(&status); err != nil {
		return nil, err
	}
	return &status, nil
}

func (c *Client) GetRun(ctx context.Context, runID string) (*contract.RunStatus, error) {
	if err := contract.ValidateIdentifier("run_id", runID); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/ops/v1/runs/%s", runID)
	resp, err := c.send(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpError(resp.StatusCode)
	}
	data, err := readLimited(resp.Body, backend.MaxStatusBytes)
	if err != nil {
		return nil, err
	}
	var status contract.RunStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("invalid run status: %v", err),
			Cause:   err,
		}
	}
	if err := contract.ValidateRunStatus(&status); err != nil {
		return nil, err
	}
	if status.RunID != runID {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Service: c.cfg.Name,
			RunID:   runID,
			Message: fmt.Sprintf("backend returned mismatched run_id %q (want %q)", status.RunID, runID),
		}
	}
	return &status, nil
}

func (c *Client) GetRunLogs(ctx context.Context, runID string, tail int) (*contract.RunLogs, error) {
	if err := contract.ValidateIdentifier("run_id", runID); err != nil {
		return nil, err
	}
	count, err := contract.NormalizeLogTail(tail)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/ops/v1/runs/%s/logs?tail=%d", runID, count)
	resp, err := c.send(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented {
		return nil, &contract.OpsError{
			Code:       contract.ErrLogsUnsupported,
			Message:    fmt.Sprintf("logs unsupported (HTTP %d)", resp.StatusCode),
			RunID:      runID,
			HTTPStatus: resp.StatusCode,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, httpError(resp.StatusCode)
	}
	data, err := readLimited(resp.Body, backend.MaxLogsBytes)
	if err != nil {
		return nil, err
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("invalid log content type: %v", err),
			Cause:   err,
		}
	}
	switch {
	case media == "application/json":
		var logs contract.RunLogs
		if err := json.Unmarshal(data, &logs); err != nil {
			return nil, &contract.OpsError{
				Code:    contract.ErrInvalidBackendResponse,
				Message: fmt.Sprintf("invalid run logs: %v", err),
				Cause:   err,
			}
		}
		if logs.RunID == "" {
			logs.RunID = runID
		} else if logs.RunID != runID {
			return nil, &contract.OpsError{
				Code:    contract.ErrInvalidBackendResponse,
				Service: c.cfg.Name,
				RunID:   runID,
				Message: fmt.Sprintf("backend returned logs for mismatched run_id %q (want %q)", logs.RunID, runID),
			}
		}
		if len(logs.Lines) > count {
			logs.Lines = logs.Lines[len(logs.Lines)-count:]
			logs.Truncated = true
		}
		return &logs, nil
	case media == "text/plain":
		return plainLogs(runID, string(data), count), nil
	default:
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("unsupported log content type %q", media),
		}
	}
}

// plainLogs converts newline-delimited text into the bounded tail contract.
func plainLogs(runID, text string, tail int) *contract.RunLogs {
	if text == "" {
		return &contract.RunLogs{RunID: runID}
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	truncated := false
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
		truncated = true
	}
	return &contract.RunLogs{RunID: runID, Lines: lines, Truncated: truncated}
}
