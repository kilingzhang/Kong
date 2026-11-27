//go:build !ios && !android

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"net/url"
	"strings"
	"time"
)

func isClaudeToolResultContentError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return false
	}
	switch obj.Type {
	case "advisor_tool_result_error",
		"bash_code_execution_tool_result_error",
		"code_execution_tool_result_error",
		"text_editor_code_execution_tool_result_error",
		"tool_search_tool_result_error",
		"web_fetch_tool_result_error",
		"web_search_tool_result_error":
		return true
	default:
		return false
	}
}

// MCPServerStatusEntry aliases agentsvc.ClaudeMCPServerStatus for backwards compatibility.
type MCPServerStatusEntry = agentsvc.ClaudeMCPServerStatus

// MCPServerStatus queries Claude Code's `mcp_server_status` control request on the active process.
func (s *Session) MCPServerStatus(ctx context.Context) ([]agentsvc.ClaudeMCPServerStatus, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeMCPServerStatus,
	})
	if err != nil {
		return nil, err
	}
	var out []agentsvc.ClaudeMCPServerStatus
	if json.Unmarshal(raw, &out) == nil {
		return out, nil
	}
	var wrapped struct {
		Servers []agentsvc.ClaudeMCPServerStatus `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		return wrapped.Servers, nil
	}
	return nil, nil
}

func isClaudeExternalAuthCandidate(name, scope string) bool {
	n := strings.TrimSpace(name)
	if n == "" || strings.EqualFold(n, "kong") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(scope), "claudeai") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(n), "claude.ai ") {
		return false
	}
	return true
}

// checkExternalMCPAuthAsync inspects external MCP servers (matching T3 Code announceMcpSignIns),
// skipping claude.ai connectors, keeping checkMCPSignIns armed while any server stays `pending`,
// and emitting a one-time `mcp_auth_required` event per server reporting `needs-auth`.
func (s *Session) checkExternalMCPAuthAsync(proc *liveClaudeProcess) {
	if proc == nil || !proc.Alive() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := proc.sendControlRequest(ctx, map[string]any{
		"subtype": ControlSubtypeMCPServerStatus,
	})
	if err != nil || len(raw) == 0 {
		return
	}
	var servers []agentsvc.ClaudeMCPServerStatus
	if json.Unmarshal(raw, &servers) != nil {
		var wrapped struct {
			Servers []agentsvc.ClaudeMCPServerStatus `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &wrapped) != nil {
			return
		}
		servers = wrapped.Servers
	}
	s.mu.Lock()
	nativeID := s.nativeThreadID
	instID := s.providerInstanceID
	scopeKey := nativeID
	if scopeKey == "" {
		scopeKey = s.sessionID
	}
	anyPending := false
	var toNotify []string
	var toClear []string
	for _, srv := range servers {
		if !isClaudeExternalAuthCandidate(srv.Name, srv.Scope) {
			continue
		}
		name := strings.TrimSpace(srv.Name)
		st := strings.ToLower(strings.TrimSpace(srv.Status))
		if st == "pending" {
			anyPending = true
		}
		if st == "connected" && name != "" {
			toClear = append(toClear, name)
		}
		if st == "needs-auth" && name != "" {
			toNotify = append(toNotify, name)
		}
	}
	s.mcp.checkMCPSignIns = anyPending
	s.mu.Unlock()
	if s.driver != nil {
		for _, name := range toClear {
			s.driver.clearMCPAuthAnnounced(instID, scopeKey, name)
		}
	}
	for _, name := range toNotify {
		if s.driver != nil && !s.driver.markMCPAuthAnnounced(instID, scopeKey, name) {
			continue
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "mcp_auth_required",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			Text:      name,
		})
	}
}

func (s *Session) runningBackgroundTaskCountLocked() int {
	return len(s.tasks.activeBgTasks)
}

// RunningBackgroundTaskCount reports how many genuinely backgrounded commands, subagents,
// monitors, or scheduled wakeups are currently tracked on this Claude process.
func (s *Session) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runningBackgroundTaskCountLocked()
}

// HasRunningBackgroundTasks reports whether this Claude process currently has background
// agents or shell tasks running that would be terminated by a process restart.
func (s *Session) HasRunningBackgroundTasks() bool {
	return s.RunningBackgroundTaskCount() > 0
}

// StopTask sends a `stop_task` control request to cancel a single background task or subagent
// without interrupting the rest of the Claude session, awaiting task_notification confirmation
// up to 2s (matching T3 Code ClaudeAdapterV2 stopSubagent).
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return errors.New("task_id is required")
	}
	s.mu.Lock()
	proc := s.proc
	nativeID := s.nativeThreadID
	if proc == nil || !proc.Alive() {
		s.mu.Unlock()
		return errors.New("claude session is not running")
	}
	// Resolve tool_use_id -> real task_id when invoked from a UI step/subagent row.
	if mapped := strings.TrimSpace(s.tasks.toolUseToTaskID[tid]); mapped != "" {
		tid = mapped
	} else {
		for knownTaskID, knownToolUseID := range s.tasks.inFlightSubagents {
			if knownToolUseID == tid {
				tid = knownTaskID
				break
			}
		}
	}
	waiter := make(chan struct{})
	if s.tasks.stopTaskWaiters == nil {
		s.tasks.stopTaskWaiters = make(map[string]chan struct{})
	}
	s.tasks.stopTaskWaiters[tid] = waiter
	if sub := s.tasks.subagents[tid]; sub != nil {
		sub.stopRequestedAtMs = time.Now().UnixMilli()
	}
	s.mu.Unlock()

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeStopTask,
		"task_id": tid,
	})
	if err != nil {
		s.mu.Lock()
		if s.tasks.stopTaskWaiters[tid] == waiter {
			delete(s.tasks.stopTaskWaiters, tid)
		}
		if sub := s.tasks.subagents[tid]; sub != nil {
			sub.stopRequestedAtMs = 0
		}
		s.mu.Unlock()
		return err
	}
	select {
	case <-waiter:
		return nil
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	s.stopTaskTail("task:" + tid)
	s.mu.Lock()
	if s.tasks.stopTaskWaiters[tid] == waiter {
		delete(s.tasks.stopTaskWaiters, tid)
	}
	prevBgCount := s.runningBackgroundTaskCountLocked()
	delete(s.tasks.activeBgTasks, tid)
	delete(s.tasks.inFlightSubagents, tid)
	for tuID, mappedTaskID := range s.tasks.toolUseToTaskID {
		if mappedTaskID == tid {
			delete(s.tasks.toolUseToTaskID, tuID)
		}
	}
	delete(s.tasks.monitorTasks, tid)
	delete(s.tasks.scheduledWakeups, tid)
	nextBgCount := s.runningBackgroundTaskCountLocked()
	hasActiveSub := s.tasks.subagents[tid] != nil && agentsvc.IsSubagentActiveStatus(s.tasks.subagents[tid].status)
	s.mu.Unlock()
	if hasActiveSub {
		s.onClaudeTaskNotificationSubagent(claudeTaskNotificationInput{
			TaskID:    tid,
			RawStatus: "stopped",
			NativeID:  nativeID,
		})
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: nextBgCount,
		})
	}
	return nil
}

// AuthenticateMCPServer starts OAuth sign-in for an external MCP server configured in Claude Code.
func (s *Session) AuthenticateMCPServer(ctx context.Context, serverName string) (authURL string, err error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return "", errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeMCPAuthenticate,
		"serverName": strings.TrimSpace(serverName),
	})
	if err != nil {
		return "", err
	}
	var reply struct {
		AuthURL            string `json:"authUrl"`
		RequiresUserAction *bool  `json:"requiresUserAction"`
	}
	_ = json.Unmarshal(raw, &reply)
	if reply.RequiresUserAction != nil && !*reply.RequiresUserAction {
		return "", nil
	}
	return strings.TrimSpace(reply.AuthURL), nil
}

// ReconnectMCPServer asks Claude Code to reconnect an external MCP server (required after OAuth callback).
func (s *Session) ReconnectMCPServer(ctx context.Context, serverName string) error {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeReconnectMCPServer,
		"serverName": strings.TrimSpace(serverName),
	})
	return err
}

// ReadMCPResource invokes Claude Code's MCP Apps `mcp_read_resource` control request (`ui://` resources).
func (s *Session) ReadMCPResource(ctx context.Context, serverName, uri string) (json.RawMessage, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeMCPReadResource,
		"serverName": strings.TrimSpace(serverName),
		"uri":        strings.TrimSpace(uri),
	})
}

// CallMCPTool invokes Claude Code's MCP Apps `mcp_call` control request with `result_not_for_model: true`.
func (s *Session) CallMCPTool(ctx context.Context, serverName, toolName string, arguments map[string]any) (json.RawMessage, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	return proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":              ControlSubtypeMCPCall,
		"serverName":           strings.TrimSpace(serverName),
		"toolName":             strings.TrimSpace(toolName),
		"arguments":            arguments,
		"result_not_for_model": true,
	})
}

// SubmitMCPOAuthCallback validates the pasted OAuth callback URL, skips if already connected,
// forwards the callback URL to Claude Code, and explicitly reconnects the MCP server (matching T3 Code #39921).
func (s *Session) SubmitMCPOAuthCallback(ctx context.Context, serverName, callbackURL string) error {
	name := strings.TrimSpace(serverName)
	rawURL := strings.TrimSpace(callbackURL)
	if name == "" {
		return errors.New("serverName is required")
	}
	parsed, pErr := url.Parse(rawURL)
	if pErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("callback URL must be a valid http(s) URL")
	}

	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}

	// Short-circuit if the server already connected before user submitted the callback URL.
	if statuses, stErr := s.MCPServerStatus(ctx); stErr == nil {
		for _, st := range statuses {
			if strings.EqualFold(strings.TrimSpace(st.Name), name) && strings.EqualFold(strings.TrimSpace(st.Status), "connected") {
				return nil
			}
		}
	}

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":     ControlSubtypeMCPOAuthCallbackURL,
		"serverName":  name,
		"callbackUrl": parsed.String(),
	}); err != nil {
		return err
	}
	// Claude CLI does not auto-reconnect after receiving a pasted OAuth callback URL.
	if reconnErr := s.ReconnectMCPServer(ctx, name); reconnErr != nil && !isUnsupportedControlSubtypeErr(reconnErr) {
		return reconnErr
	}
	return nil
}

// ListPermissionRules queries Claude Code's read-only `list_permission_rules` control request
// on the active process, decoding real CLI `{"state":{"rules":[...],"errors":[...]}}` as well
// as flat/wrapped test forms (matching T3 Code ClaudeAdapterV2:1062-1075, 2161-2173).
func (s *Session) ListPermissionRules(ctx context.Context) ([]agentsvc.ClaudePermissionRule, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeListPermissionRules,
	})
	if err != nil {
		return nil, err
	}
	type rawRule struct {
		Rule        string `json:"rule"`
		RuleText    string `json:"ruleContent"`
		Behavior    string `json:"behavior"`
		Source      string `json:"source"`
		ToolName    string `json:"toolName"`
		ToolNameSnk string `json:"tool_name"`
		NotInEffect bool   `json:"notInEffect"`
	}
	convertRules := func(items []rawRule) []agentsvc.ClaudePermissionRule {
		out := make([]agentsvc.ClaudePermissionRule, 0, len(items))
		for _, r := range items {
			ruleStr := strings.TrimSpace(r.Rule)
			if ruleStr == "" {
				ruleStr = strings.TrimSpace(r.RuleText)
			}
			toolName := strings.TrimSpace(r.ToolName)
			if toolName == "" {
				toolName = strings.TrimSpace(r.ToolNameSnk)
			}
			if ruleStr == "" && toolName == "" {
				continue
			}
			out = append(out, agentsvc.ClaudePermissionRule{
				Rule:        ruleStr,
				Behavior:    strings.TrimSpace(r.Behavior),
				Source:      strings.TrimSpace(r.Source),
				ToolName:    toolName,
				NotInEffect: r.NotInEffect,
			})
		}
		return out
	}

	// 1. Real Claude CLI envelope: `{"state": {"rules": [...], "errors": [...]}}`
	var stateWrapped struct {
		State *struct {
			Rules  []rawRule `json:"rules"`
			Errors []any     `json:"errors"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &stateWrapped) == nil && stateWrapped.State != nil {
		if len(stateWrapped.State.Errors) > 0 {
			return nil, fmt.Errorf("claude list_permission_rules reported %d settings error(s)", len(stateWrapped.State.Errors))
		}
		return convertRules(stateWrapped.State.Rules), nil
	}

	// 2. Direct array `[...]`
	var direct []rawRule
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return convertRules(direct), nil
	}

	// 3. Top-level `{"rules": [...]}`
	var wrapped struct {
		Rules []rawRule `json:"rules"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		return convertRules(wrapped.Rules), nil
	}
	return nil, nil
}
