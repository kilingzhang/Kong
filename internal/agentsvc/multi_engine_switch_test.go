//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMultiEngineSessionHydrationAndDelete(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// Bind 3 distinct engines on the same Session (Antigravity, Claude, OpenCode ACP).
	updated, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-1", 2000)
		st.BindProviderThread(agentproto.DriverACP, "acp:opencode", "", "oc-thr-1", 4000)
		st.UserSelection = agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverACP,
			ProviderInstanceID: "acp:opencode",
			Model:              "opencode/zen",
		})
		st.MessageCount = 4
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	if got := updated.NativeThreadIDForEngine(agentproto.EngineAntigravity); got != "agy-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(antigravity) = %q, want agy-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(agentproto.EngineClaude); got != "claude-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(claude) = %q, want claude-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(agentproto.EngineOpenCode); got != "oc-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(opencode) = %q, want oc-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(agentproto.EngineCodex); got != "" {
		t.Fatalf("NativeThreadIDForEngine(codex) = %q, want empty", got)
	}

	// Persist interleaved turns across the 3 engine history stores.
	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-1-agy",
				Status:      "completed",
				StartedAtMs: 1000,
				Items: []agentproto.TurnItem{
					{ID: "u1", Kind: "user", Text: "First prompt on Antigravity", StartedAtMs: 1000},
					{ID: "a1", Kind: "assistant", Text: "Antigravity answer 1", StartedAtMs: 1050},
				},
			},
			{
				TurnID:      "turn-3-agy",
				Status:      "completed",
				StartedAtMs: 3000,
				Items: []agentproto.TurnItem{
					{ID: "u3", Kind: "user", Text: "Back to Antigravity", StartedAtMs: 3000},
					{ID: "a3", Kind: "assistant", Text: "Antigravity answer 3", StartedAtMs: 3050},
				},
			},
		},
	})
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-2-claude",
				Status:      "completed",
				StartedAtMs: 2000,
				Items: []agentproto.TurnItem{
					{ID: "u2", Kind: "user", Text: "Second prompt on Claude", StartedAtMs: 2000},
					{ID: "a2", Kind: "assistant", Text: "Claude answer 2", StartedAtMs: 2050},
				},
			},
		},
	})
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "oc-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-4-oc",
				Status:      "completed",
				StartedAtMs: 4000,
				Items: []agentproto.TurnItem{
					{ID: "u4", Kind: "user", Text: "Fourth prompt on OpenCode", StartedAtMs: 4000},
					{ID: "a4", Kind: "assistant", Text: "OpenCode answer 4", StartedAtMs: 4050},
				},
			},
		},
	})

	hydrated, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	wantOrder := []string{"turn-1-agy", "turn-2-claude", "turn-3-agy", "turn-4-oc"}
	if len(hydrated.Turns) != len(wantOrder) {
		t.Fatalf("HydrateSession turns = %d, want %d: %+v", len(hydrated.Turns), len(wantOrder), hydrated.Turns)
	}
	for i, wantID := range wantOrder {
		if hydrated.Turns[i].TurnID != wantID {
			t.Fatalf("HydrateSession turn[%d] = %q, want %q", i, hydrated.Turns[i].TurnID, wantID)
		}
	}

	// Single-turn lookup must also find turns from earlier engines.
	foundTurn, ok, err := svc.loadSingleHydratedTurn(context.Background(), updated, proj, "turn-2-claude", "a2", 0, 0)
	if err != nil || !ok || foundTurn.TurnID != "turn-2-claude" {
		t.Fatalf("loadSingleHydratedTurn(turn-2-claude) = (%+v, %v, %v), want found", foundTurn, ok, err)
	}

	// ReadThreadHistory reads across all engines, while NeedsThreadReadTool stays pinned per thread
	// (false for threads opened without session_read, true once opened with it).
	if updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=false when active thread was bound without session_read")
	}
	wantTR := true
	updated.OpeningThreadReadTool = &wantTR
	if !updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=true when OpeningThreadReadTool is true")
	}
	updated.OpeningThreadReadTool = nil
	updated.ProviderThreads[len(updated.ProviderThreads)-1].ThreadReadToolAttached = true
	if !updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=true when active thread has ThreadReadToolAttached=true")
	}
	readRes, err := svc.ReadThreadHistory(context.Background(), sess.ID, ThreadReadRequest{
		ThreadID: sess.ID,
		View:     "messages",
	})
	if err != nil {
		t.Fatalf("ReadThreadHistory: %v", err)
	}
	if readRes.Thread.TurnCount != 4 || len(readRes.Items) < 8 {
		t.Fatalf("expected ReadThreadHistory across all 4 multi-engine turns (8 messages), got turns=%d items=%d", readRes.Thread.TurnCount, len(readRes.Items))
	}

	// Deleting the multi-engine session cleans up ALL engines' history rows in kong.db.
	if _, err := svc.DeleteSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	cleanKey := validSessionHistoryKey(sess.ID)
	for _, engine := range []string{"antigravity", "claude", "acp"} {
		_, _, exists, qErr := svc.db.GetEngineSessionState(engine, cleanKey)
		if qErr != nil || exists {
			t.Fatalf("expected %s history row for %q removed on DeleteSession, exists=%v err=%v", engine, cleanKey, exists, qErr)
		}
	}
}

func TestCrossAgentFallbackHandoffIncludesPortableHistoryAndDeltaOnReturn(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-1",
				Status:      "completed",
				StartedAtMs: 1000,
				Items: []agentproto.TurnItem{
					{ID: "u1", Kind: "user", Text: "Let us design the widget API", StartedAtMs: 1000},
					{ID: "a1", Kind: "assistant", Text: "Agreed, let us use a streaming endpoint", StartedAtMs: 1050},
				},
			},
		},
	})

	// 1. First switch Antigravity -> Claude (no warm runtime available): fallback carries full_thread_summary!
	claudeProfile := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default", Model: "claude-opus-4-6"})
	decisionToClaude := svc.hooks.switcher.Evaluate(sess, LiveSessionSnapshot{}, TargetTurnConfig{Profile: claudeProfile, Cwd: workspace})
	if decisionToClaude.Kind != TransitionCreateWithHandoff || decisionToClaude.ResumeNativeThreadID != "" {
		t.Fatalf("expected fresh create_with_handoff to Claude, got %+v", decisionToClaude)
	}
	hbToClaude := svc.buildWarmOrFallbackHandoffForSwitch(context.Background(), switchHandoffInput{
		sess: sess, proj: proj, cwd: workspace, userPrompt: "Continue on Claude", decision: decisionToClaude,
	})
	if hbToClaude.Kind != "user_switch" {
		t.Fatalf("handoff kind = %q, want user_switch", hbToClaude.Kind)
	}
	if !strings.Contains(hbToClaude.Instruction, "full_thread_summary") ||
		!strings.Contains(hbToClaude.Instruction, "Let us design the widget API") ||
		!strings.Contains(hbToClaude.Instruction, "streaming endpoint") {
		t.Fatalf("expected fallback handoff instruction to contain portable full conversation history, got:\n%s", hbToClaude.Instruction)
	}

	// 2. Claude completes turn 2, then user switches BACK to Antigravity -> delta_since_target_last_seen!
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-2", 2000)
		st.UserSelection = claudeProfile
		st.MessageCount = 2
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-2",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-2",
				Status:      "completed",
				StartedAtMs: 2000,
				Items: []agentproto.TurnItem{
					{ID: "u2", Kind: "user", Text: "Claude write the auth middleware", StartedAtMs: 2000},
					{ID: "a2", Kind: "assistant", Text: "Auth middleware added in auth.go", StartedAtMs: 2050},
				},
			},
		},
	})

	agyProfile := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity", Model: "gemini-4-neon"})
	decisionBackAgy := svc.hooks.switcher.Evaluate(sess, LiveSessionSnapshot{}, TargetTurnConfig{Profile: agyProfile, Cwd: workspace})
	if decisionBackAgy.Kind != TransitionCreateWithHandoff || decisionBackAgy.ResumeNativeThreadID != "agy-thr-1" {
		t.Fatalf("expected return to Antigravity with ResumeNativeThreadID=agy-thr-1, got %+v", decisionBackAgy)
	}
	hbBackAgy := svc.buildWarmOrFallbackHandoffForSwitch(context.Background(), switchHandoffInput{
		sess: sess, proj: proj, cwd: workspace, userPrompt: "Review auth.go", decision: decisionBackAgy,
	})
	if !strings.Contains(hbBackAgy.Instruction, "delta_since_target_last_seen") {
		t.Fatalf("expected delta_since_target_last_seen when returning to Antigravity, got:\n%s", hbBackAgy.Instruction)
	}
	if !strings.Contains(hbBackAgy.Instruction, "Auth middleware added in auth.go") {
		t.Fatalf("expected delta handoff to include Claude's turn 2, got:\n%s", hbBackAgy.Instruction)
	}
	if strings.Contains(hbBackAgy.Instruction, "Let us design the widget API") {
		t.Fatalf("expected delta handoff NOT to replay Antigravity's own turn 1, got:\n%s", hbBackAgy.Instruction)
	}
}

func TestSetSessionSelectionPersistenceAndGuards(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Engine:          agentproto.EngineCodex,
		Model:           "gpt-5.4",
		ReasoningEffort: "medium",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// 1. Untouched empty session allows engine + model + effort update in place (same Session.ID).
	updated, _, err := svc.SetSessionSelection(sess.ID, agentproto.EngineClaude, "claude-opus-4-6", "high", "")
	if err != nil {
		t.Fatalf("SetSessionSelection on empty session: %v", err)
	}
	if updated.ID != sess.ID || updated.EffectiveEngine() != agentproto.EngineClaude || updated.UserSelection.Model != "claude-opus-4-6" || updated.UserSelection.Effort != "high" {
		t.Fatalf("unexpected empty-session selection: %+v", updated.UserSelection)
	}

	// 2. Started session: same-engine model/effort persists immediately.
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-1", 1000)
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	updated, _, err = svc.SetSessionSelection(sess.ID, agentproto.EngineClaude, "claude-sonnet-4-6", "low", "default")
	if err != nil {
		t.Fatalf("SetSessionSelection same-engine on started session: %v", err)
	}
	if updated.UserSelection.Model != "claude-sonnet-4-6" || updated.UserSelection.Effort != "low" {
		t.Fatalf("expected same-engine selection persisted, got %+v", updated.UserSelection)
	}

	// 3. Started session: cross-engine SetSessionSelection is staged as pending
	// until the next non-scheduler turn; the live session stays untouched.
	updated, _, err = svc.SetSessionSelection(sess.ID, agentproto.EngineCodex, "gpt-5.4", "high", "")
	if err != nil {
		t.Fatalf("SetSessionSelection cross-engine on started session: %v", err)
	}
	if updated.EffectiveEngine() != agentproto.EngineClaude || updated.UserSelection.Model != "claude-sonnet-4-6" {
		t.Fatalf("started session must remain untouched after staged cross-engine set, got %+v", updated.UserSelection)
	}
	if updated.PendingSelection == nil || updated.PendingSelection.Driver != agentproto.DriverCodex ||
		updated.PendingSelection.Model != "gpt-5.4" || updated.PendingSelection.Effort != "high" {
		t.Fatalf("expected staged cross-engine selection, got %+v", updated.PendingSelection)
	}
	cur, _, ok := svc.FindSession(sess.ID)
	if !ok || cur.EffectiveEngine() != agentproto.EngineClaude || cur.UserSelection.Model != "claude-sonnet-4-6" || cur.PendingSelection == nil {
		t.Fatalf("started session must keep live selection and staged pending selection, got %+v", cur.UserSelection)
	}
	proj, ok = svc.FindProject(proj.ID)
	if !ok {
		t.Fatalf("FindProject %s not found", proj.ID)
	}
	setup, err := svc.prepareTurnPlanAndProfile(context.Background(), cur, proj, agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("prepareTurnPlanAndProfile: %v", err)
	}
	if setup.effProfile.Driver != agentproto.DriverCodex || setup.effProfile.Model != "gpt-5.4" || setup.effProfile.Effort != "high" {
		t.Fatalf("expected pending selection on next turn, got %+v", setup.effProfile)
	}
	setupOverride, err := svc.prepareTurnPlanAndProfile(context.Background(), cur, proj, agentproto.TurnOptions{
		Engine: agentproto.EngineClaude, Model: "claude-haiku-4-5",
	})
	if err != nil {
		t.Fatalf("prepareTurnPlanAndProfile override: %v", err)
	}
	if setupOverride.effProfile.Driver != agentproto.DriverClaude || setupOverride.effProfile.Model != "claude-haiku-4-5" {
		t.Fatalf("expected explicit turn options to override pending selection, got %+v", setupOverride.effProfile)
	}

	// 4. A non-engine selection update edits the staged pick instead of cancelling it.
	updated, _, err = svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Model: "gpt-5.5", Effort: "low", RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatalf("SetSessionSelectionFull without engine: %v", err)
	}
	if updated.PendingSelection == nil || updated.PendingSelection.Model != "gpt-5.5" || updated.PendingSelection.Effort != "low" {
		t.Fatalf("expected non-engine update to retarget pending selection, got %+v", updated.PendingSelection)
	}
	if updated.UserSelection.Model != "claude-sonnet-4-6" {
		t.Fatalf("expected live selection to stay untouched, got %+v", updated.UserSelection)
	}
	if updated.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected runtime mode persisted, got %q", updated.RuntimeMode)
	}

	// 5. An explicit pick of the live engine cancels the staged cross-engine selection.
	updated, _, err = svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude, Model: "claude-haiku-4-5",
	})
	if err != nil {
		t.Fatalf("SetSessionSelectionFull explicit engine: %v", err)
	}
	if updated.PendingSelection != nil {
		t.Fatalf("expected explicit live-engine pick to cancel pending selection, got %+v", updated.PendingSelection)
	}
	if updated.UserSelection.Model != "claude-haiku-4-5" {
		t.Fatalf("expected explicit pick persisted on live selection, got %+v", updated.UserSelection)
	}
}

func TestSwitchAgentAfterFullRewindStartsFreshSession(t *testing.T) {
	for _, tc := range []struct {
		name      string
		keepStale bool
	}{
		{name: "rewound_session_without_bindings"},
		{name: "rewound_session_with_stale_binding", keepStale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, err := New(Options{StateDir: t.TempDir()})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer func() { _ = svc.Close() }()

			workspace := t.TempDir()
			proj, _, err := svc.AddProject("proj", workspace)
			if err != nil {
				t.Fatalf("AddProject: %v", err)
			}
			created, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: proj.ID,
				Engine:    agentproto.EngineCodex,
				Model:     "gpt-5.4",
			})
			if err != nil {
				t.Fatalf("CreateSessionWithOptions: %v", err)
			}
			sess, _, err := svc.store.UpdateSession(created.ID, func(st *agentproto.Session) {
				st.MessageCount = 0
				if tc.keepStale {
					st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "codex-thr-empty", 1000)
				} else {
					st.ProviderThreads = nil
					st.ActiveThreadRef = ""
				}
			})
			if err != nil {
				t.Fatalf("UpdateSession: %v", err)
			}

			profile := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
				Driver:             agentproto.DriverACP,
				ProviderInstanceID: "acp:antigravity",
				Model:              "gemini-4-neon",
			})
			resolved, err := svc.resolveTurnHandoffAndMCP(context.Background(), turnHandoffResolveArgs{
				sess:       sess,
				proj:       proj,
				cwd:        workspace,
				prompt:     "Start over on Antigravity",
				opts:       agentproto.TurnOptions{},
				decision:   TransitionDecision{Kind: TransitionCreateWithHandoff, TargetProfile: profile},
				effProfile: profile,
			})
			if err != nil {
				t.Fatalf("resolveTurnHandoffAndMCP: %v", err)
			}
			if resolved.emitSwitchNotice {
				t.Fatal("expected no provider switch notice for a fully rewound session")
			}
			if resolved.switchNoticeStrat != "" {
				t.Fatalf("expected no switch handoff strategy, got %q", resolved.switchNoticeStrat)
			}
			if resolved.handoff != nil {
				t.Fatalf("expected no context handoff for an empty session, got %+v", resolved.handoff)
			}
		})
	}
}

type crossEngineSteerMockDriver struct {
	name            string
	mu              sync.Mutex
	startErr        error
	hasBgTasks      bool
	interruptCalls  int
	startedPrompts  []string
	startedSessions []string // the session of each started prompt
	startedHandoffs []*agentproto.HandoffBundle
	startedModels   []string
	activeSessions  map[string]*crossEngineSteerMockSession
	onStartEmitPart string
	onOpenHook      func()
	onStartHook     func()
	steerHook       func(context.Context, ProviderTurnRequest) (string, bool, error)
	autoComplete    bool
}

func (d *crossEngineSteerMockDriver) Name() string { return d.name }
func (d *crossEngineSteerMockDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	d.mu.Lock()
	openHook := d.onOpenHook
	d.mu.Unlock()
	if openHook != nil {
		openHook()
	}
	s := &crossEngineSteerMockSession{
		cfg:   cfg,
		drv:   d,
		alive: true,
	}
	d.mu.Lock()
	if d.activeSessions == nil {
		d.activeSessions = make(map[string]*crossEngineSteerMockSession)
	}
	d.activeSessions[cfg.SessionID] = s
	d.mu.Unlock()
	return s, nil
}
func (d *crossEngineSteerMockDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *crossEngineSteerMockDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *crossEngineSteerMockDriver) Close() error { return nil }

type crossEngineSteerMockSession struct {
	cfg          ProviderSessionConfig
	drv          *crossEngineSteerMockDriver
	mu           sync.Mutex
	alive        bool
	turnSeq      int
	activeTurnID string
}

func (s *crossEngineSteerMockSession) Driver() string             { return s.drv.name }
func (s *crossEngineSteerMockSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *crossEngineSteerMockSession) ServerID() string           { return s.cfg.ServerID }
func (s *crossEngineSteerMockSession) NativeThreadID() string {
	return "thr-" + s.drv.name + "-" + s.cfg.SessionID
}
func (s *crossEngineSteerMockSession) Cwd() string           { return s.cfg.Cwd }
func (s *crossEngineSteerMockSession) RuntimeMode() string   { return s.cfg.RuntimeMode }
func (s *crossEngineSteerMockSession) CurrentModel() string  { return s.cfg.Profile.Model }
func (s *crossEngineSteerMockSession) CurrentEffort() string { return s.cfg.Profile.Effort }
func (s *crossEngineSteerMockSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *crossEngineSteerMockSession) HasRunningBackgroundTasks() bool {
	s.drv.mu.Lock()
	defer s.drv.mu.Unlock()
	return s.drv.hasBgTasks
}
func (s *crossEngineSteerMockSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *crossEngineSteerMockSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *crossEngineSteerMockSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	s.drv.mu.Lock()
	if s.drv.startErr != nil {
		err := s.drv.startErr
		s.drv.mu.Unlock()
		return "", err
	}
	s.drv.mu.Unlock()

	// Mark the turn active before recording the start. Tests poll the recorded
	// starts and then finish the turn; if the two were ordered the other way, a
	// poller could observe the start before activeTurnID was set, and its
	// finishTurn call would silently emit nothing.
	s.mu.Lock()
	s.turnSeq++
	turnID := fmt.Sprintf("turn-%s-%d", s.drv.name, s.turnSeq)
	s.activeTurnID = turnID
	s.mu.Unlock()

	s.drv.mu.Lock()
	s.drv.startedPrompts = append(s.drv.startedPrompts, req.Prompt)
	s.drv.startedSessions = append(s.drv.startedSessions, s.cfg.SessionID)
	s.drv.startedHandoffs = append(s.drv.startedHandoffs, req.Handoff)
	s.drv.startedModels = append(s.drv.startedModels, req.Model)
	partText := s.drv.onStartEmitPart
	startHook := s.drv.onStartHook
	autoComplete := s.drv.autoComplete
	s.drv.mu.Unlock()
	if startHook != nil {
		startHook()
	}

	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.NativeThreadID(),
			TurnID:    turnID,
		})
		if partText != "" {
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.NativeThreadID(),
				TurnID:    turnID,
				ItemID:    turnID + "-partial",
				Item: &agentproto.TurnItem{
					ID:     turnID + "-partial",
					Kind:   "assistant",
					Text:   partText,
					Status: "completed",
				},
			})
		}
		if autoComplete {
			go s.finishTurn("completed")
		}
	}
	return turnID, nil
}
func (s *crossEngineSteerMockSession) SteerTurn(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
	s.drv.mu.Lock()
	hook := s.drv.steerHook
	s.drv.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return "", false, errors.New("unexpected same-engine SteerTurn on old engine")
}
func (s *crossEngineSteerMockSession) InterruptTurn(_ context.Context, _ string) error {
	s.drv.mu.Lock()
	s.drv.interruptCalls++
	s.drv.mu.Unlock()
	go s.finishTurn("interrupted")
	return nil
}
func (s *crossEngineSteerMockSession) finishTurn(status string) {
	s.mu.Lock()
	tid := s.activeTurnID
	s.activeTurnID = ""
	s.mu.Unlock()
	if tid == "" || s.cfg.OnEvent == nil {
		return
	}
	s.cfg.OnEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.cfg.SessionID,
		ThreadID:  s.NativeThreadID(),
		TurnID:    tid,
		Status:    status,
	})
}
func (s *crossEngineSteerMockSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}
func (s *crossEngineSteerMockSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

func TestCrossEngineSteerQueuedAndDirectInterruptsAndHandsOff(t *testing.T) {
	t.Run("queued_steer_switches_engine_holds_running_and_preserves_other_queue_items", func(t *testing.T) {
		var (
			mu              sync.Mutex
			statuses        []string
			switchEvs       []agentproto.SchedulerEventMeta
			turnEnded       []agentproto.SessionEvent
			minActiveTurns  atomic.Int64
			idleDipObserved atomic.Bool
			recordStat      atomic.Bool
			svc             *Service
		)
		minActiveTurns.Store(99)
		observeActive := func() {
			if !recordStat.Load() || svc == nil {
				return
			}
			n := int64(svc.ActiveTurnCount())
			for {
				prev := minActiveTurns.Load()
				if n >= prev || minActiveTurns.CompareAndSwap(prev, n) {
					break
				}
			}
			if n == 0 {
				idleDipObserved.Store(true)
			}
		}
		var err error
		svc, err = New(Options{
			StateDir: t.TempDir(),
			OnIndexChanged: func(snap agentproto.IndexSnapshot) {
				if !recordStat.Load() {
					return
				}
				observeActive()
				mu.Lock()
				for _, s := range snap.Sessions {
					statuses = append(statuses, s.Status)
				}
				mu.Unlock()
			},
			OnSessionEvent: func(ev agentproto.SessionEvent) {
				observeActive()
				mu.Lock()
				if ev.Type == "turn_completed" {
					turnEnded = append(turnEnded, ev)
				}
				if ev.Type == "scheduler_event" && ev.SchedulerEvent != nil && ev.SchedulerEvent.EventKind == agentproto.EventKindProviderSwitch {
					switchEvs = append(switchEvs, *ev.SchedulerEvent)
				}
				mu.Unlock()
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		claudeDrv := &crossEngineSteerMockDriver{
			name:            agentproto.DriverClaude,
			onStartEmitPart: "Claude partial analysis before steer",
		}
		acpDrv := &crossEngineSteerMockDriver{
			name: agentproto.DriverACP,
			onOpenHook: func() {
				observeActive()
				time.Sleep(15 * time.Millisecond)
				observeActive()
			},
			onStartHook: func() {
				observeActive()
				time.Sleep(15 * time.Millisecond)
				observeActive()
			},
		}
		svc.RegisterDriver(claudeDrv)
		svc.RegisterDriver(acpDrv)

		proj, _, err := svc.AddProject("proj", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
			Model:     "claude-opus-4-6",
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		ctx := context.Background()
		if _, turn1, err := svc.StartTurnWithOptions(ctx, sess.ID, "Investigate logs", agentproto.TurnOptions{}); err != nil || turn1 == "" {
			t.Fatalf("StartTurnWithOptions turn1: turn=%q err=%v", turn1, err)
		}

		// Queue a priority same-engine item #1 and a cross-engine Antigravity item #2.
		q1, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID: sess.ID,
			Prompt:    "Follow up after handoff",
			Engine:    agentproto.EngineClaude,
			Priority:  true,
		})
		if err != nil || q1.Queued == nil {
			t.Fatalf("EnqueueTurn q1: res=%+v err=%v", q1, err)
		}
		q2, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID: sess.ID,
			Prompt:    "Take over on Gemini now",
			Engine:    agentproto.EngineAntigravity,
			Model:     "gemini-4-neon",
		})
		if err != nil || q2.Queued == nil {
			t.Fatalf("EnqueueTurn q2: res=%+v err=%v", q2, err)
		}

		stopPoll := make(chan struct{})
		pollDone := make(chan struct{})
		recordStat.Store(true)
		go func() {
			defer close(pollDone)
			for {
				observeActive()
				select {
				case <-stopPoll:
					return
				case <-time.After(1 * time.Millisecond):
				}
			}
		}()
		res, err := svc.SteerQueuedTurn(ctx, sess.ID, q2.Queued.ID)
		close(stopPoll)
		<-pollDone
		recordStat.Store(false)
		if err != nil {
			t.Fatalf("SteerQueuedTurn cross-engine: %v", err)
		}
		if idleDipObserved.Load() || minActiveTurns.Load() < 1 {
			t.Fatalf("ActiveTurnCount must never dip to 0 across cross-engine steer handoff (min=%d)", minActiveTurns.Load())
		}
		if res.Steered {
			t.Fatalf("expected Steered=false for cross-engine handoff turn")
		}
		if res.TurnID == "" || res.Session.EffectiveEngine() != agentproto.EngineAntigravity {
			t.Fatalf("expected active session switched to antigravity with new turn, got engine=%q turn=%q", res.Session.EffectiveEngine(), res.TurnID)
		}
		if len(res.QueuedTurns) != 1 || res.QueuedTurns[0].ID != q1.Queued.ID {
			t.Fatalf("expected q1 to remain queued without stealing the slot, got %+v", res.QueuedTurns)
		}

		claudeDrv.mu.Lock()
		claudeInterrupts := claudeDrv.interruptCalls
		claudeStarts := len(claudeDrv.startedPrompts)
		claudeDrv.mu.Unlock()
		if claudeInterrupts != 1 || claudeStarts != 1 {
			t.Fatalf("expected Claude interrupted once with no premature q1 start, interrupts=%d starts=%d", claudeInterrupts, claudeStarts)
		}

		acpDrv.mu.Lock()
		agyPrompts := append([]string(nil), acpDrv.startedPrompts...)
		agyHandoffs := append([]*agentproto.HandoffBundle(nil), acpDrv.startedHandoffs...)
		agyModels := append([]string(nil), acpDrv.startedModels...)
		agySess := acpDrv.activeSessions[sess.ID]
		acpDrv.mu.Unlock()
		if len(agyPrompts) != 1 || !strings.Contains(agyPrompts[0], "Take over on Gemini now") {
			t.Fatalf("expected Antigravity to receive steered prompt, got %+v", agyPrompts)
		}
		if len(agyHandoffs) != 1 || agyHandoffs[0] == nil || !strings.Contains(agyHandoffs[0].Instruction, "Claude partial analysis before steer") {
			t.Fatalf("expected cross-engine handoff to include interrupted Claude partial progress, got %+v", agyHandoffs)
		}
		if len(agyModels) != 1 || agyModels[0] != "gemini-4-neon" {
			t.Fatalf("expected Antigravity model gemini-4-neon, got %+v", agyModels)
		}

		mu.Lock()
		for _, st := range statuses {
			if st != "running" {
				mu.Unlock()
				t.Fatalf("expected session status to remain running across cross-engine steer handoff, got statuses=%v", statuses)
			}
		}
		if len(turnEnded) != 1 || turnEnded[0].Status != "interrupted" || !turnEnded[0].WillContinue {
			mu.Unlock()
			t.Fatalf("expected interrupted turn_completed with WillContinue=true, got %+v", turnEnded)
		}
		if len(switchEvs) != 1 || switchEvs[0].FromPhase != agentproto.EngineClaude || switchEvs[0].ToPhase != agentproto.EngineAntigravity {
			mu.Unlock()
			t.Fatalf("expected provider_switch event claude->antigravity, got %+v", switchEvs)
		}
		mu.Unlock()

		// The cross-engine selection is the latest user choice, so the remaining
		// queued user turn must drain onto Antigravity instead of the old engine.
		agySess.finishTurn("completed")
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			acpDrv.mu.Lock()
			n := len(acpDrv.startedPrompts)
			acpDrv.mu.Unlock()
			if n >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		claudeDrv.mu.Lock()
		gotClaudeStarts := len(claudeDrv.startedPrompts)
		claudeDrv.mu.Unlock()
		if gotClaudeStarts != 1 {
			t.Fatalf("queued item q1 must not return to the superseded Claude engine, claude starts=%d", gotClaudeStarts)
		}
		acpDrv.mu.Lock()
		gotAGYPrompts := append([]string(nil), acpDrv.startedPrompts...)
		gotAGYModels := append([]string(nil), acpDrv.startedModels...)
		agySess = acpDrv.activeSessions[sess.ID]
		acpDrv.mu.Unlock()
		if len(gotAGYPrompts) != 2 || !strings.Contains(gotAGYPrompts[1], "Follow up after handoff") {
			t.Fatalf("expected remaining queued item q1 to drain on Antigravity, prompts=%+v", gotAGYPrompts)
		}
		if len(gotAGYModels) != 2 || gotAGYModels[1] != "gemini-4-neon" {
			t.Fatalf("expected queued item q1 to use the latest Antigravity model, models=%+v", gotAGYModels)
		}
		if agySess == nil {
			t.Fatal("missing active Antigravity session for the drained queued turn")
		}
		// Completing the final drained turn must drop ActiveTurnCount cleanly back to 0 (no leak).
		agySess.finishTurn("completed")
		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && svc.ActiveTurnCount() != 0 {
			time.Sleep(15 * time.Millisecond)
		}
		if got := svc.ActiveTurnCount(); got != 0 {
			t.Fatalf("expected ActiveTurnCount == 0 once all turns complete, got %d", got)
		}
	})

	t.Run("direct_cross_engine_steer_interrupts_and_hands_off", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		claudeDrv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
		acpDrv := &crossEngineSteerMockDriver{name: agentproto.DriverACP, onStartEmitPart: "Gemini draft"}
		svc.RegisterDriver(claudeDrv)
		svc.RegisterDriver(acpDrv)

		proj, _, err := svc.AddProject("proj", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineAntigravity,
			Model:     "gemini-4-neon",
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		ctx := context.Background()
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Draft with Gemini", agentproto.TurnOptions{}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		gotSess, turn2, steered, err := svc.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{
			SessionID: sess.ID,
			Prompt:    "Switch directly to Claude",
			Engine:    agentproto.EngineClaude,
			Model:     "claude-opus-4-6",
		})
		if err != nil {
			t.Fatalf("SteerTurnDetailed cross-engine: %v", err)
		}
		if steered || turn2 == "" || gotSess.EffectiveEngine() != agentproto.EngineClaude {
			t.Fatalf("unexpected direct cross-engine steer result: engine=%q turn=%q steered=%v", gotSess.EffectiveEngine(), turn2, steered)
		}
		acpDrv.mu.Lock()
		agyInterrupts := acpDrv.interruptCalls
		acpDrv.mu.Unlock()
		if agyInterrupts != 1 {
			t.Fatalf("expected active Antigravity turn interrupted once, got %d", agyInterrupts)
		}
	})

	t.Run("background_tasks_guard_rejects_without_interrupting_and_restores_queue", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		claudeDrv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude, hasBgTasks: true}
		acpDrv := &crossEngineSteerMockDriver{name: agentproto.DriverACP}
		svc.RegisterDriver(claudeDrv)
		svc.RegisterDriver(acpDrv)

		proj, _, err := svc.AddProject("proj", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		ctx := context.Background()
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Run background agent", agentproto.TurnOptions{}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		enq, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID: sess.ID,
			Prompt:    "Switch to Gemini",
			Engine:    agentproto.EngineAntigravity,
		})
		if err != nil || enq.Queued == nil {
			t.Fatalf("EnqueueTurn: %v", err)
		}
		if _, err := svc.SteerQueuedTurn(ctx, sess.ID, enq.Queued.ID); err == nil || !strings.Contains(err.Error(), "background agents or commands") {
			t.Fatalf("expected background task guard error, got %v", err)
		}
		claudeDrv.mu.Lock()
		interrupts := claudeDrv.interruptCalls
		claudeDrv.mu.Unlock()
		if interrupts != 0 {
			t.Fatalf("must not interrupt active turn when background task guard rejects switch, interrupts=%d", interrupts)
		}
		if q := svc.QueuedTurns(sess.ID); len(q) != 1 || q[0].ID != enq.Queued.ID {
			t.Fatalf("expected queued turn restored after guard failure, got %+v", q)
		}
	})

	t.Run("target_start_failure_releases_held_completion_and_restores_queue", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		claudeDrv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
		acpDrv := &crossEngineSteerMockDriver{name: agentproto.DriverACP, startErr: errors.New("target engine unavailable")}
		svc.RegisterDriver(claudeDrv)
		svc.RegisterDriver(acpDrv)

		proj, _, err := svc.AddProject("proj", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		ctx := context.Background()
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Long running turn", agentproto.TurnOptions{}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		enq, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID: sess.ID,
			Prompt:    "Switch to broken target",
			Engine:    agentproto.EngineAntigravity,
		})
		if err != nil || enq.Queued == nil {
			t.Fatalf("EnqueueTurn: %v", err)
		}
		if _, err := svc.SteerQueuedTurn(ctx, sess.ID, enq.Queued.ID); err == nil || !strings.Contains(err.Error(), "target engine unavailable") {
			t.Fatalf("expected target engine start error, got %v", err)
		}
		cur, _, ok := svc.FindSession(sess.ID)
		if !ok || cur.Status == "running" {
			t.Fatalf("session must not stay stuck in running after failed cross-engine steer start, status=%q", cur.Status)
		}
		if got := svc.ActiveTurnCount(); got != 0 {
			t.Fatalf("expected ActiveTurnCount == 0 after failed cross-engine steer start, got %d", got)
		}
		if q := svc.QueuedTurns(sess.ID); len(q) != 1 || q[0].ID != enq.Queued.ID {
			t.Fatalf("expected queued turn restored after failed target start, got %+v", q)
		}
	})
}

func TestMultiEngineCoordinatedRevertAndRollback(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-1", 2000)
		st.BindProviderThread(agentproto.DriverACP, "acp:opencode", "", "oc-thr-1", 4000)
		st.UserSelection = agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverACP,
			ProviderInstanceID: "acp:opencode",
		})
		st.MessageCount = 4
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-1-agy",
				Status:      "completed",
				StartedAtMs: 1000,
				Items:       []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "Turn 1", StartedAtMs: 1000}},
			},
			{
				TurnID:      "turn-3-agy",
				Status:      "completed",
				StartedAtMs: 3000,
				Items:       []agentproto.TurnItem{{ID: "u3", Kind: "user", Text: "Turn 3", StartedAtMs: 3000}},
			},
		},
	})
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-2-claude",
				Status:      "completed",
				StartedAtMs: 2000,
				Items:       []agentproto.TurnItem{{ID: "u2", Kind: "user", Text: "Turn 2", StartedAtMs: 2000}},
			},
		},
	})
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "oc-thr-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "turn-4-oc",
				Status:      "completed",
				StartedAtMs: 4000,
				Items:       []agentproto.TurnItem{{ID: "u4", Kind: "user", Text: "Turn 4", StartedAtMs: 4000}},
			},
		},
	})
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "switch",
		EventKind:    agentproto.EventKindProviderSwitch,
		ReasonCode:   "full_thread_summary",
		FromPhase:    agentproto.EngineAntigravity,
		ToPhase:      agentproto.EngineClaude,
		TargetTurnID: "turn-2-claude",
		CreatedAtMs:  1999,
	})
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "switch",
		EventKind:    agentproto.EventKindProviderSwitch,
		ReasonCode:   "full_thread_summary",
		FromPhase:    agentproto.EngineAntigravity,
		ToPhase:      agentproto.EngineOpenCode,
		TargetTurnID: "turn-4-oc",
		CreatedAtMs:  3999,
	})

	_, _, _ = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.AwaitingInput = true
		st.PendingHandoff = &agentproto.PendingHandoffState{
			FromEngine: agentproto.EngineAntigravity,
			ToEngine:   agentproto.EngineOpenCode,
		}
	})
	for range 4 {
		svc.deliverSessionEvent(agentproto.SessionEvent{Type: "token_usage_updated", SessionID: sess.ID})
	}
	preSeq := svc.SessionLastSeq(sess.ID)
	if preSeq < 4 {
		t.Fatalf("expected preSeq >= 4 before rollback, got %d", preSeq)
	}

	// 1. Rollback 1 turn -> drops turn-4-oc and its provider_switch card, keeping turns 1..3.
	rbRes, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1): %v", err)
	}
	if rbRes.LastSeq <= preSeq || rbRes.LastSeq != svc.SessionLastSeq(sess.ID) {
		t.Fatalf("multi-engine rollback regressed LastSeq: got %d (service %d), want > %d", rbRes.LastSeq, svc.SessionLastSeq(sess.ID), preSeq)
	}
	if rbRes.Session.AwaitingInput || rbRes.Session.PendingHandoff != nil {
		t.Fatalf("expected AwaitingInput=false and PendingHandoff=nil after rollback, got %+v", rbRes.Session)
	}
	wantAfterRB := []string{"turn-1-agy", "turn-2-claude", "turn-3-agy"}
	if len(rbRes.Turns) != len(wantAfterRB) {
		t.Fatalf("turns after Rollback(1) = %d, want %d: %+v", len(rbRes.Turns), len(wantAfterRB), rbRes.Turns)
	}
	for i, want := range wantAfterRB {
		if rbRes.Turns[i].TurnID != want {
			t.Fatalf("rbRes.Turns[%d] = %q, want %q", i, rbRes.Turns[i].TurnID, want)
		}
	}
	if len(svc.loadLocalHistory(LocalHistoryNamespaceACP, sess.ID).Turns) != 0 {
		t.Fatalf("expected OpenCode ACP turns cleared after rollback")
	}

	// 2. Revert before turn-2-claude -> atomically trims BOTH turn-2-claude AND turn-3-agy across engines!
	revRes, err := svc.RevertSession(context.Background(), sess.ID, "turn-2-claude")
	if err != nil {
		t.Fatalf("RevertSession(turn-2-claude): %v", err)
	}
	if revRes.LastSeq <= rbRes.LastSeq || revRes.LastSeq != svc.SessionLastSeq(sess.ID) {
		t.Fatalf("multi-engine revert regressed LastSeq: got %d (service %d), want > %d", revRes.LastSeq, svc.SessionLastSeq(sess.ID), rbRes.LastSeq)
	}
	if len(revRes.Turns) != 1 || revRes.Turns[0].TurnID != "turn-1-agy" {
		t.Fatalf("expected only turn-1-agy after cross-engine revert, got %+v", revRes.Turns)
	}
	if len(svc.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID).Turns) != 0 {
		t.Fatalf("expected Claude turns trimmed after cross-engine revert")
	}
	if agyTurns := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID).Turns; len(agyTurns) != 1 || agyTurns[0].TurnID != "turn-1-agy" {
		t.Fatalf("expected Antigravity turns trimmed to [turn-1-agy], got %+v", agyTurns)
	}
	if evs := svc.loadPersistedSchedulerEvents(sess.ID); len(evs) != 0 {
		t.Fatalf("expected persisted provider_switch events after revert boundary pruned, got %+v", evs)
	}
	if revRes.Session.EffectiveUserSelectionEngine() != agentproto.EngineOpenCode {
		t.Fatalf("revert dropped the user's latest OpenCode selection: user=%+v pending=%+v",
			revRes.Session.UserSelection, revRes.Session.PendingSelection)
	}
	foundProj, ok := svc.FindProject(proj.ID)
	if !ok {
		t.Fatalf("FindProject %s not found", sess.ProjectID)
	}
	setup, err := svc.prepareTurnPlanAndProfile(context.Background(), revRes.Session, foundProj, agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("prepareTurnPlanAndProfile after revert: %v", err)
	}
	if setup.effProfile.Driver != agentproto.DriverACP || setup.effProfile.ProviderInstanceID != "acp:opencode" {
		t.Fatalf("post-revert continuation did not use the latest selection: %+v", setup.effProfile)
	}
}

func TestSharedMCPAttachmentPerThreadAndDynamicMCPChange(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Record MCP attachment on Codex thread pt-1, then on another thread pt-2 in the same session.
	svc.recordSharedMCPAttachment("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "plan_exit")
	svc.recordSharedMCPAttachment("sess-1", "agy-thr-2", "http://127.0.0.1:9999/mcp", "tok-1", "plan_enter")

	// Returning to codex-thr-1 with identical endpoint/token/toolsSig must stay attached (0 redundant unsubscribe).
	if !svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "plan_exit") {
		t.Fatal("expected codex-thr-1 to remain attached when endpoint/token/toolsSig are unchanged")
	}

	// Dynamic MCP change (toolsSig changed, e.g. goal_complete added) MUST report not current so thread/unsubscribe runs!
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "goal_complete,plan_exit") {
		t.Fatal("expected isSharedMCPAttached=false when dynamic MCP toolsSig changed")
	}

	// Endpoint or token change MUST also report not current.
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-2", "plan_exit") {
		t.Fatal("expected isSharedMCPAttached=false when MCP token changed")
	}

	// Clearing session attachments drops both threads and cached session token.
	svc.clearSharedMCPAttachment("sess-1")
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "plan_exit") {
		t.Fatal("expected isSharedMCPAttached=false after clearSharedMCPAttachment")
	}
	if ep, tok, ok := svc.liveAttachedMCP("sess-1"); ok || ep != "" || tok != "" {
		t.Fatalf("expected liveAttachedMCP cleared, got (%q, %q, %v)", ep, tok, ok)
	}
}

func (s *Service) buildWarmOrFallbackHandoffForSwitch(ctx context.Context, in switchHandoffInput) agentproto.HandoffBundle {
	in.allowThreadReadHint = true
	hb, _ := s.buildSwitchHandoffWithStrategy(ctx, in)
	return hb
}

type multiEngineCodexMockDriver struct {
	loadCalls atomic.Int32
}

func (d *multiEngineCodexMockDriver) Name() string { return agentproto.DriverCodex }
func (d *multiEngineCodexMockDriver) OpenSession(context.Context, ProviderSessionConfig) (ProviderSession, error) {
	return nil, ErrUnsupportedCapability
}
func (d *multiEngineCodexMockDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *multiEngineCodexMockDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *multiEngineCodexMockDriver) Close() error { return nil }
func (d *multiEngineCodexMockDriver) HydrateSession(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	return agentproto.HydrateResult{Session: sess}, nil
}
func (d *multiEngineCodexMockDriver) LoadPersistedTurns(context.Context, agentproto.Session, agentproto.Project, HistoryLoadOptions) (HistorySnapshot, error) {
	d.loadCalls.Add(1)
	return HistorySnapshot{
		ThreadID: "codex-thr-me",
		Turns: []agentproto.HydrateTurn{{
			TurnID:      "turn-3-codex",
			Status:      "completed",
			StartedAtMs: 3000,
			Items:       []agentproto.TurnItem{{ID: "a3", Kind: "assistant", Status: "completed", Text: "Codex reply"}},
		}},
	}, nil
}

func TestMultiEngineLoadOlderTurnsAndLocalFirstSingleTurnLookup(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	codexDrv := &multiEngineCodexMockDriver{}
	svc.RegisterDriver(codexDrv)

	proj, _, err := svc.AddProject("multi-older", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-me", 1000)
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thr-me", 2000)
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "codex-thr-me", 3000)
		st.UserSelection = agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-5.4",
		})
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-me",
		Turns: []agentproto.HydrateTurn{{
			TurnID:      "turn-1-claude",
			Status:      "completed",
			StartedAtMs: 1000,
			Items: []agentproto.TurnItem{
				{ID: "u1", Kind: "user", Status: "completed", Text: "Claude prompt"},
				{ID: "cmd1", Kind: "command", Status: "completed", Command: "ls", Output: strings.Repeat("row\n", 4000)},
				{ID: "a1", Kind: "assistant", Status: "completed", Text: "Claude reply"},
			},
		}},
	})
	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-me",
		Turns: []agentproto.HydrateTurn{{
			TurnID:      "turn-2-agy",
			Status:      "completed",
			StartedAtMs: 2000,
			Items:       []agentproto.TurnItem{{ID: "a2", Kind: "assistant", Status: "completed", Text: "Antigravity reply"}},
		}},
	})

	// 1. Local-first single-turn lookup must resolve Claude turn without invoking Codex LoadPersistedTurns.
	found, ok, err := svc.loadSingleHydratedTurn(context.Background(), sess, proj, "turn-1-claude", "cmd1", 0, 0)
	if err != nil || !ok || found.TurnID != "turn-1-claude" {
		t.Fatalf("loadSingleHydratedTurn(turn-1-claude) = (%+v, %v, %v), want found", found, ok, err)
	}
	if calls := codexDrv.loadCalls.Load(); calls != 0 {
		t.Fatalf("expected 0 Codex calls for local turn lookup, got %d", calls)
	}

	// 2. LoadOlderTurns across multi-engine switch boundary pages from Codex turn back into Antigravity + Claude turns.
	older, err := svc.LoadOlderTurns(context.Background(), sess.ID, "turn-3-codex")
	if err != nil {
		t.Fatalf("LoadOlderTurns(turn-3-codex): %v", err)
	}
	if len(older.Turns) != 2 || older.Turns[0].TurnID != "turn-1-claude" || older.Turns[1].TurnID != "turn-2-agy" {
		t.Fatalf("LoadOlderTurns = %+v, want [turn-1-claude, turn-2-agy]", older.Turns)
	}
	if older.HasMore {
		t.Fatalf("expected HasMore=false when all older turns across engines fit, got true")
	}
	// Historical command trace output in older page should be compacted (<4KB).
	if len(older.Turns[0].Items[1].Output) >= 8*1024 {
		t.Fatalf("expected historical command output compacted in older page, got len=%d", len(older.Turns[0].Items[1].Output))
	}
}
