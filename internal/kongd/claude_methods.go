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
		return marshalResp(s.agent.ClaudeStatus(ctx))

	case "claude.refresh":
		var in struct {
			Force bool `json:"force"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.RefreshClaudeStatus(ctx, in.Force)
		if err != nil {
			// Return latest status snapshot even when probe fails so callers can render the error.
			if st.Installed {
				return marshalResp(st)
			}
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.models.refresh":
		st, err := s.agent.RefreshClaudeModels(ctx)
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
		st, err := s.agent.StartClaudeLogin(ctx)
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
		st, err := s.agent.LogoutClaude(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "claude.session.sync_external":
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		imported, snap, err := s.agent.SyncExternalClaudeThreads(ctx, in.ProjectID, in.IncludeArchived)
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
