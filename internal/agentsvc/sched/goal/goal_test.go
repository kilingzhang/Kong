//go:build !ios && !android

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type mockGateway struct {
	mu           sync.Mutex
	gatedBySess  map[string][]string
	notifyCounts map[string]int
	clearCounts  map[string]int
}

func newMockGateway() *mockGateway {
	return &mockGateway{
		gatedBySess:  make(map[string][]string),
		notifyCounts: make(map[string]int),
		clearCounts:  make(map[string]int),
	}
}

func (g *mockGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:0/mcp", "tok", nil
}
func (g *mockGateway) RevokeSession(sessionID string) {}
func (g *mockGateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	if ExposeGoalComplete(sess) {
		return []agentproto.ToolDescriptor{ToolDescriptor()}
	}
	return nil
}
func (g *mockGateway) GateToolsUntil(sessionID string, allowedTools []string) {
	g.mu.Lock()
	g.gatedBySess[sessionID] = slices.Clone(allowedTools)
	g.mu.Unlock()
}
func (g *mockGateway) ClearToolGate(sessionID string) {
	g.mu.Lock()
	delete(g.gatedBySess, sessionID)
	g.clearCounts[sessionID]++
	g.mu.Unlock()
}
func (g *mockGateway) NotifyToolsChanged(sessionID string) {
	g.mu.Lock()
	g.notifyCounts[sessionID]++
	g.mu.Unlock()
}
func (g *mockGateway) IsToolGated(sessionID, toolName string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	allowed, ok := g.gatedBySess[sessionID]
	if !ok {
		return false, ""
	}
	if slices.Contains(allowed, toolName) {
		return false, ""
	}
	return true, "gated"
}
func (g *mockGateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	return nil, errors.New("not implemented")
}
func (g *mockGateway) notifyCount(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.notifyCounts[sessionID]
}
func (g *mockGateway) clearCount(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clearCounts[sessionID]
}

type mockHost struct {
	mu          sync.Mutex
	sessions    map[string]agentproto.Session
	profiles    *agentsvc.ProfileRegistry
	gw          *mockGateway
	events      map[string][]agentproto.SchedulerEventMeta
	goalUpdates map[string][]*agentproto.GoalState
	diff        map[string]string
	cmds        map[string][]agentproto.CommandSummary
	touched     map[string][]string
}

func newMockHost() *mockHost {
	return &mockHost{
		sessions:    make(map[string]agentproto.Session),
		profiles:    agentsvc.NewProfileRegistry(),
		gw:          newMockGateway(),
		events:      make(map[string][]agentproto.SchedulerEventMeta),
		goalUpdates: make(map[string][]*agentproto.GoalState),
		diff:        make(map[string]string),
		cmds:        make(map[string][]agentproto.CommandSummary),
		touched:     make(map[string][]string),
	}
}

func (h *mockHost) EmitGoalState(sessionID string, g *agentproto.GoalState) {
	h.mu.Lock()
	h.goalUpdates[sessionID] = append(h.goalUpdates[sessionID], g.Clone())
	h.mu.Unlock()
}

func (h *mockHost) goalUpdatesFor(sessionID string) []*agentproto.GoalState {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*agentproto.GoalState, len(h.goalUpdates[sessionID]))
	for i, g := range h.goalUpdates[sessionID] {
		out[i] = g.Clone()
	}
	return out
}

func cloneSession(s agentproto.Session) agentproto.Session {
	cp := s
	cp.UserSelection = s.UserSelection.Clone()
	cp.SideChat = s.SideChat.Clone()
	cp.ProviderSubagent = s.ProviderSubagent.Clone()
	cp.Schedulers = s.Schedulers.Clone()
	cp.ProviderThreads = slices.Clone(s.ProviderThreads)
	return cp
}

func (h *mockHost) putSession(s agentproto.Session) {
	h.mu.Lock()
	h.sessions[s.ID] = cloneSession(s)
	h.mu.Unlock()
}

func (h *mockHost) getSession(id string) agentproto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneSession(h.sessions[id])
}

func (h *mockHost) eventsFor(id string) []agentproto.SchedulerEventMeta {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events[id])
}

func (h *mockHost) StateDir() string { return "/tmp/mock-goal-state" }
func (h *mockHost) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return cloneSession(s), agentproto.Project{ID: s.ProjectID, RootPath: "/repo"}, true
}
func (h *mockHost) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return h.FindSession(sessionID)
}
func (h *mockHost) ChildSessions(parentSessionID string) []agentproto.Session { return nil }
func (h *mockHost) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	cp := cloneSession(s)
	if fn != nil {
		fn(&cp)
	}
	h.sessions[sessionID] = cloneSession(cp)
	return cloneSession(cp), nil
}
func (h *mockHost) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	return h.profiles.Resolve(slotOrID, parent, author)
}
func (h *mockHost) SpawnChildSession(ctx context.Context, opts agentsvc.SpawnChildSessionOptions) (agentproto.Session, error) {
	return agentproto.Session{}, errors.New("unused")
}
func (h *mockHost) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	return nil
}
func (h *mockHost) InterruptSession(ctx context.Context, sessionID string) error { return nil }
func (h *mockHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	return nil
}
func (h *mockHost) SessionDiffAndCommands(sessionID string) (string, []agentproto.CommandSummary, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.diff[sessionID], slices.Clone(h.cmds[sessionID]), slices.Clone(h.touched[sessionID])
}
func (h *mockHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	h.events[sessionID] = append(h.events[sessionID], ev)
	h.mu.Unlock()
}
func (h *mockHost) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {}
func (h *mockHost) Gateway() agentsvc.MCPGateway                                           { return h.gw }
func (h *mockHost) Worktrees() agentsvc.WorktreeManager                                    { return nil }

type mockSwarmInspector struct {
	mu      sync.Mutex
	pending map[string]bool
}

func (i *mockSwarmInspector) HasPendingWork(s *agentproto.Session) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if s == nil {
		return false
	}
	return i.pending[s.ID]
}

func (i *mockSwarmInspector) setPending(sessionID string, v bool) {
	i.mu.Lock()
	if i.pending == nil {
		i.pending = make(map[string]bool)
	}
	i.pending[sessionID] = v
	i.mu.Unlock()
}

func newRootSession(id string) agentproto.Session {
	return agentproto.Session{
		ID:            id,
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-sonnet-4-6", "medium", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
	}
}

func TestParseCommand(t *testing.T) {
	tests := []struct {
		name      string
		prompt    string
		nonText   bool
		wantNil   bool
		wantErr   bool
		wantType  CommandType
		wantObj   string
		wantTurns int
		wantToks  int64
		wantMins  int
	}{
		{name: "bare show", prompt: "/goal", wantType: CommandShow},
		{name: "show explicit", prompt: "/GOAL show", wantType: CommandShow},
		{name: "edit alias", prompt: "/goal edit", wantType: CommandShow},
		{name: "pause", prompt: "/goal pause", wantType: CommandPause},
		{name: "resume", prompt: "/goal resume", wantType: CommandResume},
		{name: "resume with budget overrides", prompt: "/goal resume --max-turns 20 --max-tokens 150k --minutes 30", wantType: CommandResume, wantTurns: 20, wantToks: 150000, wantMins: 30},
		{name: "resume phrase treated as set", prompt: "/goal resume the database migration", wantType: CommandSet, wantObj: "resume the database migration"},
		{name: "clear", prompt: "/goal clear", wantType: CommandClear},
		{
			name:      "set with trailing flags",
			prompt:    "/goal set Ship multi-engine scheduler --max-turns 12 --max-tokens 200000 --minutes 45",
			wantType:  CommandSet,
			wantObj:   "Ship multi-engine scheduler",
			wantTurns: 12,
			wantToks:  200000,
			wantMins:  45,
		},
		{
			name:      "set with inline equals and leading flags",
			prompt:    "/goal set --max-turns=8 --max-tokens=2m --minutes=15 Fix race conditions",
			wantType:  CommandSet,
			wantObj:   "Fix race conditions",
			wantTurns: 8,
			wantToks:  2000000,
			wantMins:  15,
		},
		{
			name:      "implicit set preserves unknown flags",
			prompt:    "/goal Run go test --race --count=1 --max-turns 6",
			wantType:  CommandSet,
			wantObj:   "Run go test --race --count=1",
			wantTurns: 6,
		},
		{name: "unicode objective", prompt: "/goal 完成全引擎目标验证 --minutes 20", wantType: CommandSet, wantObj: "完成全引擎目标验证", wantMins: 20},
		{name: "not goal prefix", prompt: "/goalpost move", wantNil: true},
		{name: "set with non-text input allowed", prompt: "/goal 按 @docs/spec.md 推进", nonText: true, wantType: CommandSet, wantObj: "按 @docs/spec.md 推进"},
		{name: "resume with non-text input allowed", prompt: "/goal resume --max-turns 5", nonText: true, wantType: CommandResume, wantTurns: 5},
		{name: "bare show with non-text input bypassed", prompt: "/goal", nonText: true, wantNil: true},
		{name: "pause with non-text input bypassed", prompt: "/goal pause", nonText: true, wantNil: true},
		{name: "clear with non-text input bypassed", prompt: "/goal clear", nonText: true, wantNil: true},
		{name: "empty set fails", prompt: "/goal set", wantErr: true},
		{name: "flags only fails", prompt: "/goal set --max-turns 5", wantErr: true},
		{name: "zero turns fails", prompt: "/goal set fix --max-turns 0", wantErr: true},
		{name: "negative minutes fails", prompt: "/goal set fix --minutes -5", wantErr: true},
		{name: "missing flag value fails", prompt: "/goal set fix --max-tokens", wantErr: true},
		{name: "over 4000 runes fails", prompt: "/goal set " + strings.Repeat("界", agentproto.MaxThreadGoalObjectiveRunes+1), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCommand(tt.prompt, tt.nonText)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil command")
			}
			if got.Type != tt.wantType || got.Objective != tt.wantObj || got.MaxTurns != tt.wantTurns || got.MaxTokens != tt.wantToks || got.Minutes != tt.wantMins {
				t.Fatalf("got %+v, want type=%q obj=%q turns=%d tokens=%d mins=%d",
					got, tt.wantType, tt.wantObj, tt.wantTurns, tt.wantToks, tt.wantMins)
			}
		})
	}
}

func TestGoalCommandLifecycleAndEngines(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	mod := New(host, WithClock(func() time.Time { return now }))

	if mod.ID() != ModuleID || mod.Order() != agentsvc.OrderGoal {
		t.Fatalf("unexpected identity: id=%q order=%d", mod.ID(), mod.Order())
	}

	// Verify all engines (Claude, Codex, ACP) share the exact same /goal controller.
	for _, eng := range []string{agentproto.EngineClaude, agentproto.EngineCodex, agentproto.EngineKimi} {
		sess := newRootSession("sess-" + eng)
		sess.UserSelection = agentproto.NewUserSelectionProfile(eng, "model-x", "high", "")
		host.putSession(sess)

		cmd, err := ParseCommand("/goal set Pass all unit tests --max-turns 4 --max-tokens 50k --minutes 30", false)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		res, err := mod.ApplyCommand(ctx, sess.ID, cmd)
		if err != nil {
			t.Fatalf("set (%s): %v", eng, err)
		}
		if res.Goal == nil || res.Goal.Status != StatusActive || res.Goal.MaxTurns != 4 || res.Goal.MaxTokens != 50000 {
			t.Fatalf("unexpected goal state (%s): %+v", eng, res.Goal)
		}
		if res.Goal.DeadlineUnix != now.Add(30*time.Minute).Unix() {
			t.Fatalf("unexpected deadline: got %d want %d", res.Goal.DeadlineUnix, now.Add(30*time.Minute).Unix())
		}
		if res.StartPrompt == "" {
			t.Fatalf("expected non-empty StartPrompt for %s", eng)
		}

		// Pause
		pauseCmd, _ := ParseCommand("/goal pause", false)
		paused, err := mod.ApplyCommand(ctx, sess.ID, pauseCmd)
		if err != nil || paused.Goal.Status != StatusPaused {
			t.Fatalf("pause failed: err=%v goal=%+v", err, paused.Goal)
		}

		// Resume with budget extension
		resumeCmd, _ := ParseCommand("/goal resume --max-turns 8", false)
		resumed, err := mod.ApplyCommand(ctx, sess.ID, resumeCmd)
		if err != nil || resumed.Goal.Status != StatusActive || resumed.Goal.MaxTurns != 8 {
			t.Fatalf("resume failed: err=%v goal=%+v", err, resumed.Goal)
		}

		// Show
		showCmd, _ := ParseCommand("/goal show", false)
		shown, err := mod.ApplyCommand(ctx, sess.ID, showCmd)
		if err != nil || !strings.Contains(shown.Summary, "Pass all unit tests") {
			t.Fatalf("show failed: err=%v summary=%q", err, shown.Summary)
		}

		// Clear
		clearCmd, _ := ParseCommand("/goal clear", false)
		cleared, err := mod.ApplyCommand(ctx, sess.ID, clearCmd)
		if err != nil || cleared.Goal != nil {
			t.Fatalf("clear failed: err=%v goal=%+v", err, cleared.Goal)
		}
		if host.gw.notifyCount(sess.ID) < 4 {
			t.Fatalf("expected tool notifications on goal transitions, got %d", host.gw.notifyCount(sess.ID))
		}
	}

	// Child session cannot set a goal.
	child := agentproto.Session{
		ID:      "child-1",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSwarmChild, ParentSessionID: "sess-claude", SwarmID: "sw-1", Role: "worker"},
	}
	host.putSession(child)
	if _, err := mod.SetGoal(ctx, child.ID, SetOptions{Objective: "illegal"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied on child session SetGoal, got %v", err)
	}
}

func TestBeforeTurnStartBudgetsAndGoalContract(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("injects contract and increments turns", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(clock))
		sess := newRootSession("s-budget-ok")
		host.putSession(sess)
		_, err := mod.SetGoal(ctx, sess.ID, SetOptions{Objective: "Fix scheduler", MaxTurns: 3, MaxTokens: 10000, Minutes: 10})
		if err != nil {
			t.Fatalf("SetGoal: %v", err)
		}
		cur := host.getSession(sess.ID)
		plan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, plan); err != nil {
			t.Fatalf("BeforeTurnStart: %v", err)
		}
		if plan.AbortReason != "" || plan.AbortAsPaused {
			t.Fatalf("unexpected abort: %+v", plan)
		}
		if cur.Schedulers.Goal.UsedTurns != 1 || host.getSession(sess.ID).Schedulers.Goal.UsedTurns != 1 {
			t.Fatalf("expected UsedTurns=1, mem=%d store=%d", cur.Schedulers.Goal.UsedTurns, host.getSession(sess.ID).Schedulers.Goal.UsedTurns)
		}
		if len(plan.AppendContext) != 1 || !strings.Contains(plan.AppendContext[0], "<goal_contract>") || !strings.Contains(plan.AppendContext[0], "Fix scheduler") {
			t.Fatalf("expected <goal_contract> in AppendContext, got %#v", plan.AppendContext)
		}
	})

	t.Run("turn budget exceeded aborts as paused", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(clock))
		sess := newRootSession("s-turns")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj", MaxTurns: 2, UsedTurns: 2}
		host.putSession(sess)

		plan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &sess, plan); err != nil {
			t.Fatalf("BeforeTurnStart: %v", err)
		}
		if !plan.AbortAsPaused || !strings.Contains(plan.AbortReason, "turn budget") {
			t.Fatalf("expected AbortAsPaused for turn budget, got %+v", plan)
		}
		if host.getSession(sess.ID).Schedulers.Goal.Status != StatusBudgetLimited {
			t.Fatalf("expected persisted status=budget_limited, got %q", host.getSession(sess.ID).Schedulers.Goal.Status)
		}
		events := host.eventsFor(sess.ID)
		if len(events) == 0 || events[len(events)-1].EventKind != EventKindGoalPaused {
			t.Fatalf("expected goal_paused event, got %+v", events)
		}
	})

	t.Run("token budget exceeded after OnStepObserved aborts as paused", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(clock))
		sess := newRootSession("s-tokens")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj", MaxTokens: 5000}
		host.putSession(sess)

		// Stream delta and cumulative TotalTokens on the same turn without double counting.
		_ = mod.OnStepObserved(ctx, &sess, agentsvc.StepEvent{TurnID: "t1", Kind: agentsvc.StepKindTokenUsage, TokensDelta: 2000, TotalTokens: 2000})
		_ = mod.OnStepObserved(ctx, &sess, agentsvc.StepEvent{TurnID: "t1", Kind: agentsvc.StepKindTokenUsage, TotalTokens: 5500})
		if got := host.getSession(sess.ID).Schedulers.Goal.UsedTokens; got != 5500 {
			t.Fatalf("expected UsedTokens=5500, got %d", got)
		}

		cur := host.getSession(sess.ID)
		plan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, plan); err != nil {
			t.Fatalf("BeforeTurnStart: %v", err)
		}
		if !plan.AbortAsPaused || !strings.Contains(plan.AbortReason, "token budget") {
			t.Fatalf("expected token budget pause, got %+v", plan)
		}
	})

	t.Run("deadline exceeded aborts as paused", func(t *testing.T) {
		host := newMockHost()
		curTime := now
		mod := New(host, WithClock(func() time.Time { return curTime }))
		sess := newRootSession("s-deadline")
		host.putSession(sess)
		_, _ = mod.SetGoal(ctx, sess.ID, SetOptions{Objective: "Timed", Minutes: 5})

		curTime = now.Add(6 * time.Minute)
		cur := host.getSession(sess.ID)
		plan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, plan); err != nil {
			t.Fatalf("BeforeTurnStart: %v", err)
		}
		if !plan.AbortAsPaused || !strings.Contains(plan.AbortReason, "deadline") {
			t.Fatalf("expected deadline pause, got %+v", plan)
		}
	})
}

func TestOnTurnSettledSwarmDeferOrchestratorReviewAndWatermark(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)

	t.Run("defers to swarm via outcome.SwarmHasPending or SwarmPendingInspector", func(t *testing.T) {
		host := newMockHost()
		insp := &mockSwarmInspector{}
		mod := New(host, WithClock(func() time.Time { return now }), WithSwarmPendingInspector(insp))

		sess := newRootSession("s-swarm")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Ship swarm"}
		sess.Schedulers.Swarm = &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "coordinator", CoordinatorPassthrough: true}
		host.putSession(sess)

		// Case 1: outcome.SwarmHasPending == true
		act, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", SwarmHasPending: true})
		if err != nil {
			t.Fatalf("OnTurnSettled: %v", err)
		}
		if act.Kind != agentsvc.SettledDeferredToSwarm || act.GuardPriority != agentsvc.GuardPriorityGoal {
			t.Fatalf("expected SettledDeferredToSwarm, got %+v", act)
		}

		// Case 2: SwarmPendingInspector.HasPendingWork == true
		insp.setPending(sess.ID, true)
		act, err = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", SwarmHasPending: false})
		if err != nil {
			t.Fatalf("OnTurnSettled inspector: %v", err)
		}
		if act.Kind != agentsvc.SettledDeferredToSwarm {
			t.Fatalf("expected SettledDeferredToSwarm via inspector, got %+v", act)
		}

		// Case 3: Swarm finishes -> Coordinator continues concisely without Orchestrator detour.
		insp.setPending(sess.ID, false)
		act, err = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed"})
		if err != nil {
			t.Fatalf("OnTurnSettled after swarm settled: %v", err)
		}
		if act.Kind != agentsvc.SettledContinueTurn || act.GuardKey != GuardKeyGoal || act.StateSeq != 1 {
			t.Fatalf("expected concise goal continuation, got %+v", act)
		}
	})

	t.Run("sleeps while the room it is in has work", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))

		sess := newRootSession("s-room")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Ship uploads"}
		sess.Schedulers.Room = &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"}
		host.putSession(sess)

		// The hook chain sets SwarmHasPending from every module that has pending work, the room module included.
		act, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", SwarmHasPending: true})
		if err != nil {
			t.Fatalf("OnTurnSettled: %v", err)
		}
		if act.Kind != agentsvc.SettledDeferredToSwarm {
			t.Fatalf("a Goal in a room with work sleeps, got %+v", act)
		}
		act, err = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed"})
		if err != nil {
			t.Fatalf("OnTurnSettled after the room: %v", err)
		}
		if act.Kind != agentsvc.SettledContinueTurn {
			t.Fatalf("once the room has no work the Goal goes on, got %+v", act)
		}
	})

	t.Run("routes active Orchestrator into plan_review with planner profile and handoff", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))

		sess := newRootSession("s-orc")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Build parser", UsedTurns: 1}
		sess.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled:      true,
			Phase:        "execute",
			PlannerSlot:  agentproto.ProfileSlotPlanner,
			ExecutorSlot: agentproto.ProfileSlotExecutor,
		}
		host.putSession(sess)
		host.diff[sess.ID] = "diff --git a/parser.go b/parser.go\n+func Parse() {}\n"
		host.touched[sess.ID] = []string{"parser.go"}

		act, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})
		if err != nil {
			t.Fatalf("OnTurnSettled: %v", err)
		}
		if act.Kind != agentsvc.SettledContinueTurn || act.Tier != agentsvc.TierStopGuard || act.GuardPriority != agentsvc.GuardPriorityGoal {
			t.Fatalf("unexpected settled action: %+v", act)
		}
		if act.ProfileOverride == nil || act.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
			t.Fatalf("expected planner profile override, got %+v", act.ProfileOverride)
		}
		if act.Handoff == nil || act.Handoff.Kind != "exec_to_review" || !strings.Contains(act.Handoff.UnifiedDiff, "parser.go") {
			t.Fatalf("expected bounded exec_to_review handoff, got %+v", act.Handoff)
		}
		if gotPhase := host.getSession(sess.ID).Schedulers.Orchestrator.Phase; gotPhase != "plan_review" {
			t.Fatalf("expected persisted orchestrator phase=plan_review, got %q", gotPhase)
		}
		if host.gw.clearCount(sess.ID) == 0 || host.gw.notifyCount(sess.ID) == 0 {
			t.Fatalf("expected tool gate clear and NotifyToolsChanged")
		}
	})

	t.Run("watermark prevents looping on identical turn state and advances on new turn", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))

		sess := newRootSession("s-wm")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "No infinite loop", UsedTurns: 1}
		host.putSession(sess)

		act1, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})
		if err != nil || act1.Kind != agentsvc.SettledContinueTurn || act1.StateSeq != 1 {
			t.Fatalf("first settle should continue with seq=1, got %+v err=%v", act1, err)
		}

		// Exact same turn state must NOT loop!
		actDup, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})
		if err != nil || actDup.Kind != agentsvc.SettledLetRest {
			t.Fatalf("duplicate turn state should rest via watermark, got %+v err=%v", actDup, err)
		}

		// Next turn advances UsedTurns -> seq=2.
		plan := &agentsvc.TurnPlan{}
		_ = mod.BeforeTurnStart(ctx, &sess, plan)
		act2, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed"})
		if err != nil || act2.Kind != agentsvc.SettledContinueTurn || act2.StateSeq != 2 {
			t.Fatalf("second turn should continue with seq=2, got %+v err=%v", act2, err)
		}
	})

	t.Run("ignores non-root child sessions and respects GoalCompleted", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)

		child := agentproto.Session{
			ID:      "worker-1",
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSwarmChild, ParentSessionID: "root-1"},
			Schedulers: agentproto.SessionSchedulers{
				Goal: &agentproto.GoalState{Status: StatusActive, Objective: "Should ignore"},
			},
		}
		host.putSession(child)
		act, err := mod.OnTurnSettled(ctx, &child, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})
		if err != nil || act.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected non-root session to rest, got %+v err=%v", act, err)
		}

		root := newRootSession("root-1")
		root.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Done"}
		host.putSession(root)
		act, err = mod.OnTurnSettled(ctx, &root, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", GoalCompleted: true})
		if err != nil || act.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected GoalCompleted outcome to rest, got %+v err=%v", act, err)
		}
	})
}

func TestGoalCompleteToolValidationAndAuthorization(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	mod := New(host, WithClock(func() time.Time { return now }))

	// 1. Root session in Orchestrator execute phase -> capability_denied & hidden.
	execSess := newRootSession("s-exec")
	execSess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Ship feature"}
	execSess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "execute"}
	host.putSession(execSess)

	if ExposeGoalComplete(&execSess) {
		t.Fatal("goal_complete must be hidden during Orchestrator execute phase")
	}
	if _, err := mod.HandleGoalComplete(ctx, execSess.ID, json.RawMessage(`{"summary":"done","evidence":"go test passed"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied in execute phase, got %v", err)
	}
	// Approval hook also denies goal_complete in execute, while never blocking AskUserQuestion.
	dec, _ := mod.OnApprovalRequest(ctx, &execSess, agentsvc.ApprovalRequest{ToolName: ToolGoalComplete})
	if dec.Action != agentsvc.ApprovalDeny {
		t.Fatalf("expected ApprovalDeny for goal_complete in execute, got %+v", dec)
	}
	userQ, _ := mod.OnApprovalRequest(ctx, &execSess, agentsvc.ApprovalRequest{ToolName: ToolGoalComplete, IsUserInput: true})
	if userQ.Action != agentsvc.ApprovalPassThrough {
		t.Fatalf("must never deny IsUserInput request, got %+v", userQ)
	}

	// 2. Non-root Swarm worker -> capability_denied & hidden.
	worker := agentproto.Session{
		ID:      "s-worker",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSwarmChild, ParentSessionID: "s-exec", SwarmID: "sw-1", Role: "worker"},
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: StatusActive, Objective: "Should not complete"},
		},
	}
	host.putSession(worker)
	if ExposeGoalComplete(&worker) {
		t.Fatal("goal_complete must be hidden on Swarm worker")
	}
	if _, err := mod.HandleGoalComplete(ctx, worker.ID, json.RawMessage(`{"summary":"done","evidence":"tests"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied on worker, got %v", err)
	}

	// 3. Missing summary or evidence -> validation error.
	reviewSess := newRootSession("s-review")
	reviewSess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Ship feature", UsedTurns: 3, UsedTokens: 12000}
	reviewSess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "plan_review"}
	host.putSession(reviewSess)

	if !ExposeGoalComplete(&reviewSess) {
		t.Fatal("goal_complete must be exposed in Orchestrator plan_review")
	}
	if _, err := mod.HandleGoalComplete(ctx, reviewSess.ID, json.RawMessage(`{"summary":"   ","evidence":"ok"}`)); !errors.Is(err, ErrInvalidToolArgs) {
		t.Fatalf("expected ErrInvalidToolArgs for empty summary, got %v", err)
	}
	if _, err := mod.HandleGoalComplete(ctx, reviewSess.ID, json.RawMessage(`{"summary":"ok","evidence":""}`)); !errors.Is(err, ErrInvalidToolArgs) {
		t.Fatalf("expected ErrInvalidToolArgs for empty evidence, got %v", err)
	}

	// 4. Valid completion in plan_review succeeds, sets status=completed, emits SchedulerEventMeta, and notifies gateway.
	raw, err := mod.HandleGoalComplete(ctx, reviewSess.ID, json.RawMessage(`{"summary":"Implemented sched/goal","evidence":"go test -race ./internal/agentsvc/sched/goal/... passed"}`))
	if err != nil {
		t.Fatalf("HandleGoalComplete: %v", err)
	}
	var res CompleteResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if res.Status != StatusCompleted || res.UsedTurns != 3 || res.UsedTokens != 12000 {
		t.Fatalf("unexpected CompleteResult: %+v", res)
	}
	if got := host.getSession(reviewSess.ID).Schedulers.Goal.Status; got != StatusCompleted {
		t.Fatalf("expected status=completed, got %q", got)
	}
	events := host.eventsFor(reviewSess.ID)
	if len(events) == 0 || events[len(events)-1].EventKind != EventKindGoalCompleted {
		t.Fatalf("expected goal_completed event, got %+v", events)
	}
	if host.gw.notifyCount(reviewSess.ID) == 0 {
		t.Fatal("expected NotifyToolsChanged on goal_complete")
	}

	// Second call after completion -> capability_denied.
	if _, err := mod.HandleGoalComplete(ctx, reviewSess.ID, json.RawMessage(`{"summary":"again","evidence":"again"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied on already-completed goal, got %v", err)
	}
}

func TestGoalConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host)

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		sessID := fmt.Sprintf("race-sess-%d", i)
		sess := newRootSession(sessID)
		host.putSession(sess)
		_, err := mod.SetGoal(ctx, sessID, SetOptions{Objective: "Concurrent work", MaxTurns: 50, MaxTokens: 1_000_000})
		if err != nil {
			t.Fatalf("SetGoal %s: %v", sessID, err)
		}

		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			for turn := 0; turn < 10; turn++ {
				cur := host.getSession(id)
				plan := &agentsvc.TurnPlan{}
				_ = mod.BeforeTurnStart(ctx, &cur, plan)
				_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{
					TurnID:      fmt.Sprintf("turn-%d", turn),
					Kind:        agentsvc.StepKindTokenUsage,
					TokensDelta: 100,
				})
				_, _ = mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
					TurnID: fmt.Sprintf("turn-%d", turn),
					Status: "completed",
				})
			}
			_, _ = mod.HandleGoalComplete(ctx, id, json.RawMessage(`{"summary":"ok","evidence":"race test"}`))
		}(sessID)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		sessID := fmt.Sprintf("race-sess-%d", i)
		got := host.getSession(sessID)
		if got.Schedulers.Goal == nil || got.Schedulers.Goal.Status != StatusCompleted {
			t.Fatalf("session %s expected completed goal, got %+v", sessID, got.Schedulers.Goal)
		}
		if got.Schedulers.Goal.UsedTokens != 1000 {
			t.Fatalf("session %s expected UsedTokens=1000, got %d", sessID, got.Schedulers.Goal.UsedTokens)
		}
	}
}

func TestGoalEdgeCasesInterruptedFailedPostTurnBudgetAndErrors(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host)

	sess := newRootSession("s-edge")
	host.putSession(sess)

	// Pause / Resume on session with no goal -> ErrNoGoal.
	if _, err := mod.PauseGoal(ctx, sess.ID, ""); !errors.Is(err, agentproto.ErrNoGoal) {
		t.Fatalf("expected ErrNoGoal on PauseGoal, got %v", err)
	}
	if _, err := mod.ResumeGoal(ctx, sess.ID, BudgetOverrides{}); !errors.Is(err, agentproto.ErrNoGoal) {
		t.Fatalf("expected ErrNoGoal on ResumeGoal, got %v", err)
	}

	// MaxTurns=1: turn 1 runs, OnTurnSettled detects turn budget reached and pauses cleanly.
	_, err := mod.SetGoal(ctx, sess.ID, SetOptions{Objective: "One turn max", MaxTurns: 1})
	if err != nil {
		t.Fatalf("SetGoal: %v", err)
	}
	cur := host.getSession(sess.ID)
	tp := &agentsvc.TurnPlan{}
	_ = mod.BeforeTurnStart(ctx, &cur, tp)
	if tp.AbortAsPaused || cur.Schedulers.Goal.UsedTurns != 1 {
		t.Fatalf("first turn should run with UsedTurns=1, got abort=%v used=%d", tp.AbortAsPaused, cur.Schedulers.Goal.UsedTurns)
	}
	act, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})
	if err != nil || act.Kind != agentsvc.SettledLetRest || host.getSession(sess.ID).Schedulers.Goal.Status != StatusBudgetLimited {
		t.Fatalf("expected post-turn budget_limited pause, got act=%+v status=%q err=%v", act, host.getSession(sess.ID).Schedulers.Goal.Status, err)
	}

	// Resume with higher turn limit; interrupted turn rests without pausing; failed turn pauses.
	_, err = mod.ResumeGoal(ctx, sess.ID, BudgetOverrides{MaxTurns: 5})
	if err != nil {
		t.Fatalf("ResumeGoal: %v", err)
	}
	cur = host.getSession(sess.ID)
	actInt, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t2", Status: "interrupted"})
	if err != nil || actInt.Kind != agentsvc.SettledLetRest || host.getSession(sess.ID).Schedulers.Goal.Status != StatusActive {
		t.Fatalf("interrupted turn should rest while keeping goal active, got act=%+v status=%q", actInt, host.getSession(sess.ID).Schedulers.Goal.Status)
	}
	actFail, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t3", Status: "failed", ErrorText: "provider error"})
	if err != nil || actFail.Kind != agentsvc.SettledLetRest || host.getSession(sess.ID).Schedulers.Goal.Status != StatusPaused {
		t.Fatalf("failed turn should pause goal, got act=%+v status=%q", actFail, host.getSession(sess.ID).Schedulers.Goal.Status)
	}

	// Same TurnID after Goal Guard flips Orchestrator execute->plan_review must not fire twice.
	orcSess := newRootSession("s-orc-wm")
	orcSess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Dedup", UsedTurns: 1}
	orcSess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "execute"}
	host.putSession(orcSess)
	actFirst, err := mod.OnTurnSettled(ctx, &orcSess, agentsvc.TurnOutcome{TurnID: "turn-same", Status: "completed"})
	if err != nil || actFirst.Kind != agentsvc.SettledContinueTurn {
		t.Fatalf("first settle should route to plan_review, got %+v err=%v", actFirst, err)
	}
	actSecond, err := mod.OnTurnSettled(ctx, &orcSess, agentsvc.TurnOutcome{TurnID: "turn-same", Status: "completed"})
	if err != nil || actSecond.Kind != agentsvc.SettledLetRest {
		t.Fatalf("duplicate TurnID after phase flip must rest via watermark, got %+v err=%v", actSecond, err)
	}
}

func TestGoalAuditRegressionsTokenDedupIdempotentReconcileAndNormalizedPhase(t *testing.T) {
	ctx := context.Background()

	t.Run("TokensDelta without TotalTokens followed by cumulative TotalTokens does not double-count", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)
		sess := newRootSession("s-tok-dedup")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj", MaxTokens: 5000}
		host.putSession(sess)

		_ = mod.OnStepObserved(ctx, &sess, agentsvc.StepEvent{TurnID: "t1", Kind: agentsvc.StepKindTokenUsage, TokensDelta: 2000})
		_ = mod.OnStepObserved(ctx, &sess, agentsvc.StepEvent{TurnID: "t1", Kind: agentsvc.StepKindTokenUsage, TotalTokens: 3500})
		_ = mod.OnStepObserved(ctx, &sess, agentsvc.StepEvent{TurnID: "t1", Kind: agentsvc.StepKindTokenUsage, TotalTokens: 3500})
		if got := host.getSession(sess.ID).Schedulers.Goal.UsedTokens; got != 3500 {
			t.Fatalf("expected UsedTokens=3500 without double-counting, got %d", got)
		}
	})

	t.Run("OnTurnSettled usage reconciliation is idempotent per TurnID across deferral and replay", func(t *testing.T) {
		host := newMockHost()
		insp := &mockSwarmInspector{}
		mod := New(host, WithSwarmPendingInspector(insp))
		sess := newRootSession("s-reconcile-idem")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj", MaxTokens: 3000, UsedTurns: 1}
		sess.Schedulers.Swarm = &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "coordinator", CoordinatorPassthrough: true}
		host.putSession(sess)

		// 1st settle on t1 defers to Swarm; reconciles 2000 tokens and 10s once.
		insp.setPending(sess.ID, true)
		out := agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", TokensUsed: 2000, DurationMs: 10_000}
		act1, err := mod.OnTurnSettled(ctx, &sess, out)
		if err != nil || act1.Kind != agentsvc.SettledDeferredToSwarm {
			t.Fatalf("expected SettledDeferredToSwarm, got %+v err=%v", act1, err)
		}
		// 2nd settle on SAME TurnID t1 (post-deferral re-evaluation) must NOT double-count 2000 -> 4000 (which would trip MaxTokens=3000!).
		insp.setPending(sess.ID, false)
		cur := host.getSession(sess.ID)
		act2, err := mod.OnTurnSettled(ctx, &cur, out)
		if err != nil || act2.Kind != agentsvc.SettledContinueTurn {
			t.Fatalf("expected SettledContinueTurn without false budget pause, got %+v err=%v", act2, err)
		}
		// 3rd duplicate settle on SAME TurnID t1 must rest via watermark AND keep counters unchanged.
		cur = host.getSession(sess.ID)
		act3, err := mod.OnTurnSettled(ctx, &cur, out)
		if err != nil || act3.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected SettledLetRest on duplicate TurnID, got %+v err=%v", act3, err)
		}
		final := host.getSession(sess.ID).Schedulers.Goal
		if final.UsedTokens != 2000 || final.TimeUsedSeconds != 10 || final.Status != StatusActive {
			t.Fatalf("expected exact single reconciliation (tokens=2000 secs=10 active), got %+v", final)
		}
	})

	t.Run("normalized execute phase check hides and denies goal_complete", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)
		sess := newRootSession("s-norm-exec")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj"}
		sess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: " Execute "}
		host.putSession(sess)

		if ExposeGoalComplete(&sess) {
			t.Fatal("mixed-case/whitespace Execute phase must still hide goal_complete")
		}
		if _, err := mod.HandleGoalComplete(ctx, sess.ID, json.RawMessage(`{"summary":"x","evidence":"y"}`)); !errors.Is(err, ErrCapabilityDenied) {
			t.Fatalf("expected capability_denied on normalized Execute phase, got %v", err)
		}
	})

	t.Run("live GoalState emissions, final-turn duration on goal_complete, usage_limited, and budget-lift on Resume", func(t *testing.T) {
		host := newMockHost()
		baseNow := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
		curNow := baseNow
		mod := New(host, WithClock(func() time.Time { return curNow }))

		sess := newRootSession("s-redesign")
		host.putSession(sess)

		// 1. SetGoal with MaxTurns=1 emits active GoalState.
		if _, err := mod.SetGoal(ctx, sess.ID, SetOptions{Objective: "Ship fix", MaxTurns: 1}); err != nil {
			t.Fatalf("SetGoal: %v", err)
		}
		cur := host.getSession(sess.ID)
		plan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, plan); err != nil {
			t.Fatalf("BeforeTurnStart: %v", err)
		}
		updates := host.goalUpdatesFor(sess.ID)
		if len(updates) < 2 || updates[len(updates)-1].UsedTurns != 1 {
			t.Fatalf("expected live EmitGoalState on UsedTurns++, got %+v", updates)
		}

		// 2. Post-turn budget exhaustion sets StatusBudgetLimited and emits live update.
		act, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed", DurationMs: 25_000, TokensUsed: 1200})
		if err != nil || act.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected budget_limited rest, got act=%+v err=%v", act, err)
		}
		got := host.getSession(sess.ID).Schedulers.Goal
		if got.Status != StatusBudgetLimited || got.TimeUsedSeconds != 25 || got.UsedTokens != 1200 {
			t.Fatalf("expected budget_limited with 25s/1200tok, got %+v", got)
		}

		// 3. Resume with zero overrides lifts exhausted MaxTurns=1 so next turn actually runs!
		resumed, err := mod.ResumeGoal(ctx, sess.ID, BudgetOverrides{})
		if err != nil {
			t.Fatalf("ResumeGoal: %v", err)
		}
		if resumed.Goal.Status != StatusActive || resumed.Goal.MaxTurns != 0 {
			t.Fatalf("expected exhausted MaxTurns lifted on override-free Resume, got %+v", resumed.Goal)
		}
		cur = host.getSession(sess.ID)
		plan2 := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, plan2); err != nil {
			t.Fatalf("BeforeTurnStart after resume: %v", err)
		}
		if plan2.AbortAsPaused || cur.Schedulers.Goal.UsedTurns != 2 {
			t.Fatalf("expected resumed turn to run (UsedTurns=2), got abort=%v used=%d", plan2.AbortAsPaused, cur.Schedulers.Goal.UsedTurns)
		}

		// 4. Rate-limited failure sets StatusUsageLimited.
		actRL, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID: "t2", Status: "failed", IsRateLimited: true, ErrorText: "429 rate limited",
		})
		if err != nil || actRL.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected rest on rate-limit failure, got %+v err=%v", actRL, err)
		}
		if st := host.getSession(sess.ID).Schedulers.Goal.Status; st != StatusUsageLimited {
			t.Fatalf("expected status=usage_limited on rate limit, got %q", st)
		}

		// 5. Resume again, complete via goal_complete, then settle turn -> final turn duration MUST be recorded!
		if _, err := mod.ResumeGoal(ctx, sess.ID, BudgetOverrides{}); err != nil {
			t.Fatalf("ResumeGoal 2: %v", err)
		}
		cur = host.getSession(sess.ID)
		_ = mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{})
		if _, err := mod.HandleGoalComplete(ctx, sess.ID, json.RawMessage(`{"summary":"Done","evidence":"All tests passed"}`)); err != nil {
			t.Fatalf("HandleGoalComplete: %v", err)
		}
		cur = host.getSession(sess.ID)
		actDone, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID: "t3", Status: "completed", GoalCompleted: true, ControlSignal: ToolGoalComplete,
			DurationMs: 40_000, TokensUsed: 3000,
		})
		if err != nil || actDone.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected rest after goal_complete, got %+v err=%v", actDone, err)
		}
		finalGoal := host.getSession(sess.ID).Schedulers.Goal
		if finalGoal.Status != StatusCompleted || finalGoal.TimeUsedSeconds != 65 || finalGoal.UsedTokens != 4200 {
			t.Fatalf("expected final turn duration/tokens accounted on completed Goal (65s/4200tok), got %+v", finalGoal)
		}
	})

	t.Run("OnApprovalRequest auto-allows authorized MCP-prefixed goal_complete and denies during execute", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)
		sess := newRootSession("s-mcp-approval")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Verify MCP approval"}
		host.putSession(sess)

		for _, name := range []string{"goal_complete", "mcp__kong-ctrlmcp__goal_complete", "mcp_kong-ctrlmcp_3eb8732a_goal_complete"} {
			dec, err := mod.OnApprovalRequest(ctx, &sess, agentsvc.ApprovalRequest{
				Kind:     agentproto.PendingRequestDynamicToolCall,
				ToolName: name,
			})
			if err != nil || dec.Action != agentsvc.ApprovalAllow {
				t.Fatalf("expected ApprovalAllow for authorized %q, got dec=%+v err=%v", name, dec, err)
			}
		}

		// During Orchestrator execute phase, MCP-prefixed goal_complete MUST be denied too.
		sess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "execute"}
		for _, name := range []string{"mcp__kong-ctrlmcp__goal_complete", "mcp_kong-ctrlmcp_3eb8732a_goal_complete"} {
			dec, err := mod.OnApprovalRequest(ctx, &sess, agentsvc.ApprovalRequest{
				Kind:     agentproto.PendingRequestDynamicToolCall,
				ToolName: name,
			})
			if err != nil || dec.Action != agentsvc.ApprovalDeny {
				t.Fatalf("expected ApprovalDeny in execute phase for %q, got dec=%+v err=%v", name, dec, err)
			}
		}
	})
}

func TestGoalTransientFailureAutoContinueAndCap(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 26, 5, 34, 0, 0, time.UTC)

	t.Run("continues active goal on transient timeout failure up to cap, resets after completed turn", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))
		sess := newRootSession("s-transient")
		host.putSession(sess)
		if _, err := mod.SetGoal(ctx, sess.ID, SetOptions{Objective: "Archive site"}); err != nil {
			t.Fatalf("SetGoal: %v", err)
		}

		// 3 consecutive transient failures keep the Goal active and return SettledContinueTurn.
		for i := 1; i <= MaxConsecutiveTransientFailures; i++ {
			cur := host.getSession(sess.ID)
			if err := mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{}); err != nil {
				t.Fatalf("BeforeTurnStart %d: %v", i, err)
			}
			turnID := fmt.Sprintf("t-timeout-%d", i)
			out := agentsvc.TurnOutcome{
				TurnID:           turnID,
				Status:           "failed",
				IsTransientFault: true,
				ErrorText:        "Antigravity turn timed out after 15m0s of inactivity.",
			}
			act, err := mod.OnTurnSettled(ctx, &cur, out)
			if err != nil || act.Kind != agentsvc.SettledContinueTurn {
				t.Fatalf("transient failure %d should continue goal, got act=%+v err=%v", i, act, err)
			}
			if !strings.Contains(act.NextPrompt, "Antigravity turn timed out after 15m0s of inactivity.") ||
				!strings.Contains(act.NextPrompt, "Archive site") {
				t.Fatalf("expected retry prompt with failure reason and objective, got %q", act.NextPrompt)
			}
			if got := host.getSession(sess.ID).Schedulers.Goal.Status; got != StatusActive {
				t.Fatalf("goal must remain active after transient failure %d, got %q", i, got)
			}

			// Replaying the exact same TurnID must rest via watermark without incrementing the failure streak.
			dup, err := mod.OnTurnSettled(ctx, &cur, out)
			if err != nil || dup.Kind != agentsvc.SettledLetRest {
				t.Fatalf("duplicate transient failure %d should rest, got %+v err=%v", i, dup, err)
			}
		}

		// A completed turn resets the consecutive transient failure counter back to 0.
		cur := host.getSession(sess.ID)
		_ = mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{})
		actOK, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t-ok", Status: "completed"})
		if err != nil || actOK.Kind != agentsvc.SettledContinueTurn {
			t.Fatalf("completed turn should continue normally, got %+v err=%v", actOK, err)
		}

		// Now MaxConsecutiveTransientFailures transient failures succeed again, and the (cap+1)th pauses the Goal.
		for i := 1; i <= MaxConsecutiveTransientFailures; i++ {
			cur = host.getSession(sess.ID)
			_ = mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{})
			act, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
				TurnID:           fmt.Sprintf("t-streak2-%d", i),
				Status:           "failed",
				IsTransientFault: true,
				ErrorText:        "Antigravity turn timed out after 15m0s of inactivity.",
			})
			if err != nil || act.Kind != agentsvc.SettledContinueTurn {
				t.Fatalf("post-reset transient failure %d should continue, got %+v err=%v", i, act, err)
			}
		}

		cur = host.getSession(sess.ID)
		_ = mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{})
		actCap, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID:           "t-streak2-cap",
			Status:           "failed",
			IsTransientFault: true,
			ErrorText:        "Antigravity turn timed out after 15m0s of inactivity.",
		})
		if err != nil || actCap.Kind != agentsvc.SettledLetRest {
			t.Fatalf("transient failure above cap must pause, got %+v err=%v", actCap, err)
		}
		if got := host.getSession(sess.ID).Schedulers.Goal.Status; got != StatusPaused {
			t.Fatalf("expected paused after exceeding transient failure cap, got %q", got)
		}
		if actCap.TimelineEvent == nil || !strings.Contains(actCap.TimelineEvent.Detail, "consecutive transient failures") {
			t.Fatalf("expected pause event detail mentioning consecutive transient failures, got %+v", actCap.TimelineEvent)
		}
	})

	t.Run("rate limit still pauses even when IsTransientFault is true, and budget limit still applies", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))

		sessRL := newRootSession("s-rl-transient")
		host.putSession(sessRL)
		_, _ = mod.SetGoal(ctx, sessRL.ID, SetOptions{Objective: "Rate limited"})
		cur := host.getSession(sessRL.ID)
		_ = mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{})
		actRL, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID:           "t-rl",
			Status:           "failed",
			IsRateLimited:    true,
			IsTransientFault: true,
			ErrorText:        "quota exhausted",
		})
		if err != nil || actRL.Kind != agentsvc.SettledLetRest || host.getSession(sessRL.ID).Schedulers.Goal.Status != StatusUsageLimited {
			t.Fatalf("expected usage_limited pause on rate-limited transient failure, got act=%+v status=%q err=%v", actRL, host.getSession(sessRL.ID).Schedulers.Goal.Status, err)
		}

		sessBudget := newRootSession("s-budget-transient")
		host.putSession(sessBudget)
		_, _ = mod.SetGoal(ctx, sessBudget.ID, SetOptions{Objective: "One turn", MaxTurns: 1})
		curB := host.getSession(sessBudget.ID)
		_ = mod.BeforeTurnStart(ctx, &curB, &agentsvc.TurnPlan{})
		actB, err := mod.OnTurnSettled(ctx, &curB, agentsvc.TurnOutcome{
			TurnID:           "t-budget",
			Status:           "failed",
			IsTransientFault: true,
			ErrorText:        "Antigravity turn timed out after 15m0s of inactivity.",
		})
		if err != nil || actB.Kind != agentsvc.SettledLetRest || host.getSession(sessBudget.ID).Schedulers.Goal.Status != StatusBudgetLimited {
			t.Fatalf("expected budget_limited pause when turn budget exhausted on transient failure, got act=%+v status=%q err=%v", actB, host.getSession(sessBudget.ID).Schedulers.Goal.Status, err)
		}
	})

	t.Run("orchestrator execute phase retries in place on transient failure instead of routing to plan_review", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithClock(func() time.Time { return now }))
		sess := newRootSession("s-orc-transient")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Execute cleanly", UsedTurns: 1}
		sess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "execute"}
		host.putSession(sess)

		act, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:           "t-orc-timeout",
			Status:           "failed",
			IsTransientFault: true,
			ErrorText:        "Antigravity turn timed out after 15m0s of inactivity.",
		})
		if err != nil || act.Kind != agentsvc.SettledContinueTurn {
			t.Fatalf("expected SettledContinueTurn in execute phase, got %+v err=%v", act, err)
		}
		if act.ProfileOverride != nil {
			t.Fatalf("expected in-place retry without planner ProfileOverride, got %+v", act.ProfileOverride)
		}
		if got := host.getSession(sess.ID).Schedulers.Orchestrator.Phase; got != "execute" {
			t.Fatalf("expected orchestrator to stay in execute phase, got %q", got)
		}
	})
}
