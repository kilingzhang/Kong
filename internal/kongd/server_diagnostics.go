//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"errors"
	"io"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Only the kernel-supplied Unix peer PID identifies a process on this host.
// Other local control clients also default to Kind "app"; the desktop UI
// advertises its window action when it connects.
func (s *Server) localResourceUIPIDs() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pids []int
	for _, cl := range s.clients {
		if cl.ActiveConn == nil || cl.Info == nil || cl.Info.Kind != "app" || !slices.Contains(cl.Info.Actions, "open_main_window") {
			continue
		}
		p := cl.Principal
		if p.Kind == "peer" && p.Transport == "unix" && p.PID != nil && *p.PID > 0 {
			pids = append(pids, *p.PID)
		}
	}
	return pids
}

func (s *Server) logDiagnostic(category, event string, fields map[string]any) {
	logServerDiagnostic(s.logger, category, event, fields)
}

func logServerDiagnostic(logger *log.Logger, category, event string, fields map[string]any) {
	if logger == nil || shouldDropVerboseAgentDiagnostic(category, event, fields) {
		return
	}
	rec := map[string]any{
		"ts":       time.Now().UTC().Format(time.RFC3339Nano),
		"category": category,
		"event":    event,
		"fields":   fields,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	const maxDiagServerLineBytes = 4096
	if len(line) > maxDiagServerLineBytes {
		// Bound long error tails while keeping the record valid JSON.
		shortFields := make(map[string]any, len(fields))
		for key, value := range fields {
			if text, ok := value.(string); ok && len(text) > 512 {
				value = text[:512]
			}
			shortFields[key] = value
		}
		rec["fields"] = shortFields
		rec["fields_truncated"] = true
		line, _ = json.Marshal(rec)
		if len(line) > maxDiagServerLineBytes {
			delete(rec, "fields")
			line, _ = json.Marshal(rec)
		}
	}
	logger.Printf("diag %s", line)
}

func (s *Server) logRequestFailure(cc *controlConn, req controlRequest, stage, reason, code string, status int) {
	// Routine file-existence probes via fs.read returning 404 not_found are
	// expected control-flow misses rather than RPC transport failures.
	if req.Method == "fs.read" && code == kongproto.ErrCodeNotFound && status == 404 {
		return
	}
	fields := map[string]any{
		"stage":        stage,
		"method":       kongrpc.ControlDiagnosticIdentifier(req.Method),
		"request_id":   kongrpc.ControlDiagnosticIdentifier(req.ID),
		"client_id":    cc.diagnosticClientID(),
		"api_revision": cc.rev,
		"code":         kongrpc.ControlDiagnosticErrorCode(code),
	}
	if status != 0 {
		fields["status"] = status
	}
	if reason != "" {
		fields["reason"] = reason
	}
	if !req.admittedAt.IsZero() {
		fields["duration_ms"] = time.Since(req.admittedAt).Milliseconds()
	}
	s.logDiagnostic("control_rpc", "request_failed", fields)
}

func (s *Server) logControlHandshakeFailure(p kongproto.Principal, stage, reason string, status int, closeCode uint16) {
	fields := controlConnectionFields(p, stage, reason, closeCode)
	if status != 0 {
		fields["status"] = status
	}
	s.logDiagnostic("control_rpc", "connection_failed", fields)
}

func (cc *controlConn) logConnectionFailure(stage, reason string, closeCode uint16, pending int) {
	fields := controlConnectionFields(cc.principal, stage, reason, closeCode)
	fields["client_id"] = cc.diagnosticClientID()
	fields["api_revision"] = cc.rev
	fields["inflight_requests"] = pending
	logServerDiagnostic(cc.logger, "control_rpc", "connection_failed", fields)
}

// Report the first failure if concurrent reads and writes lose the same connection.
func (cc *controlConn) logConnectionFailureOnce(stage, reason string, closeCode uint16) {
	cc.mu.Lock()
	pending := len(cc.inflight)
	quietDisconnect := stage == "read" && pending == 0 && cc.backlogBytes == 0 && (reason == "peer_disconnected" || closeCode == kongproto.WSCloseGoingAway)
	if cc.closed || cc.failureReported || quietDisconnect {
		cc.mu.Unlock()
		return
	}
	cc.failureReported = true
	cc.mu.Unlock()
	cc.logConnectionFailure(stage, reason, closeCode, pending)
}

func (cc *controlConn) logReadFailure(err error) {
	if errors.Is(err, net.ErrClosed) {
		return
	}
	reason, closeCode := controlTransportFailure(err)
	cc.logConnectionFailureOnce("read", reason, closeCode)
}

func (cc *controlConn) diagnosticClientID() string {
	if cc.client != nil {
		return cc.client.ID
	}
	return ""
}

func controlConnectionFields(p kongproto.Principal, stage, reason string, closeCode uint16) map[string]any {
	fields := map[string]any{
		"stage":     stage,
		"reason":    reason,
		"transport": p.Transport,
		"admission": p.Admission,
	}
	if closeCode != 0 {
		fields["close_code"] = closeCode
	}
	return fields
}

func controlTransportFailure(err error) (reason string, closeCode uint16) {
	var closeErr *kongrpc.WSCloseError
	var netErr net.Error
	switch {
	case errors.As(err, &closeErr):
		return "websocket_closed", closeErr.Code
	case errors.Is(err, kongrpc.ErrWSFrameTooLarge):
		return "frame_too_large", kongproto.WSCloseMessageTooBig
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout", 0
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "peer_disconnected", 0
	case errors.Is(err, net.ErrClosed):
		return "connection_closed", 0
	default:
		return "transport_error", 0
	}
}

func controlUpgradeFailure(err error) (reason string, status int) {
	// The WebSocket upgrade helper writes fixed HTTP errors for these cases.
	// Hijack and transport errors may include arbitrary endpoint details.
	switch err.Error() {
	case "forbidden websocket origin":
		return "forbidden_origin", http.StatusForbidden
	case "missing websocket upgrade headers":
		return "upgrade_required", http.StatusUpgradeRequired
	case "unsupported websocket version":
		return "unsupported_websocket_version", http.StatusBadRequest
	case "missing Sec-WebSocket-Key":
		return "missing_websocket_key", http.StatusBadRequest
	case "http hijacker unsupported":
		return "hijack_unsupported", http.StatusInternalServerError
	default:
		reason, _ = controlTransportFailure(err)
		return reason, 0
	}
}

// High-frequency non-error agent item progress events inflate server.log on
// multi-hour sessions; allow opting back in via KONG_VERBOSE_AGENT_DIAG=1.
func shouldDropVerboseAgentDiagnostic(category, event string, fields map[string]any) bool {
	if category != "agent" {
		return false
	}
	switch event {
	case "item.started", "item.completed", "sdk.item_completed_raw":
	default:
		return false
	}
	if strings.TrimSpace(os.Getenv("KONG_VERBOSE_AGENT_DIAG")) == "1" {
		return false
	}
	return !hasDiagnosticErrorFields(fields)
}

func hasDiagnosticErrorFields(fields map[string]any) bool {
	for _, key := range []string{"error", "err"} {
		if text, ok := fields[key].(string); ok && strings.TrimSpace(text) != "" {
			return true
		}
		if v, ok := fields[key]; ok && v != nil {
			if _, isStr := v.(string); !isStr {
				return true
			}
		}
	}
	if status, ok := fields["status"].(string); ok {
		s := strings.ToLower(strings.TrimSpace(status))
		if s == "failed" || s == "error" {
			return true
		}
	}
	return false
}
