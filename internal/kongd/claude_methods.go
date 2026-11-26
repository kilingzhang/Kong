//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/agentsvc"
)

func (s *Server) dispatchClaudeMethod(ctx context.Context, _ *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "runtime service unavailable")
	}

	switch method {
	case "claude.status":
		var in struct {
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if in.InstanceID != "" {
			return marshalResp(s.agent.ClaudeStatusForInstance(ctx, in.InstanceID))
		}
		return marshalResp(s.agent.ClaudeStatus(ctx))

	case "claude.refresh":
		var in struct {
			Force      bool   `json:"force"`
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		var (
			st  agentsvc.ClaudeStatus
			err error
		)
		if in.InstanceID != "" {
			st, err = s.agent.RefreshClaudeStatusForInstance(ctx, in.InstanceID, in.Force)
		} else {
			st, err = s.agent.RefreshClaudeStatus(ctx, in.Force)
		}
		if err != nil {
			// Return latest status snapshot even when probe fails so callers can render the error.
			if st.Installed {
				return marshalResp(st)
			}
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.models.refresh":
		var in struct {
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		var (
			st  agentsvc.ClaudeStatus
			err error
		)
		if in.InstanceID != "" {
			st, err = s.agent.RefreshClaudeStatusForInstance(ctx, in.InstanceID, true)
		} else {
			st, err = s.agent.RefreshClaudeModels(ctx)
		}
		if err != nil {
			if st.Installed {
				return marshalResp(st)
			}
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.configure":
		var in agentsvc.ClaudeConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ConfigureClaude(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.auth.login":
		var in struct {
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.StartClaudeLoginForInstance(ctx, in.InstanceID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.auth.cancel":
		st, err := s.agent.CancelClaudeLogin(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.auth.logout":
		var in struct {
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.LogoutClaudeForInstance(ctx, in.InstanceID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.skills.list":
		var in struct {
			Cwd        string `json:"cwd"`
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		skills, err := s.agent.ListClaudeSkillsForInstance(ctx, in.InstanceID, in.Cwd)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"skills": skills})

	case "claude.session.list_external":
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		threads, err := s.agent.ListExternalClaudeThreads(ctx, in.ProjectID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"threads": threads,
		})

	case "claude.session.sync_external":
		var in struct {
			ProjectID       string   `json:"project_id"`
			IncludeArchived bool     `json:"include_archived"`
			ThreadIDs       []string `json:"thread_ids"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		imported, snap, err := s.agent.SyncExternalClaudeThreadsSelected(ctx, in.ProjectID, in.IncludeArchived, in.ThreadIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"imported": imported,
			"index":    snap,
		})

	case "claude.mcp.status":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		servers, err := s.agent.ClaudeMCPServerStatus(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"servers": servers})

	case "claude.mcp.reconnect":
		var in struct {
			SessionID  string `json:"session_id"`
			ServerName string `json:"server_name"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.ReconnectClaudeMCPServer(ctx, in.SessionID, in.ServerName); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "claude.mcp.authenticate":
		var in struct {
			SessionID  string `json:"session_id"`
			ServerName string `json:"server_name"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		authURL, err := s.agent.AuthenticateClaudeMCPServer(ctx, in.SessionID, in.ServerName)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"auth_url": authURL})

	case "claude.mcp.oauth_callback":
		var in struct {
			SessionID   string `json:"session_id"`
			ServerName  string `json:"server_name"`
			CallbackURL string `json:"callback_url"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.SubmitClaudeMCPOAuthCallback(ctx, in.SessionID, in.ServerName, in.CallbackURL); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "claude.task.stop":
		var in struct {
			SessionID string `json:"session_id"`
			TaskID    string `json:"task_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.StopClaudeTask(ctx, in.SessionID, in.TaskID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "claude.permissions.list":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		rules, err := s.agent.ClaudePermissionRules(ctx, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"rules": rules})

	case "claude.instances.upsert":
		var in agentsvc.ClaudeAccountInstance
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.UpsertClaudeInstance(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.instances.remove":
		var in struct {
			ID string `json:"id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.RemoveClaudeInstance(ctx, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.instances.select":
		var in struct {
			ID string `json:"id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.SelectClaudeInstance(ctx, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.text.generate":
		var in agentsvc.ClaudeTextGenRequest
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.agent.GenerateClaudeText(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown claude method: "+method)
	}
}
