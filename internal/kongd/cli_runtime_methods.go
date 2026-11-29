//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongrpc"
)

func (s *Server) dispatchCLIRuntimeMethod(ctx context.Context, _ *controlConn, method string, _ json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	if s.agent == nil {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, "runtime service unavailable")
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

	default:
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeMethodNotFound, 404, "unknown kong cli method: "+method)
	}
}
