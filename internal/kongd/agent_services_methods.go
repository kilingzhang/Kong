//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"strings"
)

func (s *Server) dispatchAgentServicesMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	switch method {
	case "agent.services.list":
		var in kongrpc.SessionServicesListInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		return marshalResp(kongrpc.SessionServicesListOutput{Services: s.agent.ListSessionServices(in.SessionID)})

	case "agent.services.stop":
		var in kongrpc.SessionServiceStopInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.Service) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and service are required")
		}
		service, err := s.agent.StopSessionService(ctx, in.SessionID, in.Service)
		if err != nil {
			return nil, mapSessionServiceError(err)
		}
		return marshalResp(kongrpc.SessionServiceStopOutput{Service: service})

	case "agent.services.logs":
		var in kongrpc.SessionServiceLogsInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.Service) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and service are required")
		}
		logText, truncated, err := s.agent.SessionServiceLogs(in.SessionID, in.Service, in.Tail)
		if err != nil {
			return nil, mapSessionServiceError(err)
		}
		return marshalResp(kongrpc.SessionServiceLogsOutput{Log: logText, Truncated: truncated})
	}
	return nil, errAgentMethodUnhandled
}

func mapSessionServiceError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, agentsvc.ErrSessionServiceUnavailable):
		return kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	case errors.Is(err, agentsvc.ErrSessionNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}
