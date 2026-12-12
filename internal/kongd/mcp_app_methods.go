//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/mcpapp"
	"kong/internal/kongproto"
)

// dispatchAgentMcpAppMethod serves MCP App card requests: the stored document,
// live tool calls, resource reads, and per-card model context.
func (s *Server) dispatchAgentMcpAppMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.mcp_app.document":
		return s.handleAgentMcpAppDocument(ctx, payload)
	case "agent.mcp_app.call_tool":
		return s.handleAgentMcpAppCallTool(ctx, payload)
	case "agent.mcp_app.read_resource":
		return s.handleAgentMcpAppReadResource(ctx, payload)
	case "agent.mcp_app.tool_info":
		return s.handleAgentMcpAppToolInfo(ctx, payload)
	case "agent.model_context.set":
		return s.handleAgentModelContextSet(payload)
	}
	return nil, errAgentMethodUnhandled
}

// handleAgentMcpAppDocument answers from the stored snapshot first so a card
// still opens after its session stops, then falls back to a live read.
func (s *Server) handleAgentMcpAppDocument(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.McpAppDocumentInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if stateDir := s.agent.StateDir(); stateDir != "" {
		if snap, ok := mcpapp.ReadSnapshot(stateDir, in.SessionID, in.ItemID); ok {
			return marshalResp(agentsvc.McpAppDocumentFromSnapshot(snap))
		}
	}
	host, apiErr := s.mcpAppHost(in.SessionID)
	if apiErr != nil {
		return nil, apiErr
	}
	doc, err := host.McpAppDocument(ctx, in)
	if err != nil {
		return nil, mcpAppAPIError(err)
	}
	return marshalResp(doc)
}

func (s *Server) handleAgentMcpAppCallTool(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.McpAppCallToolInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	host, apiErr := s.mcpAppHost(in.SessionID)
	if apiErr != nil {
		return nil, apiErr
	}
	result, err := host.McpAppCallTool(ctx, in)
	if err != nil {
		return nil, mcpAppAPIError(err)
	}
	return marshalResp(result)
}

func (s *Server) handleAgentMcpAppReadResource(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.McpAppReadResourceInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	host, apiErr := s.mcpAppHost(in.SessionID)
	if apiErr != nil {
		return nil, apiErr
	}
	result, err := host.McpAppReadResource(ctx, in)
	if err != nil {
		return nil, mcpAppAPIError(err)
	}
	return marshalResp(result)
}

func (s *Server) handleAgentMcpAppToolInfo(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.McpAppToolInfoInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	host, apiErr := s.mcpAppHost(in.SessionID)
	if apiErr != nil {
		return nil, apiErr
	}
	info, err := host.McpAppToolInfo(ctx, in)
	if err != nil {
		return nil, mcpAppAPIError(err)
	}
	return marshalResp(info)
}

func (s *Server) handleAgentModelContextSet(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.ModelContextInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.agent.SetMcpAppModelContext(in.SessionID, in.Key, "", "", in.Text); err != nil {
		return nil, mcpAppAPIError(err)
	}
	return marshalResp(struct{}{})
}

// mcpAppHost resolves the live provider session that can serve a card.
func (s *Server) mcpAppHost(sessionID string) (agentsvc.McpAppHost, *kongproto.APIError) {
	ps := s.agent.ActiveProviderSession(sessionID)
	host, ok := ps.(agentsvc.McpAppHost)
	if !ok || host == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, agentsvc.ErrMcpAppSessionStopped.Error())
	}
	return host, nil
}

func mcpAppAPIError(err error) *kongproto.APIError {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, agentsvc.ErrMcpAppSessionStopped):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, err.Error())
	case errors.Is(err, agentsvc.ErrMcpAppNotApp), errors.Is(err, agentsvc.ErrSessionNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentsvc.ErrMcpAppModelContextTooLarge):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
}
