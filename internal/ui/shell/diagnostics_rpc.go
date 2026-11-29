package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (ctl *Controller) RecordControlFailure(serverID string, f kongrpc.ClientFailure) {
	if !ctl.Diag.enabled.Load() || errors.Is(f.Err, context.Canceled) {
		return
	}
	fields := map[string]any{"server_id": serverID, "stage": f.Stage}
	event := "connection_failed"
	if f.Method != "" {
		event = "request_failed"
		fields["method"] = f.Method
	}
	if f.RequestID != "" {
		fields["request_id"] = f.RequestID
	}
	if f.ClientID != "" {
		fields["client_id"] = f.ClientID
	}
	if f.Duration > 0 {
		fields["duration_ms"] = f.Duration.Milliseconds()
	}
	for k, v := range DiagnosticErrorFields(f.Err) {
		fields[k] = v
	}
	ctl.RecordDiag("control_rpc", event, fields)
}

func DiagnosticErrorFields(err error) map[string]any {
	// Error text can include a proxy response, file content, or an RPC
	// payload echoed by a provider. Record its structured classification.
	fields := make(map[string]any)
	var apiErr *kongproto.APIError
	var closeErr *kongrpc.WSCloseError
	var statusErr interface{ HTTPStatus() int }
	var netErr net.Error
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &apiErr):
		fields["code"] = kongrpc.ControlDiagnosticErrorCode(apiErr.Code)
		fields["status"] = apiErr.Status
	case errors.As(err, &closeErr):
		fields["close_code"] = closeErr.Code
	case errors.As(err, &statusErr):
		fields["status"] = statusErr.HTTPStatus()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		fields["reason"] = "timeout"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		fields["reason"] = "file_descriptor_limit"
	case errors.Is(err, syscall.ECONNREFUSED):
		fields["reason"] = "connection_refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		fields["reason"] = "connection_reset"
	case errors.Is(err, os.ErrNotExist):
		fields["reason"] = "not_found"
	case errors.Is(err, os.ErrPermission):
		fields["reason"] = "permission_denied"
	case errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed):
		fields["reason"] = "connection_closed"
	case errors.As(err, &syntaxErr), errors.As(err, &typeErr):
		fields["reason"] = "invalid_json"
	case err != nil:
		fields["error_type"] = fmt.Sprintf("%T", err)
	}
	return fields
}
