// Fake SchedulerHost for the goal Tear target. It stores sessions in memory
// and records scheduler events and emitted goal states.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func schedCloneSession(s agentproto.Session) agentproto.Session {
	cp := s
	cp.UserSelection = s.UserSelection.Clone()
	cp.SideChat = s.SideChat.Clone()
	cp.ProviderSubagent = s.ProviderSubagent.Clone()
	cp.Schedulers = s.Schedulers.Clone()
	cp.ProviderThreads = slices.Clone(s.ProviderThreads)
	return cp
}

type schedEventView struct {
	Session      string `json:"session"`
	Module       string `json:"module"`
	Kind         string `json:"kind"`
	ReasonCode   string `json:"reasonCode,omitempty"`
	TargetTurnID string `json:"targetTurnId,omitempty"`
}

// schedGateway is a gateway that offers no tools.
type schedGateway struct{}

func (schedGateway) AttachSession(*agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:0/mcp", "tok", nil
}

func (schedGateway) RevokeSession(string) {}

func (schedGateway) VisibleTools(*agentproto.Session) []agentproto.ToolDescriptor { return nil }

func (schedGateway) NotifyToolsChanged(string) {}

func (schedGateway) CallTool(_ context.Context, _, toolName string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("call tool %q not implemented in sched fake", toolName)
}

type schedHost struct {
	mu          sync.Mutex
	sessions    map[string]agentproto.Session
	events      []schedEventView
	goalEmitted map[string]*agentproto.GoalState
}

func newSchedHost() *schedHost {
	return &schedHost{
		sessions:    map[string]agentproto.Session{},
		goalEmitted: map[string]*agentproto.GoalState{},
	}
}

func schedRootSession(id string) agentproto.Session {
	return agentproto.Session{
		ID:            id,
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
	}
}

func (h *schedHost) putSession(s agentproto.Session) {
	h.mu.Lock()
	h.sessions[s.ID] = schedCloneSession(s)
	h.mu.Unlock()
}

func (h *schedHost) getSession(id string) (agentproto.Session, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	return schedCloneSession(s), ok
}

func (h *schedHost) StateDir() string { return "/tmp/kong-tear-sched" }

func (h *schedHost) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return schedCloneSession(s), agentproto.Project{ID: s.ProjectID, RootPath: "/repo"}, true
}

func (h *schedHost) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return h.FindSession(sessionID)
}

func (h *schedHost) ChildSessions(parentSessionID string) []agentproto.Session { return nil }

func (h *schedHost) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	cp := schedCloneSession(s)
	if fn != nil {
		fn(&cp)
	}
	h.sessions[sessionID] = schedCloneSession(cp)
	return schedCloneSession(cp), nil
}

func (h *schedHost) WakeSession(ctx context.Context, sessionID, prompt string) error { return nil }

func (h *schedHost) InterruptSession(ctx context.Context, sessionID string) error { return nil }

func (h *schedHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	return nil
}

func (h *schedHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	h.events = append(h.events, schedEventView{
		Session:      sessionID,
		Module:       ev.Module,
		Kind:         ev.EventKind,
		ReasonCode:   ev.ReasonCode,
		TargetTurnID: ev.TargetTurnID,
	})
	h.mu.Unlock()
}

func (h *schedHost) Gateway() agentsvc.MCPGateway { return schedGateway{} }

func (h *schedHost) Worktrees() agentsvc.WorktreeManager { return nil }

func (h *schedHost) EmitGoalState(sessionID string, goal *agentproto.GoalState) {
	h.mu.Lock()
	if goal != nil {
		h.goalEmitted[sessionID] = goal.Clone()
	}
	h.mu.Unlock()
}

func (h *schedHost) eventsFor(sessionID string) []schedEventView {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]schedEventView, 0, len(h.events))
	for _, ev := range h.events {
		if ev.Session == sessionID {
			out = append(out, ev)
		}
	}
	return out
}

func (h *schedHost) goalEmittedFor(sessionID string) *agentproto.GoalState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g, ok := h.goalEmitted[sessionID]; ok {
		return g.Clone()
	}
	return nil
}
