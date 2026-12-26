package backend

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/goetics/ops/internal/contract"
)

const (
	// MaxManifestBytes is the maximum permitted response body size for GET /ops/v1/actions (1 MiB).
	MaxManifestBytes int64 = 1 << 20
	// MaxStatusBytes is the maximum permitted response body size for trigger/status responses (256 KiB).
	MaxStatusBytes int64 = 256 << 10
	// MaxLogsBytes is the maximum permitted response body size for log tail responses (256 KiB).
	MaxLogsBytes int64 = 256 << 10
)

// NewHTTPClient returns an *http.Client with bounded idle pools, timeout, and a
// fail-closed CheckRedirect policy that refuses all redirects so bearer tokens
// are never forwarded to unexpected hosts or downgraded schemes.
func NewHTTPClient(timeout time.Duration, transport http.RoundTripper) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if transport == nil {
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.MaxIdleConns = 64
		base.MaxIdleConnsPerHost = 8
		transport = base
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return &contract.OpsError{
				Code:    contract.ErrInvalidBackendResponse,
				Message: fmt.Sprintf("refusing HTTP redirect to %s", req.URL.Host),
			}
		},
	}
}

// ReadLimitedBody reads at most limit bytes from r; if the body exceeds limit,
// it returns *contract.OpsError{Code: ErrInvalidBackendResponse}.
func ReadLimitedBody(r io.Reader, limit int64) ([]byte, error) {
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &contract.OpsError{
			Code:    contract.ErrInvalidBackendResponse,
			Message: fmt.Sprintf("backend response exceeded %d byte limit", limit),
		}
	}
	return data, nil
}
