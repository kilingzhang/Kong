package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

// EventStream delivers strongly-typed protocol.Event values for a Session.
type EventStream struct {
	ch        chan protocol.Event
	closedCh  chan struct{}
	closeOnce sync.Once
	onClose   func(*EventStream)
}

// Events returns the read-only event channel closed when the session exits or the stream is closed.
func (es *EventStream) Events() <-chan protocol.Event {
	return es.ch
}

// Close unsubscribes and releases channel resources.
func (es *EventStream) Close() {
	es.closeOnce.Do(func() {
		close(es.closedCh)
		if es.onClose != nil {
			es.onClose(es)
		}
	})
}

// Subscribe creates a new strongly-typed EventStream receiving every decoded event from this session.
func (s *Session) Subscribe(buffer int) *EventStream {
	if buffer <= 0 {
		buffer = 64
	}
	es := &EventStream{
		ch:       make(chan protocol.Event, buffer),
		closedCh: make(chan struct{}),
		onClose:  s.removeSubscriber,
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		es.Close()
		close(es.ch)
		return es
	}
	s.subscribers = append(s.subscribers, es)
	s.mu.Unlock()
	return es
}

func (s *Session) removeSubscriber(target *EventStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, es := range s.subscribers {
		if es == target {
			s.subscribers = append(s.subscribers[:i], s.subscribers[i+1:]...)
			break
		}
	}
}

func (s *Session) closeAllSubscribers() {
	s.mu.Lock()
	subs := append([]*EventStream(nil), s.subscribers...)
	s.subscribers = nil
	s.mu.Unlock()
	for _, es := range subs {
		es.closeOnce.Do(func() {
			close(es.closedCh)
		})
		close(es.ch)
	}
}

func (s *Session) broadcastEvent(ev protocol.Event) {
	if ev == nil {
		return
	}
	if s.handlers.OnEvent != nil {
		s.handlers.OnEvent(ev)
	}
	s.mu.Lock()
	subs := append([]*EventStream(nil), s.subscribers...)
	s.mu.Unlock()
	for _, es := range subs {
		select {
		case es.ch <- ev:
		case <-es.closedCh:
		}
	}
}

func (s *Session) applyInitPayload(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var init protocol.SystemInitFrame
	if json.Unmarshal(raw, &init) == nil {
		s.mu.Lock()
		if sid := strings.TrimSpace(init.SessionID); sid != "" {
			s.nativeID = sid
		}
		// The initialize control response carries the full payload (models,
		// capabilities, MCP servers), and the stream may deliver a later bare
		// `system`/`init` frame that only repeats the session ID. Merge
		// non-empty fields so the sparse frame cannot erase the richer one.
		if s.initInfo != nil {
			merged := *s.initInfo
			if init.SessionID != "" {
				merged.SessionID = init.SessionID
			}
			if init.Model != "" {
				merged.Model = init.Model
			}
			if init.PermissionMode != "" {
				merged.PermissionMode = init.PermissionMode
			}
			if len(init.Models) > 0 {
				merged.Models = init.Models
			}
			if len(init.MCPServers) > 0 {
				merged.MCPServers = init.MCPServers
			}
			if len(init.Capabilities) > 0 {
				caps := make(map[string]bool, len(merged.Capabilities)+len(init.Capabilities))
				for k, v := range merged.Capabilities {
					caps[k] = v
				}
				for k, v := range init.Capabilities {
					caps[k] = v
				}
				merged.Capabilities = caps
			}
			init = merged
		}
		if init.SessionID != "" || init.Model != "" || len(init.Models) > 0 || len(init.MCPServers) > 0 || len(init.Capabilities) > 0 {
			s.initInfo = &init
		}
		s.mu.Unlock()
	}
}

func (s *Session) handleLine(line []byte) {
	ev, err := protocol.DecodeFrame(line)
	if err != nil {
		return
	}
	meta := ev.Meta()
	if sid := strings.TrimSpace(meta.SessionID); sid != "" {
		s.mu.Lock()
		if s.nativeID == "" || meta.Type == "system" {
			s.nativeID = sid
		}
		s.mu.Unlock()
	}

	switch typed := ev.(type) {
	case protocol.SystemInitEvent:
		s.applyInitPayload(meta.Raw)
	case protocol.StreamEvent:
		s.captureStreamDelta(typed)
	case protocol.AssistantEvent:
		s.captureAssistantFallback(typed)
	case protocol.ResultEvent:
		s.completeTurnFromResult(typed.Frame)
	case protocol.ControlCancelRequestEvent:
		s.handleControlCancel(typed.RequestID)
	case protocol.ControlRequestEvent:
		s.broadcastEvent(ev)
		if s.handlers.OnFrame != nil {
			s.handlers.OnFrame(line)
		}
		go s.dispatchInboundControlRequest(typed)
		return
	}

	s.broadcastEvent(ev)
	if s.handlers.OnFrame != nil {
		s.handlers.OnFrame(line)
	}
}

func (s *Session) handleControlCancel(reqID string) {
	id := strings.TrimSpace(reqID)
	if id == "" {
		return
	}
	s.mu.Lock()
	cancelFn := s.pendingCancelMap[id]
	delete(s.pendingCancelMap, id)
	s.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	if s.handlers.OnControlCancel != nil {
		s.handlers.OnControlCancel(id)
	}
}

func (s *Session) dispatchInboundControlRequest(ev protocol.ControlRequestEvent) {
	env := ev.Envelope
	if env.RequestID == "" || s.conn == nil {
		return
	}
	reqCtx, reqCancel := context.WithCancel(s.conn.ReqContext())
	s.mu.Lock()
	if s.pendingCancelMap == nil {
		s.pendingCancelMap = make(map[string]context.CancelFunc)
	}
	s.pendingCancelMap[env.RequestID] = reqCancel
	s.mu.Unlock()
	defer func() {
		reqCancel()
		s.mu.Lock()
		delete(s.pendingCancelMap, env.RequestID)
		s.mu.Unlock()
	}()

	switch ev.Subtype {
	case protocol.ControlSubtypeCanUseTool:
		var req protocol.CanUseToolRequest
		if err := json.Unmarshal(env.Request, &req); err != nil {
			_ = s.conn.SendControlResponse(env.RequestID, nil, err.Error())
			return
		}
		var resp map[string]any
		if s.handlers.OnCanUseTool != nil {
			resp = s.handlers.OnCanUseTool(reqCtx, req)
		}
		if resp == nil {
			resp = protocol.BuildPermissionResponse(req.ToolName, req.ToolUseID, nil, nil, protocol.PermissionDecision{Action: "deny"})
		}
		_ = s.conn.SendControlResponse(env.RequestID, resp, "")

	case protocol.ControlSubtypeMCPElicitation, "mcp_elicitation":
		var req protocol.MCPElicitationRequest
		if err := json.Unmarshal(env.Request, &req); err != nil {
			_ = s.conn.SendControlResponse(env.RequestID, map[string]any{"action": "cancel"}, "")
			return
		}
		var resp map[string]any
		if s.handlers.OnElicitation != nil {
			resp = s.handlers.OnElicitation(reqCtx, env.RequestID, req)
		}
		if resp == nil {
			resp = map[string]any{"action": "cancel"}
		}
		_ = s.conn.SendControlResponse(env.RequestID, resp, "")

	case protocol.ControlSubtypeUserDialog, "user_dialog":
		var req protocol.UserDialogRequest
		_ = json.Unmarshal(env.Request, &req)
		if s.handlers.OnUserDialog != nil {
			resp, err := s.handlers.OnUserDialog(reqCtx, env.RequestID, req)
			if err != nil {
				_ = s.conn.SendControlResponse(env.RequestID, nil, err.Error())
				return
			}
			if resp == nil {
				resp = map[string]any{"behavior": "cancelled"}
			}
			_ = s.conn.SendControlResponse(env.RequestID, resp, "")
			return
		}
		_ = s.conn.SendControlResponse(env.RequestID, map[string]any{"behavior": "cancelled"}, "")

	default:
		if s.handlers.OnControlRequest != nil {
			resp, err := s.handlers.OnControlRequest(reqCtx, env)
			if err != nil {
				_ = s.conn.SendControlResponse(env.RequestID, nil, err.Error())
				return
			}
			_ = s.conn.SendControlResponse(env.RequestID, resp, "")
			return
		}
		_ = s.conn.SendControlResponse(env.RequestID, map[string]any{"continue": true}, "")
	}
}

func (s *Session) captureStreamDelta(ev protocol.StreamEvent) {
	if ev.Event.Type != "content_block_delta" || ev.Event.Delta.Type != "text_delta" {
		return
	}
	s.mu.Lock()
	if s.waiter != nil {
		s.waiter.text.WriteString(ev.Event.Delta.Text)
	}
	s.mu.Unlock()
}

func (s *Session) captureAssistantFallback(ev protocol.AssistantEvent) {
	s.mu.Lock()
	if s.waiter != nil && s.waiter.text.Len() == 0 {
		for _, c := range ev.Message.Content {
			if c.Type == "text" {
				s.waiter.text.WriteString(c.Text)
			}
		}
	}
	s.mu.Unlock()
}

func (s *Session) completeTurnFromResult(rf protocol.ResultFrame) {
	s.mu.Lock()
	w := s.waiter
	if w == nil {
		s.mu.Unlock()
		return
	}
	s.waiter = nil
	text := w.text.String()
	s.mu.Unlock()

	if text == "" {
		text = rf.Result
	}
	res := &TurnResult{
		SessionID:      rf.SessionID,
		Text:           text,
		Subtype:        rf.Subtype,
		IsError:        rf.IsError,
		Errors:         rf.Errors,
		TerminalReason: rf.TerminalReason,
		APIErrorStatus: rf.APIErrorStatus,
		Usage:          rf.Usage,
		ModelUsage:     rf.ModelUsage,
	}
	var err error
	if rf.IsError {
		_, msg, _ := protocol.FormatTurnErrorDetailed(rf.Subtype, rf.Result, rf.Errors, rf.TerminalReason, rf.APIErrorStatus, time.Now())
		err = errors.New(msg)
	}
	w.doneCh <- turnOutcome{result: res, err: err}
}

func (s *Session) handleExit(exitErr error) {
	s.mu.Lock()
	w := s.waiter
	s.waiter = nil
	for reqID, cancelFn := range s.pendingCancelMap {
		cancelFn()
		delete(s.pendingCancelMap, reqID)
	}
	s.mu.Unlock()
	s.closeAllSubscribers()

	if w != nil {
		if exitErr == nil {
			exitErr = errors.New("claude session exited before result")
		}
		w.doneCh <- turnOutcome{err: exitErr}
	}
	if s.handlers.OnExit != nil {
		s.handlers.OnExit(exitErr)
	}
	if s.handlers.OnSessionExit != nil {
		s.handlers.OnSessionExit(s, exitErr)
	}
}
