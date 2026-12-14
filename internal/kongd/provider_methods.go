//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"

	"kong/internal/kongproto"
)

func (s *Server) dispatchProviderMethod(ctx context.Context, _ *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "runtime service unavailable")
	}
	switch {
	case strings.HasPrefix(method, "provider.binary."):
		return s.dispatchProviderBinaryMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.auth."):
		return s.dispatchProviderAuthMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.external_sessions."),
		strings.HasPrefix(method, "provider.instances."):
		return s.dispatchProviderExternalAndInstanceMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.hooks."):
		return s.dispatchProviderHooksMethod(ctx, method, payload)
	case strings.HasPrefix(method, "provider.mcp."),
		method == "provider.task.stop":
		return s.dispatchProviderSessionControlMethod(ctx, method, payload)
	default:
		return s.dispatchProviderStatusMethod(ctx, method, payload)
	}
}

func (s *Server) dispatchProviderStatusMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.status":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Cached     bool   `json:"cached"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderStatus(ctx, in.Driver, agentproto.ProviderStatusOptions{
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderRefreshStatus(ctx, in.Driver, agentproto.ProviderStatusOptions{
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		models, err := s.agent.ProviderModels(ctx, in.Driver, in.InstanceID, in.Refresh)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(struct {
			Driver string                   `json:"driver"`
			Models []agentproto.ModelOption `json:"models"`
		}{
			Driver: agentproto.NormalizeEngine(in.Driver),
			Models: models,
		})

	case "provider.runtime_mode_limits":
		var in struct {
			Driver     string `json:"driver"`
			InstanceID string `json:"instance_id"`
			Cwd        string `json:"cwd"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		resp, err := s.agent.ProviderRuntimeModeLimits(ctx, in.Driver, in.InstanceID, in.Cwd)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}

func (s *Server) dispatchProviderBinaryMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.binary.list":
		return marshalResp(s.agent.ProviderBinaryList(ctx))

	case "provider.binary.status":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryStatus(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "provider.binary.configure":
		var in struct {
			Driver             string                          `json:"driver"`
			Config             agentproto.ProviderBinaryConfig `json:"config"`
			UpdatePolicy       string                          `json:"update_policy"`
			CheckIntervalHours float64                         `json:"check_interval_hours"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
			agentproto.ProviderInstallOptions
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryInstall(ctx, in.Driver, in.ProviderInstallOptions)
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderBinaryUninstall(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider binary method: "+method)
	}
}

func (s *Server) dispatchProviderAuthMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.runtime.restart":
		var in struct {
			Driver string `json:"driver"`
			Force  bool   `json:"force"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		resp, err := s.agent.ProviderRestartRuntime(ctx, in.Driver, in.Force)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(resp)

	case "provider.auth.configure":
		var in struct {
			Driver string          `json:"driver"`
			Config json.RawMessage `json:"config"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderAuthLogout(ctx, in.Driver, in.InstanceID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider auth method: "+method)
	}
}

func (s *Server) dispatchProviderExternalAndInstanceMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.external_sessions.list":
		var in struct {
			Driver          string `json:"driver"`
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ProviderInstancesSelect(ctx, in.Driver, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}

func (s *Server) dispatchProviderSessionControlMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.mcp.reconnect":
		var in struct {
			Driver     string `json:"driver"`
			SessionID  string `json:"session_id"`
			ServerName string `json:"server_name"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		if err := s.agent.ProviderTaskStop(ctx, in.Driver, in.SessionID, in.TaskID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}

func (s *Server) dispatchProviderHooksMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "provider.hooks.list":
		var in struct {
			Driver    string   `json:"driver"`
			SessionID string   `json:"session_id"`
			Cwds      []string `json:"cwds"`
			ThreadID  string   `json:"thread_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.agent.ProviderHooksList(ctx, in.Driver, in.SessionID, in.Cwds, in.ThreadID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "provider.hooks.trust":
		var in struct {
			Driver    string                       `json:"driver"`
			SessionID string                       `json:"session_id"`
			Cwds      []string                     `json:"cwds"`
			ThreadID  string                       `json:"thread_id"`
			Targets   []agentproto.HookTrustTarget `json:"targets"`
			Keys      []string                     `json:"keys"`
			All       bool                         `json:"all"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		targets := in.Targets
		if len(targets) == 0 && len(in.Keys) > 0 {
			targets = make([]agentproto.HookTrustTarget, 0, len(in.Keys))
			for _, k := range in.Keys {
				if trimmed := strings.TrimSpace(k); trimmed != "" {
					targets = append(targets, agentproto.HookTrustTarget{Key: trimmed})
				}
			}
		}
		res, err := s.agent.ProviderHooksTrust(ctx, in.Driver, in.SessionID, in.Cwds, in.ThreadID, targets, in.All)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "provider.hooks.set_enabled":
		var in struct {
			Driver    string   `json:"driver"`
			SessionID string   `json:"session_id"`
			Cwds      []string `json:"cwds"`
			ThreadID  string   `json:"thread_id"`
			Key       string   `json:"key"`
			Enabled   bool     `json:"enabled"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.agent.ProviderHooksSetEnabled(ctx, in.Driver, in.SessionID, in.Cwds, in.ThreadID, in.Key, in.Enabled)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown provider method: "+method)
	}
}
