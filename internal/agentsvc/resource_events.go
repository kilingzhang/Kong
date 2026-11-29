//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"sync"

	"kong/internal/resourcediag"
)

// TrackResourceProcess reports an owned process from spawn through the existing
// wait path and shares the wait result with concurrent callers.
func TrackResourceProcess(sink func(resourcediag.Event), group, sessionID string, pid int, wait func() error) func() error {
	if sink == nil || pid <= 0 || wait == nil {
		return wait
	}
	event := resourcediag.Event{Kind: "root_start", Group: group, SessionID: sessionID, PID: pid}
	sink(event)
	event.Kind = "root_exit"
	return sync.OnceValue(func() error {
		err := wait()
		sink(event)
		return err
	})
}

func (s *Service) recordResourceSessionEvent(group string, ev agentproto.SessionEvent) {
	if s.resourceEvent == nil || ev.SessionID == "" || ev.TurnID == "" {
		return
	}
	event := resourcediag.Event{Group: group, SessionID: ev.SessionID, TurnID: ev.TurnID}
	switch ev.Type {
	case "turn_started":
		event.Kind = "turn_start"
	case "turn_completed":
		event.Kind = "turn_end"
	case "item_started", "item_completed":
		if ev.Item == nil || ev.Item.ID == "" {
			return
		}
		switch ev.Item.Kind {
		case "command", "file_change", "mcp_tool", "web_search", "collab", "subagent", "image_gen", "image_view", "sleep", "compaction":
			event.Tool = ev.Item.Kind
		default:
			return
		}
		// The protocol's command processId is an opaque execution handle.
		// Sampled process ancestry can identify the shared provider root.
		event.ToolID = ev.Item.ID
		event.Kind = "tool_start"
		if ev.Type == "item_completed" {
			event.Kind = "tool_end"
		}
	default:
		return
	}
	s.resourceEvent(event)
}

func (s *Service) emitResourceSessionEvent(group string, ev agentproto.SessionEvent) {
	s.recordResourceSessionEvent(group, ev)
	s.emitEvent(ev)
}

func (s *Service) recordClearedResourceTurn(sessionID, turnID string) {
	if s.resourceEvent == nil || turnID == "" {
		return
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return
	}
	binding, ok := sess.ActiveThread()
	if !ok || binding.Driver == agentproto.DriverRemote {
		return
	}
	group := agentproto.EngineForProfile(agentproto.ExecutionProfile{Driver: binding.Driver, ProviderInstanceID: binding.ProviderInstanceID})
	s.recordResourceSessionEvent(group, agentproto.SessionEvent{Type: "turn_completed", SessionID: sessionID, TurnID: turnID})
}

// EmitResourceEvent forwards a lifecycle event to the configured resource diagnostic sink.
func (s *Service) EmitResourceEvent(ev resourcediag.Event) {
	if s != nil && s.resourceEvent != nil {
		s.resourceEvent(ev)
	}
}
