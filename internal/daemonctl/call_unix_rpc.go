//go:build !ios && !android

package daemonctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"kong/internal/kongproto"
)

type unixDialError struct{ err error }

func (e *unixDialError) Error() string { return e.err.Error() }
func (e *unixDialError) Unwrap() error { return e.err }

// callUnixRPC sends one request to the server on its local socket.
func callUnixRPC(ctx context.Context, sockPath, method string, params any, out any) error {
	dialer := &net.Dialer{}
	var dialErr error
	httpClient := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				conn, err := dialer.DialContext(dCtx, "unix", sockPath)
				if err != nil {
					dialErr = err
				}
				return conn, err
			},
		},
	}
	var body []byte
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		body = b
	}
	if spec, ok := kongproto.LookupMethod(method); ok && spec.Budget() > 0 {
		if dl, hasDL := ctx.Deadline(); !hasDL || time.Until(dl) > spec.Budget() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, spec.Budget())
			defer cancel()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+kongproto.RPCPathPrefix+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if dl, ok := ctx.Deadline(); ok {
		req.Header.Set(kongproto.HeaderBudgetMs, strconv.FormatInt(max(1, time.Until(dl).Milliseconds()), 10))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if dialErr != nil {
			return &unixDialError{err: err}
		}
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr kongproto.APIError
		if json.Unmarshal(data, &apiErr) == nil && apiErr.Code != "" {
			return &apiErr
		}
		if resp.StatusCode == http.StatusNotFound {
			// A server of this protocol answers every method path, with an
			// APIError at worst; a plain not-found page means an older one.
			return kongproto.ErrOutdatedServer
		}
		return fmt.Errorf("%s: %s", method, resp.Status)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s response: %w", method, err)
		}
	}
	return nil
}
