//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/termsvc"
	"kong/internal/transport/meshconn"
)

type terminalIDInput struct {
	TerminalID string `json:"terminal_id"`
	ID         string `json:"id"`
}

func (in terminalIDInput) resolvedID() string {
	if s := strings.TrimSpace(in.TerminalID); s != "" {
		return s
	}
	return strings.TrimSpace(in.ID)
}

func (s *Server) registerTerminalMethods() {
	s.registerTerminalLifecycleMethods()
	s.registerTerminalIOMethods()
}

func (s *Server) registerTerminalLifecycleMethods() {
	s.RegisterMethod("terminal.create", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.CreateParams
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		return s.createTerminal(in)
	})

	s.RegisterMethod("terminal.list", func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		list := s.terms.List()
		if list == nil {
			list = []kongproto.SessionInfo{}
		}
		return map[string]any{"terminals": list}, nil
	})

	s.RegisterMethod("terminal.get", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in terminalIDInput
		if err := json.Unmarshal(payload, &in); err != nil || in.resolvedID() == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		info, ok := s.terms.Get(in.resolvedID())
		if !ok {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, termsvc.ErrSessionNotFound.Error())
		}
		return info, nil
	})

	s.RegisterMethod("terminal.close", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in terminalIDInput
		if err := json.Unmarshal(payload, &in); err != nil || in.resolvedID() == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		closed := s.terms.CloseSession(in.resolvedID())
		return map[string]any{"closed": closed}, nil
	})
}

func (s *Server) registerTerminalIOMethods() {
	s.RegisterMethod("terminal.resize", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in struct {
			kongproto.ResizeParams
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if strings.TrimSpace(in.TerminalID) == "" {
			in.TerminalID = strings.TrimSpace(in.ID)
		}
		if in.TerminalID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		info, err := s.terms.Resize(in.ResizeParams)
		if err != nil {
			return nil, mapTerminalError(err)
		}
		return info, nil
	})

	s.RegisterMethod("terminal.clear", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in terminalIDInput
		if err := json.Unmarshal(payload, &in); err != nil || in.resolvedID() == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		cleared, err := s.terms.Clear(in.resolvedID())
		if err != nil {
			return nil, mapTerminalError(err)
		}
		return map[string]any{"cleared": cleared}, nil
	})

	s.RegisterMethod("terminal.restart", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in struct {
			kongproto.RestartParams
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if strings.TrimSpace(in.TerminalID) == "" {
			in.TerminalID = strings.TrimSpace(in.ID)
		}
		if in.TerminalID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		if term, ok := s.terms.Get(in.TerminalID); ok {
			if paused := s.resourceTerminalAdmission(term.AgentSessionID); paused != nil {
				return nil, paused
			}
		}
		info, err := s.terms.Restart(in.RestartParams)
		if err != nil {
			return nil, mapTerminalError(err)
		}
		return info, nil
	})

	s.RegisterMethod("terminal.bind_session", func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in struct {
			kongproto.BindSessionParams
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if strings.TrimSpace(in.TerminalID) == "" {
			in.TerminalID = strings.TrimSpace(in.ID)
		}
		if strings.TrimSpace(in.AgentSessionID) == "" {
			in.AgentSessionID = strings.TrimSpace(in.SessionID)
		}
		if in.TerminalID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id is required")
		}
		if paused := s.resourceTerminalAdmission(in.AgentSessionID); paused != nil {
			return nil, paused
		}
		info, err := s.terms.BindAgentSession(in.BindSessionParams)
		if err != nil {
			return nil, mapTerminalError(err)
		}
		return info, nil
	})

	s.RegisterMethod("terminal.ticket", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.terms == nil || s.tickets == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
		}
		var in struct {
			TerminalID  string   `json:"terminal_id,omitempty"`
			ID          string   `json:"id,omitempty"`
			TerminalIDs []string `json:"terminal_ids,omitempty"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		var ids []string
		if single := strings.TrimSpace(in.TerminalID); single != "" {
			ids = append(ids, single)
		} else if single := strings.TrimSpace(in.ID); single != "" {
			ids = append(ids, single)
		}
		for _, raw := range in.TerminalIDs {
			if trimmed := strings.TrimSpace(raw); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
		if len(ids) == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "terminal_id or terminal_ids is required")
		}
		tickets := make(map[string]string, len(ids))
		var firstTicket string
		for _, tid := range ids {
			if _, ok := s.terms.Get(tid); !ok {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, termsvc.ErrSessionNotFound.Error())
			}
			tok := s.tickets.issue(tid, p)
			tickets[tid] = tok
			if firstTicket == "" {
				firstTicket = tok
			}
		}
		return map[string]any{
			"ticket":  firstTicket,
			"tickets": tickets,
			"ttl_sec": int(dataTicketTTL.Seconds()),
		}, nil
	})
}

func mapTerminalError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, termsvc.ErrSessionNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, termsvc.ErrSessionExists):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.Is(err, termsvc.ErrInvalidParams):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}

// createTerminal begins a terminal as in describes.
func (s *Server) createTerminal(in kongproto.CreateParams) (any, *kongproto.APIError) {
	if s.terms == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "terminal service unavailable")
	}
	if paused := s.resourceTerminalAdmission(in.AgentSessionID); paused != nil {
		return nil, paused
	}
	if strings.TrimSpace(in.AgentSessionID) != "" && s.agent != nil {
		_, _ = s.agent.RestoreMissingWorktree(context.Background(), in.AgentSessionID)
	}
	info, err := s.terms.Create(in)
	if err != nil {
		return nil, mapTerminalError(err)
	}
	return info, nil
}

// ensureTerminal begins the terminal as start, a kongproto.CreateParams,
// describes, unless it exists.
func (s *Server) ensureTerminal(terminalID, start string) *kongproto.APIError {
	var in kongproto.CreateParams
	if err := json.Unmarshal([]byte(start), &in); err != nil {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	exists := func() bool {
		if s.terms == nil {
			return false
		}
		_, ok := s.terms.Get(terminalID)
		return ok
	}
	if exists() {
		return nil
	}
	in.ID = terminalID
	// Another viewer may have begun it meanwhile.
	if _, apiErr := s.createTerminal(in); apiErr != nil && !exists() {
		return apiErr
	}
	return nil
}

// handleDataWS connects one viewer to a terminal. With the parameter create, a
// kongproto.CreateParams, the terminal begins first if it does not exist, so
// that a terminal opens within one round trip.
func (s *Server) handleDataWS(w http.ResponseWriter, r *http.Request) {
	terminalID := strings.TrimSpace(r.URL.Query().Get("terminal_id"))
	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	p := principalFromContext(r.Context())

	if ticket != "" && s.tickets != nil {
		if ticketP, ok := s.tickets.consume(ticket, terminalID); ok {
			p = ticketP
		} else if !s.checkAdmission(p) {
			http.Error(w, "invalid or expired data ticket", http.StatusForbidden)
			return
		}
	}
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	meshconn.SetRequestLane(r.Context(), kongproto.LaneInteractive)
	if terminalID == "" {
		http.Error(w, "terminal_id is required", http.StatusBadRequest)
		return
	}
	// Before anything begins: a web page of another site must not get here.
	if !kongrpc.CheckRequestOrigin(r, s.cfg.WebSocketOriginPatterns) {
		http.Error(w, "forbidden websocket origin", http.StatusForbidden)
		return
	}
	if start := r.URL.Query().Get("create"); start != "" {
		if apiErr := s.ensureTerminal(terminalID, start); apiErr != nil {
			writeAPIError(w, apiErr)
			return
		}
	}

	ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
		AllowedSubprotocols: []string{kongproto.TerminalDataSubprotocol},
		AllowedOrigins:      s.cfg.WebSocketOriginPatterns,
		Principal:           p,
	})
	if err != nil {
		return
	}
	if ws.Subprotocol() != kongproto.TerminalDataSubprotocol {
		_ = ws.CloseWithStatus(kongproto.WSCloseProtocolError, "subprotocol kong.terminal.v1 required")
		return
	}

	s.mu.Lock()
	stopping := s.lifecycle.stopping
	s.mu.Unlock()
	if stopping {
		_ = ws.CloseWithStatus(kongproto.WSCloseGoingAway, "server shutting down")
		return
	}
	if s.terms == nil {
		_ = ws.CloseWithStatus(kongproto.WSCloseBlockClosed, "terminal service unavailable")
		return
	}

	rwc := &kongrpc.WsFrameRWC{WS: ws, ServerSide: true}
	if err := s.terms.AttachFrameConn(terminalID, rwc); err != nil {
		_ = ws.CloseWithStatus(kongproto.WSCloseBlockClosed, "terminal closed")
	}
}
