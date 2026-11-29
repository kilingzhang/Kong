package claude

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

func (s *Session) controlCtx(ctx context.Context, defaultTimeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	t := defaultTimeout
	if t <= 0 {
		t = s.ctrlTimeout
	}
	if t <= 0 {
		t = protocol.DefaultControlTimeout
	}
	return context.WithTimeout(ctx, t)
}

func (s *Session) sendControl(ctx context.Context, defaultTimeout time.Duration, req map[string]any) (json.RawMessage, error) {
	if s == nil || s.conn == nil {
		return nil, errors.New("claude session is not running")
	}
	cctx, cancel := s.controlCtx(ctx, defaultTimeout)
	defer cancel()
	return s.conn.SendControlRequest(cctx, req)
}

// Interrupt sends a `control_request` with subtype `"interrupt"`.
func (s *Session) Interrupt(ctx context.Context) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeInterrupt,
	})
	return err
}

// SetModel hot-switches the active model via `set_model`.
func (s *Session) SetModel(ctx context.Context, model string) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeSetModel,
		"model":   model,
	})
	return err
}

// SetPermissionMode updates the active CLI permission mode via `set_permission_mode`.
func (s *Session) SetPermissionMode(ctx context.Context, mode string) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeSetPermissionMode,
		"mode":    mode,
	})
	return err
}

// ApplyFlagSettings merges settings keys onto the running CLI via `apply_flag_settings`.
func (s *Session) ApplyFlagSettings(ctx context.Context, patch map[string]any) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype":  protocol.ControlSubtypeApplyFlagSettings,
		"settings": patch,
	})
	return err
}

// GetSettings queries effective CLI settings via `get_settings`.
func (s *Session) GetSettings(ctx context.Context) (*protocol.SettingsReadback, error) {
	raw, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeGetSettings,
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var rb protocol.SettingsReadback
	if json.Unmarshal(raw, &rb) != nil {
		return nil, nil
	}
	return &rb, nil
}

// VerifySettingsReadback reads back effective settings via `get_settings` and checks that
// returned non-empty model and effort values match the requested targets.
func (s *Session) VerifySettingsReadback(ctx context.Context, expectedModels []string, expectedEffort string) error {
	var primaryModel string
	for _, m := range expectedModels {
		if strings.TrimSpace(m) != "" {
			primaryModel = strings.TrimSpace(m)
			break
		}
	}
	wantEffort := strings.TrimSpace(expectedEffort)
	if primaryModel == "" && wantEffort == "" {
		return nil
	}
	rb, err := s.GetSettings(ctx)
	if err != nil {
		if protocol.IsUnsupportedControlSubtypeError(err) {
			return nil
		}
		return err
	}
	if rb == nil {
		return nil
	}
	if actualModel := strings.TrimSpace(rb.Effective.Model); actualModel != "" && primaryModel != "" {
		matched := false
		for _, cand := range expectedModels {
			if c := strings.TrimSpace(cand); c != "" && strings.EqualFold(actualModel, c) {
				matched = true
				break
			}
		}
		if !matched {
			return &protocol.SettingsReadbackMismatchError{
				Field:    "model",
				Expected: primaryModel,
				Actual:   actualModel,
			}
		}
	}
	if actualEffort := strings.TrimSpace(rb.Effective.EffortLevel); actualEffort != "" && wantEffort != "" {
		if !strings.EqualFold(actualEffort, wantEffort) {
			return &protocol.SettingsReadbackMismatchError{
				Field:    "effortLevel",
				Expected: wantEffort,
				Actual:   actualEffort,
			}
		}
	}
	return nil
}

// GetUsage queries session quota/usage status via `get_usage`.
func (s *Session) GetUsage(ctx context.Context) (json.RawMessage, error) {
	return s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeGetUsage,
	})
}

// SetMCPServers updates live MCP server registrations using `mcp_set_servers`
// with automatic fallback to `set_mcp_servers` on older CLIs.
func (s *Session) SetMCPServers(ctx context.Context, servers map[string]any) error {
	_, err := s.SetMCPServersWithErrors(ctx, servers)
	return err
}

// SetMCPServersWithErrors registers servers via `mcp_set_servers` (falling back to `set_mcp_servers`)
// and returns sorted server names reporting partial initialization errors in the response payload.
func (s *Session) SetMCPServersWithErrors(ctx context.Context, servers map[string]any) ([]string, error) {
	rawResp, err := s.sendControl(ctx, protocol.DefaultMCPRegistrationTimeout, map[string]any{
		"subtype": protocol.ControlSubtypeMCPSetServers,
		"servers": servers,
	})
	if err != nil && protocol.IsUnsupportedControlSubtypeError(err) {
		rawResp, err = s.sendControl(ctx, protocol.DefaultMCPRegistrationTimeout, map[string]any{
			"subtype": protocol.ControlSubtypeSetMCPServers,
			"servers": servers,
		})
	}
	if err != nil {
		return nil, err
	}
	if len(rawResp) == 0 {
		return nil, nil
	}
	var reply struct {
		Errors map[string]any `json:"errors"`
	}
	if json.Unmarshal(rawResp, &reply) == nil && len(reply.Errors) > 0 {
		failed := make([]string, 0, len(reply.Errors))
		for name := range reply.Errors {
			failed = append(failed, name)
		}
		slices.Sort(failed)
		return failed, nil
	}
	return nil, nil
}

// MCPServerStatus queries connected MCP servers via `mcp_status`.
func (s *Session) MCPServerStatus(ctx context.Context) ([]protocol.MCPServerInfo, error) {
	raw, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeMCPServerStatus,
	})
	if err != nil {
		return nil, err
	}
	var direct []protocol.MCPServerInfo
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return direct, nil
	}
	var wrapped struct {
		MCPServersSnake []protocol.MCPServerInfo `json:"mcp_servers"`
		MCPServersCamel []protocol.MCPServerInfo `json:"mcpServers"`
		Servers         []protocol.MCPServerInfo `json:"servers"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, nil
	}
	switch {
	case len(wrapped.MCPServersSnake) > 0:
		return wrapped.MCPServersSnake, nil
	case len(wrapped.MCPServersCamel) > 0:
		return wrapped.MCPServersCamel, nil
	default:
		return wrapped.Servers, nil
	}
}

// StopTask requests cancellation of a running subagent or background task via `stop_task`.
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype": protocol.ControlSubtypeStopTask,
		"task_id": strings.TrimSpace(taskID),
	})
	return err
}

// BackgroundTasks moves foreground task(s) or subagent `toolUseID` into the background via `background_tasks`.
func (s *Session) BackgroundTasks(ctx context.Context, toolUseID string) error {
	req := map[string]any{
		"subtype": protocol.ControlSubtypeBackgroundTasks,
	}
	if tid := strings.TrimSpace(toolUseID); tid != "" {
		req["tool_use_id"] = tid
	}
	_, err := s.sendControl(ctx, 0, req)
	return err
}

// RenameSession sets the CLI session title via `rename_session`.
func (s *Session) RenameSession(ctx context.Context, title string) error {
	return s.RenameSessionWithSource(ctx, title, "")
}

// RenameSessionWithSource sets the CLI session title via `rename_session` with an optional source tag.
func (s *Session) RenameSessionWithSource(ctx context.Context, title, source string) error {
	req := map[string]any{
		"subtype": protocol.ControlSubtypeRenameSession,
		"title":   title,
	}
	if src := strings.TrimSpace(source); src != "" {
		req["source"] = src
	}
	_, err := s.sendControl(ctx, 0, req)
	return err
}

// AuthenticateMCPServer starts OAuth sign-in for serverName via `mcp_authenticate` and returns
// the authorization URL when user action is required.
func (s *Session) AuthenticateMCPServer(ctx context.Context, serverName string) (string, error) {
	raw, err := s.sendControl(ctx, 0, map[string]any{
		"subtype":    protocol.ControlSubtypeMCPAuthenticate,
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

// ReconnectMCPServer asks Claude CLI to reconnect serverName via `mcp_reconnect`.
func (s *Session) ReconnectMCPServer(ctx context.Context, serverName string) error {
	_, err := s.sendControl(ctx, 0, map[string]any{
		"subtype":    protocol.ControlSubtypeReconnectMCPServer,
		"serverName": strings.TrimSpace(serverName),
	})
	return err
}

// SubmitMCPOAuthCallback validates callbackURL, short-circuits if serverName is already connected,
// delivers `mcp_oauth_callback_url`, and reconnects the server unless unsupported.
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
	if s == nil || !s.Alive() {
		return errors.New("claude session is not running")
	}
	if statuses, stErr := s.MCPServerStatus(ctx); stErr == nil {
		for _, st := range statuses {
			if strings.EqualFold(strings.TrimSpace(st.Name), name) && strings.EqualFold(strings.TrimSpace(st.Status), "connected") {
				return nil
			}
		}
	}
	if _, err := s.sendControl(ctx, 0, map[string]any{
		"subtype":     protocol.ControlSubtypeMCPOAuthCallbackURL,
		"serverName":  name,
		"callbackUrl": parsed.String(),
	}); err != nil {
		return err
	}
	if reconnErr := s.ReconnectMCPServer(ctx, name); reconnErr != nil && !protocol.IsUnsupportedControlSubtypeError(reconnErr) {
		return reconnErr
	}
	return nil
}

// ReadMCPResource invokes `mcp_read_resource` for an MCP App resource URI.
func (s *Session) ReadMCPResource(ctx context.Context, serverName, uri string) (json.RawMessage, error) {
	return s.sendControl(ctx, 20*time.Second, map[string]any{
		"subtype":    protocol.ControlSubtypeMCPReadResource,
		"serverName": strings.TrimSpace(serverName),
		"uri":        strings.TrimSpace(uri),
	})
}

// CallMCPTool invokes `mcp_call` with `result_not_for_model: true`.
func (s *Session) CallMCPTool(ctx context.Context, serverName, toolName string, arguments map[string]any) (json.RawMessage, error) {
	return s.sendControl(ctx, 0, map[string]any{
		"subtype":              protocol.ControlSubtypeMCPCall,
		"serverName":           strings.TrimSpace(serverName),
		"toolName":             strings.TrimSpace(toolName),
		"arguments":            arguments,
		"result_not_for_model": true,
	})
}

// HookCallback delivers a `hook_callback` control request to the running CLI process.
func (s *Session) HookCallback(ctx context.Context, callbackID string, input any) (json.RawMessage, error) {
	req := map[string]any{
		"subtype":     protocol.ControlSubtypeHookCallback,
		"callback_id": strings.TrimSpace(callbackID),
	}
	if input != nil {
		req["input"] = input
	}
	return s.sendControl(ctx, 0, req)
}
