//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"os"
	"slices"
	"strings"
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
		if !cl.connected() || cl.Info == nil || cl.Info.Kind != "app" || !slices.Contains(cl.Info.Actions, "open_main_window") {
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

func (s *Server) logRequestFailure(caller *clientState, p kongproto.Principal, req rpcRequest, stage, code string, status int) {
	// Routine file-existence probes via fs.read returning 404 not_found are
	// expected control-flow misses rather than RPC transport failures.
	if req.Method == "fs.read" && code == kongproto.ErrCodeNotFound && status == 404 {
		return
	}
	fields := map[string]any{
		"stage":     stage,
		"method":    kongrpc.ControlDiagnosticIdentifier(req.Method),
		"code":      kongrpc.ControlDiagnosticErrorCode(code),
		"transport": p.Transport,
	}
	if caller != nil {
		fields["client_id"] = kongrpc.ControlDiagnosticIdentifier(caller.ID)
	}
	if status != 0 {
		fields["status"] = status
	}
	if req.Budget > 0 {
		fields["budget_ms"] = req.Budget.Milliseconds()
	}
	if !req.admittedAt.IsZero() {
		fields["duration_ms"] = time.Since(req.admittedAt).Milliseconds()
	}
	s.logDiagnostic("control_rpc", "request_failed", fields)
}

// timedMethods are the ones a user waits for after a click, and rare enough to
// log every time. turn.start_timing says where the time of a turn went.
var timedMethods = []string{
	"agent.session.create", "agent.session.fork", "agent.turn.start",
	"agent.session.rollback.preview", "agent.session.rollback.apply", "agent.session.rollback.undo",
}

func (s *Server) logRequestTiming(caller *clientState, p kongproto.Principal, req rpcRequest, replyBytes int) {
	if !slices.Contains(timedMethods, req.Method) {
		return
	}
	fields := map[string]any{
		"method":      req.Method,
		"transport":   p.Transport,
		"duration_ms": time.Since(req.admittedAt).Milliseconds(),
		"reply_bytes": replyBytes,
	}
	if caller != nil {
		fields["client_id"] = kongrpc.ControlDiagnosticIdentifier(caller.ID)
	}
	s.logDiagnostic("control_rpc", "request_timing", fields)
}

func controlConnectionFields(p kongproto.Principal, stage, reason string) map[string]any {
	return map[string]any{
		"stage":     stage,
		"reason":    reason,
		"transport": p.Transport,
		"admission": p.Admission,
	}
}

func (s *Server) logAdmissionFailure(p kongproto.Principal, stage, reason string, status int) {
	fields := controlConnectionFields(p, stage, reason)
	if status != 0 {
		fields["status"] = status
	}
	s.logDiagnostic("control_rpc", "connection_failed", fields)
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
