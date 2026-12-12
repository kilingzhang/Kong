// Shared fake SchedulerHost for the scheduler-module Tear targets
// (orchestrator, goal). It stores sessions in memory, records scheduler
// events and internal steers, and implements the MCPGateway tool-gate state
// that the scheduler modules observe.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	FromPhase    string `json:"fromPhase,omitempty"`
	ToPhase      string `json:"toPhase,omitempty"`
	FromSlot     string `json:"fromSlot,omitempty"`
	ToSlot       string `json:"toSlot,omitempty"`
	FailureCount int    `json:"failureCount,omitempty"`
	StepCount    int    `json:"stepCount,omitempty"`
	StepCadence  int    `json:"stepCadence,omitempty"`
	TargetTurnID string `json:"targetTurnId,omitempty"`
}

type schedGateway struct {
	mu          sync.Mutex
	gatedBySess map[string][]string
	gateCalls   map[string]int
	clearCalls  map[string]int
	notifyCalls map[string]int
	attachCalls int
	revokeCalls int
}

func newSchedGateway() *schedGateway {
	return &schedGateway{
		gatedBySess: map[string][]string{},
		gateCalls:   map[string]int{},
		clearCalls:  map[string]int{},
		notifyCalls: map[string]int{},
	}
}

func (g *schedGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	g.mu.Lock()
	g.attachCalls++
	g.mu.Unlock()
	return "http://127.0.0.1:0/mcp", "tok", nil
}

func (g *schedGateway) RevokeSession(sessionID string) {
	g.mu.Lock()
	g.revokeCalls++
	g.mu.Unlock()
}

func (g *schedGateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	return nil
}

func (g *schedGateway) GateToolsUntil(sessionID string, allowedTools []string) {
	g.mu.Lock()
	g.gatedBySess[sessionID] = slices.Clone(allowedTools)
	g.gateCalls[sessionID]++
	g.mu.Unlock()
}

func (g *schedGateway) ClearToolGate(sessionID string) {
	g.mu.Lock()
	delete(g.gatedBySess, sessionID)
	g.clearCalls[sessionID]++
	g.mu.Unlock()
}

func (g *schedGateway) NotifyToolsChanged(sessionID string) {
	g.mu.Lock()
	g.notifyCalls[sessionID]++
	g.mu.Unlock()
}

func (g *schedGateway) IsToolGated(sessionID, toolName string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	allowed, ok := g.gatedBySess[sessionID]
	if !ok {
		return false, ""
	}
	if slices.Contains(allowed, toolName) {
		return false, ""
	}
	return true, "soft gate active"
}

func (g *schedGateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("call tool %q not implemented in sched fake", toolName)
}

func (g *schedGateway) gateView(sessionID string) (bool, []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	allowed, ok := g.gatedBySess[sessionID]
	return ok, slices.Clone(allowed)
}

type schedHost struct {
	mu          sync.Mutex
	sessions    map[string]agentproto.Session
	profiles    *agentsvc.ProfileRegistry
	gw          *schedGateway
	events      []schedEventView
	steers      map[string][]string
	interrupts  map[string]int
	goalEmitted map[string]*agentproto.GoalState
	diff        map[string]string
	cmds        map[string][]agentproto.CommandSummary
	touched     map[string][]string
	updateCalls map[string]int
}

func newSchedHost() *schedHost {
	return &schedHost{
		sessions:    map[string]agentproto.Session{},
		profiles:    agentsvc.NewProfileRegistry(),
		gw:          newSchedGateway(),
		steers:      map[string][]string{},
		interrupts:  map[string]int{},
		goalEmitted: map[string]*agentproto.GoalState{},
		diff:        map[string]string{},
		cmds:        map[string][]agentproto.CommandSummary{},
		touched:     map[string][]string{},
		updateCalls: map[string]int{},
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
	h.updateCalls[sessionID]++
	cp := schedCloneSession(s)
	if fn != nil {
		fn(&cp)
	}
	h.sessions[sessionID] = schedCloneSession(cp)
	return schedCloneSession(cp), nil
}

func (h *schedHost) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	return h.profiles.Resolve(slotOrID, parent, author)
}

func (h *schedHost) SpawnChildSession(ctx context.Context, opts agentsvc.SpawnChildSessionOptions) (agentproto.Session, error) {
	return agentproto.Session{}, errors.New("spawn child not implemented in sched fake")
}

func (h *schedHost) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	return nil
}

func (h *schedHost) InterruptSession(ctx context.Context, sessionID string) error {
	h.mu.Lock()
	h.interrupts[sessionID]++
	h.mu.Unlock()
	return nil
}

func (h *schedHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	return nil
}

func (h *schedHost) SessionDiffAndCommands(sessionID string) (string, []agentproto.CommandSummary, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.diff[sessionID], slices.Clone(h.cmds[sessionID]), slices.Clone(h.touched[sessionID])
}

func (h *schedHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	h.events = append(h.events, schedEventView{
		Session:      sessionID,
		Module:       ev.Module,
		Kind:         ev.EventKind,
		ReasonCode:   ev.ReasonCode,
		FromPhase:    ev.FromPhase,
		ToPhase:      ev.ToPhase,
		FromSlot:     ev.FromSlot,
		ToSlot:       ev.ToSlot,
		FailureCount: ev.FailureCount,
		StepCount:    ev.StepCount,
		StepCadence:  ev.StepCadence,
		TargetTurnID: ev.TargetTurnID,
	})
	h.mu.Unlock()
}

func (h *schedHost) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {}

func (h *schedHost) Gateway() agentsvc.MCPGateway { return h.gw }

func (h *schedHost) Worktrees() agentsvc.WorktreeManager { return nil }

func (h *schedHost) InjectInternalSteer(ctx context.Context, sessionID, text string) error {
	h.mu.Lock()
	h.steers[sessionID] = append(h.steers[sessionID], text)
	h.mu.Unlock()
	return nil
}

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

func (h *schedHost) steersFor(sessionID string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.steers[sessionID])
}

func (h *schedHost) goalEmittedFor(sessionID string) *agentproto.GoalState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g, ok := h.goalEmitted[sessionID]; ok {
		return g.Clone()
	}
	return nil
}

func (h *schedHost) updateCallsFor(sessionID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.updateCalls[sessionID]
}

// schedSessionView is the JSON shape both scheduler models compare against.
type schedSessionView struct {
	ID                      string `json:"id"`
	OrchestratorEnabled     bool   `json:"orchestratorEnabled"`
	Phase                   string `json:"phase"`
	PlannerSlot             string `json:"plannerSlot"`
	ExecutorSlot            string `json:"executorSlot"`
	ActivePlan              string `json:"activePlan"`
	InvocationsSinceHandoff int    `json:"invocationsSinceHandoff"`
	ConsecutiveCmdFailures  int    `json:"consecutiveCmdFailures"`
}

func (h *schedHost) sessionView(sessionID string) schedSessionView {
	s, ok := h.getSession(sessionID)
	if !ok {
		return schedSessionView{ID: sessionID}
	}
	v := schedSessionView{ID: s.ID}
	if orc := s.Schedulers.Orchestrator; orc != nil {
		v.OrchestratorEnabled = orc.Enabled
		v.Phase = orc.Phase
		v.PlannerSlot = orc.PlannerSlot
		v.ExecutorSlot = orc.ExecutorSlot
		v.ActivePlan = orc.ActivePlan
		v.InvocationsSinceHandoff = orc.InvocationsSinceHandoff
		v.ConsecutiveCmdFailures = orc.ConsecutiveCmdFailures
	}
	return v
}

func schedNormalizePhase(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "execute":
		return "execute"
	case "plan_review":
		return "plan_review"
	default:
		return "plan"
	}
}

func schedPhase(phase string) string { return schedNormalizePhase(phase) }
