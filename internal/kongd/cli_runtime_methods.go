//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
)

func (s *Server) dispatchCLIRuntimeMethod(ctx context.Context, _ *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "runtime service unavailable")
	}

	switch method {
	case "kong.cli.status":
		return marshalResp(s.agent.KongCLIStatus(ctx))

	case "kong.cli.install":
		st, err := s.agent.InstallKongCLI(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "kong.cli.uninstall":
		st, err := s.agent.UninstallKongCLI(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "kong.cli.add_to_path":
		st, err := s.agent.AddKongCLIToPath(ctx)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.list":
		return marshalResp(s.agent.ExternalCLIRuntimesStatus(ctx))

	case "cli.runtime.status":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.ExternalCLIBinaryStatus(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.configure":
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
		drv := strings.TrimSpace(in.Driver)
		if drv == "" || drv == "*" {
			pol := in.UpdatePolicy
			if pol == "" {
				pol = in.Config.UpdatePolicy
			}
			hrs := in.CheckIntervalHours
			if hrs <= 0 {
				hrs = in.Config.CheckIntervalHours
			}
			return marshalResp(s.agent.ConfigureExternalCLISharedPolicy(ctx, pol, hrs))
		}
		st, err := s.agent.ConfigureExternalCLIBinary(ctx, drv, in.Config)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.check_updates":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.CheckExternalCLIBinaryUpdates(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.auto_check":
		return marshalResp(s.agent.MaybeAutoCheckExternalCLIBinaries(ctx, false))

	case "cli.runtime.install":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.StartExternalCLIBinaryInstall(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.update":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.StartExternalCLIBinaryUpdate(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.uninstall":
		var in struct {
			Driver string `json:"driver"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.UninstallCLIRuntime(ctx, in.Driver)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.cancel":
		var in struct {
			Driver      string `json:"driver"`
			OperationID string `json:"operation_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		st, err := s.agent.CancelExternalCLIBinaryOp(ctx, in.Driver, in.OperationID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(st)

	case "cli.runtime.models":
		var in struct {
			Driver  string `json:"driver"`
			Refresh bool   `json:"refresh"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		models, err := s.agent.ExternalEngineModels(ctx, in.Driver, in.Refresh)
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

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown cli runtime method: "+method)
	}
}
