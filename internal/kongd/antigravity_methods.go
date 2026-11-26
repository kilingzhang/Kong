//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/agentsvc"
)

func (s *Server) dispatchAntigravityMethod(ctx context.Context, _ *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "runtime service unavailable")
	}

	switch method {
	case "antigravity.status":
		return marshalResp(s.agent.AntigravityStatus(ctx))

	case "antigravity.auth.configure":
		var in agentsvc.AntigravityAuthConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ConfigureAntigravityAuth(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.auth.login":
		st, err := s.agent.StartAntigravityLogin(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.auth.callback":
		var in struct {
			CallbackURL string `json:"callback_url"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.SubmitAntigravityAuthCallback(ctx, in.CallbackURL)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.auth.cancel":
		st, err := s.agent.CancelAntigravityLogin(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.auth.logout":
		st, err := s.agent.LogoutAntigravity(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.models.refresh":
		st, err := s.agent.RefreshAntigravityModels(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.session.list_external":
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		threads, err := s.agent.ListExternalAntigravityThreads(ctx, in.ProjectID, in.IncludeArchived)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"threads": threads,
		})

	case "antigravity.session.sync_external":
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
		imported, snap, err := s.agent.SyncExternalAntigravityThreadsSelected(ctx, in.ProjectID, in.IncludeArchived, in.ThreadIDs)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"imported": imported,
			"index":    snap,
		})

	case "antigravity.binary.status":
		return marshalResp(s.agent.AntigravityBinaryStatus(ctx))

	case "antigravity.binary.configure":
		var in agentsvc.CodexBinaryConfig
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ConfigureAntigravityBinary(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.check_updates":
		st, err := s.agent.CheckAntigravityBinaryUpdates(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.auto_check":
		st, err := s.agent.MaybeAutoCheckAntigravityBinary(ctx, false)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.install":
		var in agentsvc.CodexInstallOptions
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.StartAntigravityBinaryInstall(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.cancel":
		var in struct {
			OperationID string `json:"operation_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.CancelAntigravityBinaryInstall(ctx, in.OperationID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.update":
		st, err := s.agent.StartAntigravityBinaryUpdate(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "antigravity.binary.uninstall":
		st, err := s.agent.UninstallCLIRuntime(ctx, agentsvc.EngineAntigravity)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown antigravity method: "+method)
	}
}
