//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
)

func (s *Server) dispatchProviderMethod(ctx context.Context, _ *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "runtime service unavailable")
	}
	switch {
	case strings.HasPrefix(method, "provider.binary."):
		return s.dispatchProviderBinaryMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.auth."):
		return s.dispatchProviderAuthMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.external_sessions."),
		strings.HasPrefix(method, "provider.instances."):
		return s.dispatchProviderExternalAndInstanceMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.mcp."),
		method == "provider.task.stop",
		method == "provider.permissions.list",
		method == "provider.text.generate":
		return s.dispatchProviderSessionControlMethod(ctx, method, payload)
	default:
		return s.dispatchProviderStatusMethod(ctx, method, payload)
	}
}

func (s *Server) dispatchProviderStatusMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	switch method {
	case "provider.status":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Cached     bool   `json:"cached"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderStatus(ctx, in.Driver, agentsvc.ProviderStatusOptions{
			InstanceID: in.InstanceID,
			Cached:     in.Cached,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.refresh":
		var in struct {
			Driver        string `json:"driver"`
			InstanceID    string `json:"instance_id"`
			Force         bool   `json:"force"`
			RefreshModels bool   `json:"refresh_models"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderRefreshStatus(ctx, in.Driver, agentsvc.ProviderStatusOptions{
			InstanceID:    in.InstanceID,
			Force:         in.Force,
			RefreshModels: in.RefreshModels,
		})
		if err != nil {
			if st.Installed {
				return marshalResp(st)
			}
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.configure":
		var in struct {
			Driver string          `json:"driver"`
			Config json.RawMessage `json:"config"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		rawCfg := in.Config
		if len(rawCfg) == 0 {
			rawCfg = payload
		}
		st, err := s.agent.ProviderConfigure(ctx, in.Driver, rawCfg)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.models.list":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Refresh    bool   `json:"refresh"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		models, err := s.agent.ProviderModels(ctx, in.Driver, in.InstanceID, in.Refresh)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(struct {
			Driver string                 `json:"driver"`
			Models []agentsvc.ModelOption `json:"models"`
		}{
			Driver: agentsvc.NormalizeEngine(in.Driver),
			Models: models,
		})

	case "provider.skills.list":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Cwd        string `json:"cwd"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		skills, err := s.agent.ProviderSkills(ctx, in.Driver, in.InstanceID, in.Cwd)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"skills": skills})

	case "provider.runtime_mode_limits":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Cwd        string `json:"cwd"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		resp, err := s.agent.ProviderRuntimeModeLimits(ctx, in.Driver, in.InstanceID, in.Cwd)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}

func (s *Server) dispatchProviderBinaryMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	switch method {
	case "provider.binary.list":
		return marshalResp(s.agent.ProviderBinaryList(ctx))

	case "provider.binary.status":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryStatus(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.configure":
		var in struct {
			Driver             string                     `json:"driver"`
			Config             agentsvc.CodexBinaryConfig `json:"config"`
			UpdatePolicy       string                     `json:"update_policy"`
			CheckIntervalHours float64                    `json:"check_interval_hours"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.agent.ProviderBinaryConfigure(ctx, in.Driver, in.Config, in.UpdatePolicy, in.CheckIntervalHours)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "provider.binary.check_updates":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryCheckUpdates(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.auto_check":
		var in struct {
			Driver string `json:"driver"`
			Force  bool   `json:"force"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.agent.ProviderBinaryAutoCheck(ctx, in.Driver, in.Force)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "provider.binary.install":
		var in struct {
			Driver string `json:"driver"`
			agentsvc.CodexInstallOptions
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryInstall(ctx, in.Driver, in.CodexInstallOptions)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.update":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryUpdate(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.cancel":
		var in struct {
			Driver      string `json:"driver"`
			OperationID string `json:"operation_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryCancel(ctx, in.Driver, in.OperationID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.uninstall":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryUninstall(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown provider binary method: "+method)
	}
}

func (s *Server) dispatchProviderAuthMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	switch method {
	case "provider.auth.configure":
		var in struct {
			Driver string          `json:"driver"`
			Config json.RawMessage `json:"config"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		rawCfg := in.Config
		if len(rawCfg) == 0 {
			rawCfg = payload
		}
		st, err := s.agent.ProviderAuthConfigure(ctx, in.Driver, rawCfg)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.auth.login":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderAuthLogin(ctx, in.Driver, in.InstanceID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.auth.callback":
		var in struct {
			Driver      string `json:"driver"`
			CallbackURL string `json:"callback_url"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderAuthCallback(ctx, in.Driver, in.CallbackURL)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.auth.cancel":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderAuthCancel(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.auth.logout":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderAuthLogout(ctx, in.Driver, in.InstanceID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown provider auth method: "+method)
	}
}

func (s *Server) dispatchProviderExternalAndInstanceMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	switch method {
	case "provider.external_sessions.list":
		var in struct {
			Driver          string `json:"driver"`
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		threads, err := s.agent.ProviderExternalSessionsList(ctx, in.Driver, in.ProjectID, in.IncludeArchived)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"threads": threads})

	case "provider.external_sessions.sync":
		var in struct {
			Driver          string   `json:"driver"`
			ProjectID       string   `json:"project_id"`
			IncludeArchived bool     `json:"include_archived"`
			ThreadIDs       []string `json:"thread_ids"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		imported, snap, err := s.agent.ProviderExternalSessionsSync(ctx, in.Driver, in.ProjectID, in.IncludeArchived, in.ThreadIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"imported": imported,
			"index":    snap,
		})

	case "provider.instances.upsert":
		var in struct {
			Driver   string          `json:"driver"`
			Instance json.RawMessage `json:"instance"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		rawInst := in.Instance
		if len(rawInst) == 0 {
			rawInst = payload
		}
		st, err := s.agent.ProviderInstancesUpsert(ctx, in.Driver, rawInst)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.instances.remove":
		var in struct {
			Driver string `json:"driver"`
			ID     string `json:"id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderInstancesRemove(ctx, in.Driver, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.instances.select":
		var in struct {
			Driver string `json:"driver"`
			ID     string `json:"id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderInstancesSelect(ctx, in.Driver, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}

func (s *Server) dispatchProviderSessionControlMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	switch method {
	case "provider.mcp.status":
		var in struct {
			Driver    string `json:"driver"`
			SessionID string `json:"session_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		servers, err := s.agent.ProviderMCPStatus(ctx, in.Driver, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"servers": servers})

	case "provider.mcp.reconnect":
		var in struct {
			Driver     string `json:"driver"`
			SessionID  string `json:"session_id"`
			ServerName string `json:"server_name"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.ProviderMCPReconnect(ctx, in.Driver, in.SessionID, in.ServerName); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "provider.mcp.authenticate":
		var in struct {
			Driver     string `json:"driver"`
			SessionID  string `json:"session_id"`
			ServerName string `json:"server_name"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		authURL, err := s.agent.ProviderMCPAuthenticate(ctx, in.Driver, in.SessionID, in.ServerName)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"auth_url": authURL})

	case "provider.mcp.oauth_callback":
		var in struct {
			Driver      string `json:"driver"`
			SessionID   string `json:"session_id"`
			ServerName  string `json:"server_name"`
			CallbackURL string `json:"callback_url"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.ProviderMCPOAuthCallback(ctx, in.Driver, in.SessionID, in.ServerName, in.CallbackURL); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "provider.task.stop":
		var in struct {
			Driver    string `json:"driver"`
			SessionID string `json:"session_id"`
			TaskID    string `json:"task_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.ProviderTaskStop(ctx, in.Driver, in.SessionID, in.TaskID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "provider.permissions.list":
		var in struct {
			Driver    string `json:"driver"`
			SessionID string `json:"session_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		rules, err := s.agent.ProviderPermissionsList(ctx, in.Driver, in.SessionID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"rules": rules})

	case "provider.text.generate":
		var in struct {
			Driver string `json:"driver"`
			agentsvc.ProviderTextGenRequest
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if strings.TrimSpace(in.Driver) == "" {
			in.Driver = agentsvc.EngineClaude
		}
		res, err := s.agent.ProviderTextGenerate(ctx, in.Driver, in.ProviderTextGenRequest)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}
