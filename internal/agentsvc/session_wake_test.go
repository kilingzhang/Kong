//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitUntilWake(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(msg)
}

func startWakeParentAndChild(t *testing.T, svc *Service, projID, engine, model, childTitle, childPrompt string) (agentproto.Session, agentproto.Session) {
	t.Helper()
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   projID,
		Title:       "Parent Coordinator",
		Engine:      engine,
		Model:       model,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	args, _ := json.Marshal(map[string]any{
		"title":          childTitle,
		"prompt":         childPrompt,
		"wake_when_done": true,
	})
	raw, err := svc.HandleSessionStartMCP(context.Background(), parent.ID, args)
	if err != nil {
		t.Fatalf("HandleSessionStartMCP: %v", err)
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.SessionID == "" {
		t.Fatalf("unexpected session_start result: %s (%v)", string(raw), err)
	}
	child, _, ok := svc.FindSession(res.SessionID)
	if !ok {
		t.Fatalf("child session %s missing", res.SessionID)
	}
	return parent, child
}

type wakeFailFirstDriver struct {
	*crossEngineSteerMockDriver
	failRemaining atomic.Int32
}

type wakeFailFirstSession struct {
	ProviderSession
	drv *wakeFailFirstDriver
}

func (d *wakeFailFirstDriver) OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	ps, err := d.crossEngineSteerMockDriver.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &wakeFailFirstSession{ProviderSession: ps, drv: d}, nil
}

func (s *wakeFailFirstSession) StartTurn(ctx context.Context, req ProviderTurnRequest) (string, error) {
	if rem := s.drv.failRemaining.Add(-1); rem >= 0 {
		return "", errors.New("transient start failure")
	}
	return s.ProviderSession.StartTurn(ctx, req)
}

func TestSessionWakeNormalSettlementSkipsTranslationAndWaitsForChildQueue(t *testing.T) {
	t.Run("normal_settlement_delivers_with_skip_translation", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{
			name:            agentproto.EngineCodex,
			onStartEmitPart: "Child output summary",
		}
		svc.RegisterDriver(drv)
		var translatedCalls atomic.Int32
		svc.SetTurnPromptTransform(func(_ context.Context, _, _, prompt string, skip bool) (string, bool, error) {
			if strings.Contains(prompt, agentproto.TurnItemSourceSessionWake) {
				translatedCalls.Add(1)
				return prompt, false, errors.New("translation must be skipped for wake turns")
			}
			return prompt, false, nil
		})

		proj, _, err := svc.AddProject("WakeNormal", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, child := startWakeParentAndChild(t, svc, proj.ID, agentproto.EngineCodex, "gpt-5.3-codex", "Child Worker", "Run job")

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[child.ID] != nil
		}, "child session did not start turn")

		drv.mu.Lock()
		childPS := drv.activeSessions[child.ID]
		drv.mu.Unlock()
		childPS.finishTurn("completed")

		waitUntilWake(t, 3*time.Second, func() bool {
			drv.mu.Lock()
			ps := drv.activeSessions[parent.ID]
			prompts := slices.Clone(drv.startedPrompts)
			drv.mu.Unlock()
			return ps != nil && len(prompts) >= 2 && askFor(svc, child.ID) == nil
		}, "parent did not receive the answer")

		if translatedCalls.Load() != 0 {
			t.Fatalf("expected SkipTranslation=true on session_wake, transform called %d times", translatedCalls.Load())
		}
		drv.mu.Lock()
		lastPrompt := drv.startedPrompts[len(drv.startedPrompts)-1]
		drv.mu.Unlock()
		if !strings.Contains(lastPrompt, agentproto.TurnItemSourceSessionWake) || !strings.Contains(lastPrompt, "Child output summary") {
			t.Fatalf("unexpected wake prompt: %q", lastPrompt)
		}
	})

	t.Run("defers_wake_across_child_queued_followup_turn", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{
			name:            agentproto.EngineCodex,
			onStartEmitPart: "Step finished",
		}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("WakeChildQueue", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, child := startWakeParentAndChild(t, svc, proj.ID, agentproto.EngineCodex, "gpt-5.3-codex", "Multi-Turn Child", "Turn 1")

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[child.ID] != nil
		}, "child turn 1 did not start")

		if _, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
			SessionID:       child.ID,
			Prompt:          "Turn 2 follow-up",
			SkipTranslation: true,
		}); err != nil {
			t.Fatalf("EnqueueTurn on child: %v", err)
		}

		drv.mu.Lock()
		childPS := drv.activeSessions[child.ID]
		drv.mu.Unlock()
		childPS.finishTurn("completed")

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return len(drv.startedPrompts) >= 2 && drv.activeSessions[parent.ID] == nil
		}, "expected child turn 2 to drain without waking parent yet")

		if a := askFor(svc, child.ID); a == nil || a.State != askPending {
			t.Fatalf("expected the ask to stay open while the child drains its queued turn, got %+v", a)
		}

		childPS.finishTurn("completed")
		waitUntilWake(t, 3*time.Second, func() bool {
			drv.mu.Lock()
			ps := drv.activeSessions[parent.ID]
			drv.mu.Unlock()
			return ps != nil && askFor(svc, child.ID) == nil
		}, "parent did not wake after child turn 2 settled")
	})
}

func TestSessionWakeBusyParentQueueAndCrashRecovery(t *testing.T) {
	t.Run("holds_the_answer_until_the_asking_turn_ends", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("WakeBusyParent", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Busy Parent",
			Engine:      agentproto.EngineCodex,
			Model:       "gpt-5.3-codex",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}
		if _, _, err := svc.StartTurnWithOptions(context.Background(), parent.ID, "Parent long turn", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
			t.Fatalf("StartTurn parent: %v", err)
		}
		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[parent.ID] != nil
		}, "parent turn did not start")

		raw, err := svc.HandleSessionStartMCP(context.Background(), parent.ID, json.RawMessage(`{"title":"Child","prompt":"Work","wake_when_done":true}`))
		if err != nil {
			t.Fatalf("HandleSessionStartMCP: %v", err)
		}
		var started struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &started)

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[started.SessionID] != nil
		}, "child turn did not start")

		drv.mu.Lock()
		childPS := drv.activeSessions[started.SessionID]
		parentPS := drv.activeSessions[parent.ID]
		drv.mu.Unlock()
		childPS.finishTurn("completed")

		waitUntilWake(t, 2*time.Second, func() bool {
			a := askFor(svc, started.SessionID)
			return a != nil && a.State == askAnswered && !a.Delivered
		}, "expected the answer to wait for the asking turn")
		if n := len(svc.PendingSystemEvents(parent.ID)) + len(svc.QueuedTurns(parent.ID)); n != 0 {
			t.Fatalf("expected nothing queued on the busy asker, got %d", n)
		}
		if !svc.sessionHasDelegatedWake(parent.ID) {
			t.Fatal("expected sessionHasDelegatedWake(parent) while its answer is on its way")
		}

		parentPS.finishTurn("completed")
		waitUntilWake(t, 3*time.Second, func() bool {
			drv.mu.Lock()
			n := len(drv.startedPrompts)
			drv.mu.Unlock()
			return n >= 3 && askFor(svc, started.SessionID) == nil && len(svc.PendingSystemEvents(parent.ID)) == 0 && len(svc.QueuedTurns(parent.ID)) == 0
		}, "expected the answer to wake the asker once its turn ended")
	})

	t.Run("reconciles_settled_child_after_crash_with_persisted_summary", func(t *testing.T) {
		stateDir := t.TempDir()
		svc, err := New(Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		drv := &crossEngineSteerMockDriver{
			name:            agentproto.DriverClaude,
			onStartEmitPart: "Persisted summary from before crash",
		}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("WakeCrash", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Crash Parent",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}
		if _, _, err := svc.StartTurnWithOptions(context.Background(), parent.ID, "Parent busy", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
			t.Fatalf("StartTurn parent: %v", err)
		}
		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[parent.ID] != nil
		}, "parent turn did not start")

		raw, err := svc.HandleSessionStartMCP(context.Background(), parent.ID, json.RawMessage(`{"title":"Claude Child","prompt":"Analyze","wake_when_done":true}`))
		if err != nil {
			t.Fatalf("HandleSessionStartMCP: %v", err)
		}
		var started struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &started)

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[started.SessionID] != nil
		}, "child turn did not start")
		drv.mu.Lock()
		childPS := drv.activeSessions[started.SessionID]
		drv.mu.Unlock()
		childPS.finishTurn("completed")

		waitUntilWake(t, 2*time.Second, func() bool {
			a := askFor(svc, started.SessionID)
			return a != nil && a.State == askAnswered && !a.Delivered
		}, "expected the answer held for the busy asker before the simulated crash")
		_ = svc.Close()

		svc2, err := New(Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("reopen New: %v", err)
		}
		defer func() { _ = svc2.Close() }()
		drv2 := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
		svc2.RegisterDriver(drv2)
		svc2.ReconcilePendingSessionWakes()

		waitUntilWake(t, 3*time.Second, func() bool {
			drv2.mu.Lock()
			prompts := slices.Clone(drv2.startedPrompts)
			drv2.mu.Unlock()
			return len(prompts) == 1 && askFor(svc2, started.SessionID) == nil
		}, "expected ReconcilePendingSessionWakes to deliver the answer after restart")

		drv2.mu.Lock()
		gotPrompt := drv2.startedPrompts[0]
		drv2.mu.Unlock()
		if !strings.Contains(gotPrompt, "Persisted summary from before crash") {
			t.Fatalf("expected persisted assistant summary in reconciled wake prompt, got %q", gotPrompt)
		}
	})
}

func TestSessionWakeRestartGraceRetriesAndWorktreeFailure(t *testing.T) {
	origGrace := sessionWakeRestartGrace
	origRetries := sessionWakeRetryDelays
	t.Cleanup(func() {
		sessionWakeRestartGrace = origGrace
		sessionWakeRetryDelays = origRetries
	})

	t.Run("restart_interrupted_grace_respects_resume_and_notifies_when_unresumed", func(t *testing.T) {
		sessionWakeRestartGrace = 50 * time.Millisecond
		stateDir := t.TempDir()
		svc, err := New(Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		proj, _, err := svc.AddProject("WakeRestartGrace", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Grace Parent",
			Engine:      agentproto.EngineCodex,
			Model:       "gpt-5.3-codex",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}
		childA, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Resumed Child",
			Engine:    agentproto.EngineCodex,
			Model:     "gpt-5.3-codex",
			Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
		})
		if err != nil {
			t.Fatalf("CreateSession childA: %v", err)
		}
		childB, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Stuck Child",
			Engine:    agentproto.EngineCodex,
			Model:     "gpt-5.3-codex",
			Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
		})
		if err != nil {
			t.Fatalf("CreateSession childB: %v", err)
		}
		for _, id := range []string{childA.ID, childB.ID} {
			if _, _, err := svc.store.UpdateSession(id, func(st *agentproto.Session) {
				st.Status = "running"
			}); err != nil {
				t.Fatalf("mark running %s: %v", id, err)
			}
		}
		_ = svc.Close()

		svc2, err := New(Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("reopen New: %v", err)
		}
		defer func() { _ = svc2.Close() }()
		drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
		svc2.RegisterDriver(drv)
		svc2.ReconcilePendingSessionWakes()

		// Simulate auto-continue resuming childA before grace expires.
		if _, _, err := svc2.store.UpdateSession(childA.ID, func(st *agentproto.Session) {
			st.Status = "running"
			st.InterruptedByRestart = false
		}); err != nil {
			t.Fatalf("resume childA: %v", err)
		}

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			prompts := slices.Clone(drv.startedPrompts)
			drv.mu.Unlock()
			b, _, ok := svc2.FindSession(childB.ID)
			return len(prompts) == 1 && ok && b.Lineage.WakeParentSessionID == ""
		}, "expected childB unresumed interrupt wake after grace")

		// Give extra time to confirm resumed childA did not emit a premature wake.
		time.Sleep(60 * time.Millisecond)
		drv.mu.Lock()
		prompts := slices.Clone(drv.startedPrompts)
		drv.mu.Unlock()
		if len(prompts) != 1 || !strings.Contains(prompts[0], childB.ID) || strings.Contains(prompts[0], childA.ID) {
			t.Fatalf("expected only childB wake, got %v", prompts)
		}
		if a, _, ok := svc2.FindSession(childA.ID); !ok || a.Lineage.WakeParentSessionID != parent.ID {
			t.Fatalf("expected resumed childA to preserve WakeParentSessionID, got %+v", a.Lineage)
		}
	})

	t.Run("retries_transient_enqueue_failure_and_preserves_watcher_on_persistent_failure", func(t *testing.T) {
		sessionWakeRetryDelays = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &wakeFailFirstDriver{crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.EngineCodex}}
		drv.failRemaining.Store(1)
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("WakeRetry", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Retry Parent",
			Engine:      agentproto.EngineCodex,
			Model:       "gpt-5.3-codex",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}
		child1, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Retry Child 1",
			Engine:    agentproto.EngineCodex,
			Model:     "gpt-5.3-codex",
			Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
		})
		if err != nil {
			t.Fatalf("CreateSession child1: %v", err)
		}
		svc.triggerSessionWakeOnDone(child1.ID, "completed", "Recovered on retry")
		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			prompts := slices.Clone(drv.startedPrompts)
			drv.mu.Unlock()
			c, _, ok := svc.FindSession(child1.ID)
			return len(prompts) == 1 && ok && c.Lineage.WakeParentSessionID == ""
		}, "expected transient wake failure to succeed on retry")

		parent2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Retry Parent 2",
			Engine:      agentproto.EngineCodex,
			Model:       "gpt-5.3-codex",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent2: %v", err)
		}
		child2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Retry Child 2",
			Engine:    agentproto.EngineCodex,
			Model:     "gpt-5.3-codex",
			Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent2.ID},
		})
		if err != nil {
			t.Fatalf("CreateSession child2: %v", err)
		}
		drv.failRemaining.Store(10)
		svc.triggerSessionWakeOnDone(child2.ID, "completed", "Still failing")
		waitUntilWake(t, 2*time.Second, func() bool {
			ps := svc.proposalStore()
			ps.mu.RLock()
			inFlight := ps.wakeInFlight[child2.ID]
			ps.mu.RUnlock()
			return !inFlight && drv.failRemaining.Load() <= 7
		}, "expected retries to exhaust and release wakeInFlight")

		if c2, _, ok := svc.FindSession(child2.ID); !ok || c2.Lineage.WakeParentSessionID != parent2.ID {
			t.Fatalf("expected WakeParentSessionID preserved when all retries fail, got %+v", c2.Lineage)
		}
	})

	t.Run("fresh_worktree_launch_answers_the_ask_with_the_checkout_failure", func(t *testing.T) {
		svc := newCheckoutTestService(t)
		drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
		svc.RegisterDriver(drv)
		svc.SetWorktrees(&checkoutTestManager{err: errors.New("checkout boom")})

		proj, _, err := svc.AddProject("WakeWTFail", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "WT Parent",
			Engine:      agentproto.EngineCodex,
			Model:       "gpt-5.3-codex",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}

		raw, err := svc.HandleSessionStartMCP(context.Background(), parent.ID, json.RawMessage(`{"title":"WT Fail","prompt":"Do wt work","use_worktree":true,"wake_when_done":true}`))
		if err != nil {
			t.Fatalf("HandleSessionStartMCP: %v", err)
		}
		var started struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &started)

		if child, _, ok := svc.FindSession(started.SessionID); !ok || child.Lineage.WakeParentSessionID != "" || child.Lineage.SpawnedBySessionID != parent.ID {
			t.Fatalf("expected SpawnedBySessionID set at worktree session creation and no wake watcher, got %+v", child.Lineage)
		}

		waitUntilWake(t, 3*time.Second, func() bool {
			drv.mu.Lock()
			prompts := slices.Clone(drv.startedPrompts)
			drv.mu.Unlock()
			return len(prompts) == 1 && askFor(svc, started.SessionID) == nil
		}, "expected parent wake on worktree checkout failure")

		if childAfter, _, ok := svc.FindSession(started.SessionID); !ok || childAfter.Lineage.SpawnedBySessionID != parent.ID {
			t.Fatalf("expected SpawnedBySessionID=%q preserved after wake, got %+v", parent.ID, childAfter.Lineage)
		}

		drv.mu.Lock()
		gotPrompt := drv.startedPrompts[0]
		drv.mu.Unlock()
		if !strings.Contains(gotPrompt, "status: failed") || !strings.Contains(gotPrompt, "checkout boom") {
			t.Fatalf("expected failed wake prompt with checkout error, got %q", gotPrompt)
		}
	})
}

// Between the end of a session's turn and the start of the turn it wakes in
// the chat that waits for it, the session still counts as at work. A stop of
// an idle server fell into that gap and cut the answer off
// (docs/incidents/2026-12-26-an-update-cut-off-a-helpers-answer.md).
func TestEndOnItsWayCountsAsWork(t *testing.T) {
	origRetries := sessionWakeRetryDelays
	t.Cleanup(func() { sessionWakeRetryDelays = origRetries })
	sessionWakeRetryDelays = []time.Duration{400 * time.Millisecond}
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	drv := &wakeFailFirstDriver{crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.EngineCodex}}
	drv.failRemaining.Store(1) // the chat that waits does not start at once
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("Ending", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Waits", Engine: agentproto.EngineCodex, Model: "gpt-5.3-codex", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	child, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Works", Engine: agentproto.EngineCodex, Model: "gpt-5.3-codex",
		Lineage: &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
	})
	if err != nil {
		t.Fatalf("CreateSession child: %v", err)
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("before anything ran, %d sessions count as at work", got)
	}
	svc.triggerSessionWakeOnDone(child.ID, "completed", "Done.")
	// Neither session has a turn now: the first start of the chat failed and
	// the next try is 400 ms away.
	if svc.hasActiveOrStartingTurn(parent.ID) || svc.hasActiveOrStartingTurn(child.ID) {
		t.Fatal("a turn runs, so this test shows nothing")
	}
	if _, on := svc.activeSessionIDs(time.Now())[child.ID]; !on {
		t.Fatal("the session whose end is on its way counts as idle: a stop of the server would lose its answer")
	}
	waitUntilWake(t, 3*time.Second, func() bool {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		return len(drv.startedPrompts) == 1
	}, "the chat that waited never heard of the end")
	waitUntilWake(t, 3*time.Second, func() bool {
		_, on := svc.activeSessionIDs(time.Now())[child.ID]
		return !on
	}, "the session still counts as at work after its end arrived")

	// The same holds however often the end is held, and a release counts once.
	a, b := svc.holdEnding(child.ID), svc.holdEnding(child.ID)
	a()
	a()
	if _, on := svc.activeSessionIDs(time.Now())[child.ID]; !on {
		t.Fatal("one release ended two holds")
	}
	b()
	if _, on := svc.activeSessionIDs(time.Now())[child.ID]; on {
		t.Fatal("the session counts as at work with no end on its way")
	}
}

func TestAutomatedTurnsSkipTranslation(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc.RegisterDriver(drv)
	var translatedPrompts []string
	svc.SetTurnPromptTransform(func(_ context.Context, _, _, prompt string, skip bool) (string, bool, error) {
		translatedPrompts = append(translatedPrompts, prompt)
		return prompt, false, errors.New("automated prompt should skip translation")
	})

	proj, _, err := svc.AddProject("SkipTrans", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Parent",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}

	// 1. session_start sets SkipTranslation: true
	if _, err := svc.HandleSessionStartMCP(context.Background(), parent.ID, json.RawMessage(`{"title":"Started Child","prompt":"Run automated child"}`)); err != nil {
		t.Fatalf("session_start: %v", err)
	}
	waitUntilWake(t, 2*time.Second, func() bool {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		return len(drv.startedPrompts) >= 1
	}, "expected session_start turn to start without translation")

	// 2. session_send with <kong_system_event> sets SkipTranslation: true
	target, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Target",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession target: %v", err)
	}
	sendRaw, _ := json.Marshal(map[string]any{
		"session_id": target.ID,
		"action":     "message",
		"prompt":     "Sync update",
	})
	if _, err := svc.HandleSessionSendMCP(context.Background(), parent.ID, sendRaw); err != nil {
		t.Fatalf("session_send: %v", err)
	}
	waitUntilWake(t, 2*time.Second, func() bool {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		return len(drv.startedPrompts) >= 2
	}, "expected session_send system event to start without translation")

	// 3. WakeSession sets SkipTranslation: true
	if err := svc.WakeSession(context.Background(), target.ID, "Wake prompt", nil, nil); err != nil {
		t.Fatalf("WakeSession: %v", err)
	}

	// 4. dispatchScheduledTaskRun (new_thread) sets SkipTranslation: true
	if _, _, err := svc.dispatchScheduledTaskRun(context.Background(), agentproto.ScheduledRun{Task: agentproto.ScheduledTask{
		ID:          "sched-1",
		ProjectID:   proj.ID,
		Title:       "Scheduled",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		ThreadMode:  agentproto.ScheduledThreadModeNewThread,
	}, Prompt: "Run nightly scan"}); err != nil {
		t.Fatalf("dispatchScheduledTaskRun: %v", err)
	}

	if len(translatedPrompts) != 0 {
		t.Fatalf("expected automated prompts to bypass translation, got %v", translatedPrompts)
	}
}

func TestSubagentIdleParentWakeRollbackAndRetry(t *testing.T) {
	origYield := subagentIdleWakeYieldDelay
	origRetry := subagentIdleWakeRetryDelay
	subagentIdleWakeYieldDelay = 15 * time.Millisecond
	subagentIdleWakeRetryDelay = 15 * time.Millisecond
	t.Cleanup(func() {
		subagentIdleWakeYieldDelay = origYield
		subagentIdleWakeRetryDelay = origRetry
	})

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &wakeFailFirstDriver{crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.EngineCodex}}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("SubagentWake", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Parent",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	child, _, _, err := svc.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-parent",
		ThreadID:        "th-sub-1",
		AgentPath:       "/root/worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Busy during yield rolls back wokenSubagents key instead of poisoning it.
	svc.subagents.subagentMu.Lock()
	if svc.subagents.wokenSubagents == nil {
		svc.subagents.wokenSubagents = make(map[string]int64)
	}
	svc.subagents.wokenSubagents["turn-parent\x00th-sub-1"] = time.Now().UnixMilli()
	svc.subagents.subagentMu.Unlock()
	if _, _, err := svc.store.UpdateSession(parent.ID, func(st *agentproto.Session) { st.Status = "running" }); err != nil {
		t.Fatal(err)
	}
	svc.sched.schedWG.Add(1)
	svc.runSubagentIdleParentWake("turn-parent\x00th-sub-1", func() int64 {
		svc.subagents.subagentMu.Lock()
		defer svc.subagents.subagentMu.Unlock()
		return svc.subagents.wokenSubagents["turn-parent\x00th-sub-1"]
	}(), parent.ID, child.ActiveNativeThreadID(), "Wake parent", agentproto.SubagentStateMeta{})
	svc.subagents.subagentMu.Lock()
	_, stillReserved := svc.subagents.wokenSubagents["turn-parent\x00th-sub-1"]
	svc.subagents.subagentMu.Unlock()
	if stillReserved {
		t.Fatal("expected wokenSubagents key released when parent became busy before wake")
	}

	// 2. Transient StartTurn failure retries once and wakes parent.
	if _, _, err := svc.store.UpdateSession(parent.ID, func(st *agentproto.Session) { st.Status = "idle" }); err != nil {
		t.Fatal(err)
	}
	drv.failRemaining.Store(1)
	ts := time.Now().UnixMilli()
	svc.subagents.subagentMu.Lock()
	svc.subagents.wokenSubagents["turn-parent\x00th-sub-1"] = ts
	svc.subagents.subagentMu.Unlock()
	svc.sched.schedWG.Add(1)
	svc.runSubagentIdleParentWake("turn-parent\x00th-sub-1", ts, parent.ID, child.ActiveNativeThreadID(), "Retry subagent wake", agentproto.SubagentStateMeta{})

	drv.mu.Lock()
	gotPrompts := slices.Clone(drv.startedPrompts)
	drv.mu.Unlock()
	if len(gotPrompts) != 1 || !strings.Contains(gotPrompts[0], "Retry subagent wake") {
		t.Fatalf("expected transient failure retry to wake parent once, got %v", gotPrompts)
	}
}

func TestSessionSpawnedLineageDurability(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	proj, _, err := svc.AddProject("SpawnLineage", t.TempDir())
	if err != nil {
		_ = svc.Close()
		t.Fatalf("AddProject: %v", err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Parent",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		_ = svc.Close()
		t.Fatalf("CreateSession parent: %v", err)
	}

	// 1. Creating a session with WakeParentSessionID populates SpawnedBySessionID immediately.
	child1, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Legacy Wake Child",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.3-codex",
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
	})
	if err != nil {
		_ = svc.Close()
		t.Fatalf("CreateSession child1: %v", err)
	}
	if child1.Lineage.SpawnedBySessionID != parent.ID || child1.Lineage.WakeParentSessionID != parent.ID {
		_ = svc.Close()
		t.Fatalf("expected SpawnedBySessionID and WakeParentSessionID set at creation, got %+v", child1.Lineage)
	}

	// 2. Simulate legacy persisted row with empty SpawnedBySessionID and verify backfill on reopen.
	if _, _, changed, err := svc.store.UpdateSessionAny(child1.ID, false, func(st *agentproto.Session) bool {
		st.Lineage.SpawnedBySessionID = ""
		return true
	}); err != nil || !changed {
		_ = svc.Close()
		t.Fatalf("clear legacy SpawnedBySessionID: changed=%v err=%v", changed, err)
	}
	_ = svc.Close()

	var indexNotifs atomic.Int32
	svc2, err := New(Options{
		StateDir: stateDir,
		OnIndexChanged: func(agentproto.IndexSnapshot) {
			indexNotifs.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("reopen New: %v", err)
	}
	defer func() { _ = svc2.Close() }()

	reloaded, _, ok := svc2.FindSession(child1.ID)
	if !ok || reloaded.Lineage.SpawnedBySessionID != parent.ID || reloaded.Lineage.WakeParentSessionID != parent.ID {
		t.Fatalf("expected legacy child1 backfilled on load, got %+v", reloaded.Lineage)
	}
	svc2.consumeSessionWakeWatcher(child1.ID, parent.ID)
	afterConsume, _, ok := svc2.FindSession(child1.ID)
	if !ok || afterConsume.Lineage.WakeParentSessionID != "" || afterConsume.Lineage.SpawnedBySessionID != parent.ID {
		t.Fatalf("expected consume after backfill to preserve SpawnedBySessionID=%q, got %+v", parent.ID, afterConsume.Lineage)
	}

	// 3. Direct consumeSessionWakeWatcher on a session missing SpawnedBySessionID backfills and notifies.
	child2, _, err := svc2.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Direct Consume Child",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.3-codex",
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
	})
	if err != nil {
		t.Fatalf("CreateSession child2: %v", err)
	}
	if _, _, _, err := svc2.store.UpdateSessionAny(child2.ID, false, func(st *agentproto.Session) bool {
		st.Lineage.SpawnedBySessionID = ""
		return true
	}); err != nil {
		t.Fatalf("clear child2 SpawnedBySessionID: %v", err)
	}
	indexNotifs.Store(0)
	svc2.consumeSessionWakeWatcher(child2.ID, parent.ID)
	if indexNotifs.Load() == 0 {
		t.Fatal("expected consumeSessionWakeWatcher to trigger OnIndexChanged")
	}
	c2After, _, ok := svc2.FindSession(child2.ID)
	if !ok || c2After.Lineage.WakeParentSessionID != "" || c2After.Lineage.SpawnedBySessionID != parent.ID {
		t.Fatalf("expected direct consume to preserve SpawnedBySessionID=%q and clear wake, got %+v", parent.ID, c2After.Lineage)
	}

	// 4. clearSessionWakeWatcher preserves SpawnedBySessionID when called on child or parent.
	child3, _, err := svc2.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Clear Child",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.3-codex",
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
	})
	if err != nil {
		t.Fatalf("CreateSession child3: %v", err)
	}
	child4, _, err := svc2.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Clear Parent Target",
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.3-codex",
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: parent.ID},
	})
	if err != nil {
		t.Fatalf("CreateSession child4: %v", err)
	}
	for _, cid := range []string{child3.ID, child4.ID} {
		if _, _, _, err := svc2.store.UpdateSessionAny(cid, false, func(st *agentproto.Session) bool {
			st.Lineage.SpawnedBySessionID = ""
			return true
		}); err != nil {
			t.Fatalf("clear SpawnedBySessionID for %s: %v", cid, err)
		}
	}
	indexNotifs.Store(0)
	svc2.clearSessionWakeWatcher(child3.ID)
	if indexNotifs.Load() == 0 {
		t.Fatal("expected clearSessionWakeWatcher(child) to trigger OnIndexChanged")
	}
	c3After, _, ok := svc2.FindSession(child3.ID)
	if !ok || c3After.Lineage.WakeParentSessionID != "" || c3After.Lineage.SpawnedBySessionID != parent.ID {
		t.Fatalf("expected clearSessionWakeWatcher(child) to preserve SpawnedBySessionID=%q, got %+v", parent.ID, c3After.Lineage)
	}

	indexNotifs.Store(0)
	svc2.clearSessionWakeWatcher(parent.ID)
	if indexNotifs.Load() == 0 {
		t.Fatal("expected clearSessionWakeWatcher(parent) to trigger OnIndexChanged")
	}
	c4After, _, ok := svc2.FindSession(child4.ID)
	if !ok || c4After.Lineage.WakeParentSessionID != "" || c4After.Lineage.SpawnedBySessionID != parent.ID {
		t.Fatalf("expected clearSessionWakeWatcher(parent) to preserve SpawnedBySessionID=%q, got %+v", parent.ID, c4After.Lineage)
	}
}
