//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

func (s *Server) registerCapabilityMethods() {
	s.RegisterMethod("capability.list", "List registered Kong MCP/CLI capabilities and schemas.", false, func(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Capability listing requires authentication.")
		}
		if s.sched == nil || s.sched.Gateway == nil {
			return agentproto.CapabilityListResult{}, nil
		}
		var req agentproto.CapabilityListRequest
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		return s.sched.Gateway.ListCapabilities(req), nil
	})

	s.RegisterMethod("capability.invoke", "Invoke a registered Kong capability by name or domain+action.", true, func(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Capability invocation requires authentication.")
		}
		if s.sched == nil || s.sched.Gateway == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 503, "Capability registry is unavailable.")
		}
		var req agentproto.CapabilityInvokeRequest
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.sched.Gateway.InvokeCapability(ctx, req)
		if err != nil {
			return nil, mapCapabilityInvokeError(err)
		}
		return res, nil
	})
}

func mapCapabilityInvokeError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, ctrlmcp.ErrToolNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, err.Error())
	case errors.Is(err, ctrlmcp.ErrCapabilityDenied):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	case errors.Is(err, ctrlmcp.ErrConfirmationRequired):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.Is(err, ctrlmcp.ErrHandlerNotRegistered):
		return kongproto.NewAPIError(kongproto.ErrCodeInternal, 501, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}
