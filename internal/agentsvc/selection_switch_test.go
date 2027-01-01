//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

type selectionSwitchTestDriver struct {
	*crossEngineSteerMockDriver
	caps agentproto.ProviderCapabilities
}

func (d *selectionSwitchTestDriver) Capabilities() agentproto.ProviderCapabilities {
	return d.caps
}

func newSelectionSwitchTestService(
	t *testing.T,
	engine string,
	caps agentproto.ProviderCapabilities,
) (*Service, *crossEngineSteerMockDriver, agentproto.Session) {
	t.Helper()
	driverName := agentproto.DriverCodex
	model := "gpt-a"
	if engine == agentproto.EngineClaude {
		driverName = agentproto.DriverClaude
		model = "claude-a"
	}
	base := &crossEngineSteerMockDriver{name: driverName}
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	svc.RegisterDriver(&selectionSwitchTestDriver{crossEngineSteerMockDriver: base, caps: caps})
	project, _, err := svc.AddProject("selection-switch", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       project.ID,
		Engine:          engine,
		Model:           model,
		ReasoningEffort: "low",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, turnID, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "work", agentproto.TurnOptions{
		Translation: agentproto.TranslationSkip,
	}); err != nil || turnID == "" {
		t.Fatalf("StartTurnWithOptions: turn=%q err=%v", turnID, err)
	}
	sess, _, _ = svc.store.FindSession(sess.ID)
	return svc, base, sess
}

func selectionSwitchActiveTurn(driver *crossEngineSteerMockDriver, sessionID string) string {
	driver.mu.Lock()
	ps := driver.activeSessions[sessionID]
	driver.mu.Unlock()
	if ps == nil {
		return ""
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.activeTurnID
}

func TestSteerSameEngineModelSwitchPersistsLatestSelection(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	pending := sess.UserSelection.Clone()
	pending.Model = "claude-b"
	pending.Effort = "high"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("stage pending selection: %v", err)
	}

	var (
		mu      sync.Mutex
		steers  []ProviderTurnRequest
		hookErr error
	)
	driver.steerHook = func(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
		mu.Lock()
		steers = append(steers, req)
		err := hookErr
		mu.Unlock()
		if err != nil {
			return "", false, err
		}
		turnID := selectionSwitchActiveTurn(driver, sess.ID)
		return turnID, true, nil
	}

	updated, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err != nil || !steered || turnID == "" {
		t.Fatalf("SteerTurnDetailed: turn=%q steered=%v err=%v", turnID, steered, err)
	}
	mu.Lock()
	gotSteers := append([]ProviderTurnRequest(nil), steers...)
	mu.Unlock()
	if len(gotSteers) != 1 {
		t.Fatalf("expected one live steer, got %d", len(gotSteers))
	}
	if gotSteers[0].Model != "claude-b" || gotSteers[0].Profile.Model != "claude-b" ||
		gotSteers[0].Effort != "high" || gotSteers[0].Profile.Effort != "high" {
		t.Fatalf("steer did not carry the latest selection: %+v", gotSteers[0])
	}
	driver.mu.Lock()
	startCount := len(driver.startedPrompts)
	interrupts := driver.interruptCalls
	driver.mu.Unlock()
	if startCount != 1 || interrupts != 0 {
		t.Fatalf("same-engine model switch must stay in the live turn, starts=%d interrupts=%d", startCount, interrupts)
	}
	if updated.EffectiveUserSelection().Model != "claude-b" || updated.PendingSelection != nil {
		t.Fatalf("returned session still exposes the old selection: %+v", updated.EffectiveUserSelection())
	}
	stored, _, ok := svc.store.FindSession(sess.ID)
	if !ok || stored.UserSelection.Model != "claude-b" || stored.UserSelection.Effort != "high" || stored.PendingSelection != nil {
		t.Fatalf("steer success did not persist the latest selection: %+v", stored)
	}
	svc.providers.providerMu.Lock()
	managed := svc.providers.providerSessions[sess.ID]
	managedModel := ""
	if managed != nil {
		managedModel = managed.model
	}
	svc.providers.providerMu.Unlock()
	if managedModel != "claude-b" {
		t.Fatalf("managed provider model = %q, want claude-b", managedModel)
	}
}

func TestSelectionChangeUpdatesActiveTurnProfileForAutoRetry(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
		Effort: "high",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	latest, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	turnID := selectionSwitchActiveTurn(driver, sess.ID)
	if turnID == "" {
		t.Fatal("active turn not found")
	}
	svc.sched.schedMu.Lock()
	tr := svc.sched.turnTrackBySess[sess.ID]
	svc.sched.schedMu.Unlock()
	outcome := svc.buildTurnOutcome(sess.ID, turnID, "failed", "503 overloaded", 10, tr, latest)
	if outcome.ActiveProfile.Model != "claude-b" || outcome.ActiveProfile.Effort != "high" {
		t.Fatalf("automatic retry kept the stale turn profile: %+v", outcome.ActiveProfile)
	}
}

func TestPendingSelectionWinsForAutoRetryOutcome(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineCodex,
		Model:  "gpt-b",
		Effort: "high",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	latest, _, ok := svc.store.FindSession(sess.ID)
	if !ok || latest.PendingSelection == nil {
		t.Fatalf("cross-engine selection was not staged: %+v", latest.PendingSelection)
	}
	turnID := selectionSwitchActiveTurn(driver, sess.ID)
	if turnID == "" {
		t.Fatal("active turn not found")
	}
	svc.sched.schedMu.Lock()
	tr := svc.sched.turnTrackBySess[sess.ID]
	svc.sched.schedMu.Unlock()
	outcome := svc.buildTurnOutcome(sess.ID, turnID, "failed", "503 overloaded", 10, tr, latest)
	if got := agentproto.EngineForProfile(outcome.ActiveProfile); got != agentproto.EngineCodex ||
		outcome.ActiveProfile.Model != "gpt-b" {
		t.Fatalf("automatic retry ignored the staged selection: %+v", outcome.ActiveProfile)
	}
}

func TestSteerFailureKeepsPendingSelection(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	pending := sess.UserSelection.Clone()
	pending.Model = "claude-b"
	pending.Effort = "high"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("stage pending selection: %v", err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return "", false, errors.New("steer rejected")
	}

	_, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err == nil || steered {
		t.Fatalf("expected steer failure, got steered=%v err=%v", steered, err)
	}
	stored, _, ok := svc.store.FindSession(sess.ID)
	if !ok || stored.PendingSelection == nil || stored.PendingSelection.Model != "claude-b" {
		t.Fatalf("failed steer cleared the pending selection: %+v", stored)
	}
	if stored.UserSelection.Model != "claude-a" {
		t.Fatalf("failed steer changed the live selection: %+v", stored.UserSelection)
	}
	svc.providers.providerMu.Lock()
	managed := svc.providers.providerSessions[sess.ID]
	managedModel := ""
	if managed != nil {
		managedModel = managed.model
	}
	svc.providers.providerMu.Unlock()
	if managedModel != "claude-a" {
		t.Fatalf("failed steer changed managed model to %q", managedModel)
	}
}

func TestSteerSelectionRetargetsQueuedTurns(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	enqueued, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "queued follow-up",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-a",
		ReasoningEffort: "low",
		SkipTranslation: true,
	})
	if err != nil || enqueued.Queued == nil {
		t.Fatalf("EnqueueTurn: %+v err=%v", enqueued, err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return selectionSwitchActiveTurn(driver, sess.ID), true, nil
	}

	if _, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	}); err != nil || !steered {
		t.Fatalf("SteerTurnDetailed: steered=%v err=%v", steered, err)
	}

	queued := svc.QueuedTurns(sess.ID)
	if len(queued) != 1 || queued[0].Engine != agentproto.EngineClaude ||
		queued[0].Model != "claude-b" || queued[0].ReasoningEffort != "high" {
		t.Fatalf("queued turn did not follow the steered selection: %+v", queued)
	}
}

func TestSteerSelectionPreservesNewerPickDuringSteer(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	if _, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "queued follow-up",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-a",
		ReasoningEffort: "low",
		SkipTranslation: true,
	}); err != nil {
		t.Fatalf("EnqueueTurn: %v", err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
			Engine: agentproto.EngineClaude,
			Model:  "claude-c",
			Effort: "max",
		}); err != nil {
			return "", false, err
		}
		return selectionSwitchActiveTurn(driver, sess.ID), true, nil
	}

	updated, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err != nil || !steered {
		t.Fatalf("SteerTurnDetailed: steered=%v err=%v", steered, err)
	}
	if got := updated.EffectiveUserSelection(); got.Model != "claude-c" || got.Effort != "max" {
		t.Fatalf("steer overwrote a newer pick: %+v", got)
	}
	stored, _, ok := svc.store.FindSession(sess.ID)
	if !ok || stored.UserSelection.Model != "claude-c" || stored.UserSelection.Effort != "max" {
		t.Fatalf("newer pick was not preserved: %+v", stored)
	}
	queued := svc.QueuedTurns(sess.ID)
	if len(queued) != 1 || queued[0].Model != "claude-c" || queued[0].ReasoningEffort != "max" {
		t.Fatalf("queued turn did not follow the newer pick: %+v", queued)
	}
	svc.providers.providerMu.Lock()
	managed := svc.providers.providerSessions[sess.ID]
	managedModel := ""
	if managed != nil {
		managedModel = managed.model
	}
	svc.providers.providerMu.Unlock()
	if managedModel != "claude-b" {
		t.Fatalf("live provider model = %q, want the steered model claude-b", managedModel)
	}
}

func TestSteerLiveEngineClearsSupersededCrossEnginePendingSelection(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineCodex,
		Model:  "gpt-staged",
		Effort: "high",
	}); err != nil {
		t.Fatalf("stage cross-engine selection: %v", err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return selectionSwitchActiveTurn(driver, sess.ID), true, nil
	}

	updated, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Use the live engine",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err != nil || !steered {
		t.Fatalf("SteerTurnDetailed: steered=%v err=%v", steered, err)
	}
	if updated.PendingSelection != nil {
		t.Fatalf("superseded cross-engine selection survived the steer: %+v", updated.PendingSelection)
	}
	got := updated.EffectiveUserSelection()
	if agentproto.EngineForProfile(got) != agentproto.EngineClaude ||
		got.Model != "claude-b" || got.Effort != "high" {
		t.Fatalf("steer effective selection = %+v", got)
	}
}

func TestSteerUnchangedLiveSelectionClearsSupersededCrossEnginePendingSelection(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineCodex,
		Model:  "gpt-staged",
		Effort: "high",
	}); err != nil {
		t.Fatalf("stage cross-engine selection: %v", err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return selectionSwitchActiveTurn(driver, sess.ID), true, nil
	}

	updated, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Keep using the live engine",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-a",
		ReasoningEffort: "low",
		SkipTranslation: true,
	})
	if err != nil || !steered {
		t.Fatalf("SteerTurnDetailed: steered=%v err=%v", steered, err)
	}
	if updated.PendingSelection != nil {
		t.Fatalf("superseded cross-engine selection survived an unchanged live steer: %+v", updated.PendingSelection)
	}
	got := updated.EffectiveUserSelection()
	if agentproto.EngineForProfile(got) != agentproto.EngineClaude ||
		got.Model != "claude-a" || got.Effort != "low" {
		t.Fatalf("steer effective selection = %+v", got)
	}
}

func TestNonSteerableModelSwitchRestartsWithLatestSelection(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineCodex, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineCodex))
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.UserSelection.Model = "gpt-b"
		st.UserSelection.Effort = "high"
	}); err != nil {
		t.Fatalf("stage latest selection: %v", err)
	}
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		t.Fatal("Codex model switch must not call live steer")
		return "", false, nil
	}

	updated, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineCodex,
		Model:           "gpt-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err != nil || steered || turnID == "" {
		t.Fatalf("restart switch: turn=%q steered=%v err=%v", turnID, steered, err)
	}
	driver.mu.Lock()
	interrupts := driver.interruptCalls
	models := append([]string(nil), driver.startedModels...)
	driver.mu.Unlock()
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want 1", interrupts)
	}
	if len(models) != 2 || models[1] != "gpt-b" {
		t.Fatalf("restart did not use the latest model: %+v", models)
	}
	if updated.EffectiveUserSelection().Model != "gpt-b" {
		t.Fatalf("restart returned stale selection: %+v", updated.EffectiveUserSelection())
	}
}

func TestSteerSelectionFallsBackToRestartWhenLiveSwitchRejected(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return "", false, fmt.Errorf("live switch: %w", ErrSelectionSwitchRequiresRestart)
	}

	updated, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:            sess.ID,
		Prompt:               "Continue",
		Engine:               agentproto.EngineClaude,
		Model:                "claude-b",
		ReasoningEffort:      "high",
		SkipTranslation:      true,
		ForceSelectionSwitch: true,
	})
	if err != nil || steered || turnID == "" {
		t.Fatalf("restart fallback: turn=%q steered=%v err=%v", turnID, steered, err)
	}
	driver.mu.Lock()
	interrupts := driver.interruptCalls
	models := append([]string(nil), driver.startedModels...)
	driver.mu.Unlock()
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want 1", interrupts)
	}
	if len(models) < 2 || models[len(models)-1] != "claude-b" {
		t.Fatalf("restart did not use the latest model: %+v", models)
	}
	if updated.EffectiveUserSelection().Model != "claude-b" {
		t.Fatalf("restart returned stale selection: %+v", updated.EffectiveUserSelection())
	}
}

func TestConfirmedSelectionSwitchInterruptsBackgroundWork(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	driver.hasBgTasks = true
	driver.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
		return "", false, fmt.Errorf("live switch: %w", ErrSelectionSwitchRequiresRestart)
	}

	_, _, _, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Continue",
		Engine:          agentproto.EngineClaude,
		Model:           "claude-b",
		ReasoningEffort: "high",
		SkipTranslation: true,
	})
	if err == nil || !strings.Contains(err.Error(), "background agents or commands") {
		t.Fatalf("unconfirmed switch error = %v, want background guard", err)
	}
	driver.mu.Lock()
	interrupts := driver.interruptCalls
	driver.mu.Unlock()
	if interrupts != 0 {
		t.Fatalf("unconfirmed switch interrupted %d times", interrupts)
	}

	updated, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID:            sess.ID,
		Prompt:               "Continue",
		Engine:               agentproto.EngineClaude,
		Model:                "claude-b",
		ReasoningEffort:      "high",
		SkipTranslation:      true,
		ForceSelectionSwitch: true,
	})
	if err != nil || steered || turnID == "" {
		t.Fatalf("confirmed switch: turn=%q steered=%v err=%v", turnID, steered, err)
	}
	driver.mu.Lock()
	interrupts = driver.interruptCalls
	driver.mu.Unlock()
	if interrupts != 1 {
		t.Fatalf("confirmed switch interrupts = %d, want 1", interrupts)
	}
	if updated.EffectiveUserSelection().Model != "claude-b" {
		t.Fatalf("confirmed switch kept stale selection: %+v", updated.EffectiveUserSelection())
	}
}

func TestForceModelMakesEmptySelectionAuthoritative(t *testing.T) {
	sess := agentproto.Session{
		ID: "sess-force-model",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-a",
			Effort:             "low",
		},
	}
	target := steerTargetSelection(sess, agentproto.StartTurnOptions{
		Engine:     agentproto.EngineCodex,
		ForceModel: true,
	})
	if target.Model != "" {
		t.Fatalf("force_model did not clear the model: %q", target.Model)
	}
	live := agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-a",
		Effort:             "low",
	}
	if !selectionSwitchRequired(target, live, true) {
		t.Fatal("authoritative empty model must count as a selection change")
	}
	if selectionSwitchRequired(target, live, false) {
		t.Fatal("empty model without force_model must inherit the live model")
	}
}

func TestSelectionSwitchDoesNotSteerProviderInstanceChanges(t *testing.T) {
	snap := liveProviderSelectionSnapshot{
		available: true,
		engine:    agentproto.EngineClaude,
		profile: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
			Model:              "claude-a",
		},
		caps: agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude),
	}
	target := agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:work", Model: "claude-b"}
	if !selectionSwitchRequired(target, snap.profile, false) {
		t.Fatal("the change was not detected")
	}
	if canSteerSelectionSwitch(target, snap.profile, snap) {
		t.Fatal("the change must restart rather than steer")
	}
}

func TestPrepareTurnPlanPreservesCustomProviderInstance(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	project, _, err := svc.AddProject("instance", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.UserSelection.ProviderInstanceID = "claude:work"
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	sess, _, _ = svc.store.FindSession(sess.ID)
	got, err := svc.prepareTurnPlanAndProfile(context.Background(), sess, project, agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
	})
	if err != nil {
		t.Fatalf("prepareTurnPlanAndProfile: %v", err)
	}
	if got.effProfile.ProviderInstanceID != "claude:work" || got.effProfile.Model != "claude-b" {
		t.Fatalf("same-engine explicit options reset the provider instance: %+v", got.effProfile)
	}
}

func TestUsageLimitRecoveryTracksEffectiveSelection(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	project, _, err := svc.AddProject("usage-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	pending := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-b",
	})
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "error"
		st.LastErrorClass = "usage_limit"
		st.LastError = "429"
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	resetAt := now.Add(time.Hour).Format(time.RFC3339)
	svc.maybeArmUsageLimitRecovery(sess.ID, "429", resetAt)
	stored, _, ok := svc.store.FindSession(sess.ID)
	if !ok || stored.UsageLimitRecovery == nil ||
		stored.UsageLimitRecovery.Engine != agentproto.EngineCodex ||
		stored.UsageLimitRecovery.Model != "gpt-b" {
		t.Fatalf("recovery arm ignored the latest selection: %+v", stored.UsageLimitRecovery)
	}

	pending.Model = "gpt-c"
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("UpdateSession pending: %v", err)
	}
	svc.sched.usageLimitRecovery.rearmFromStore()
	stored, _, _ = svc.store.FindSession(sess.ID)
	if stored.UsageLimitRecovery == nil || stored.UsageLimitRecovery.Model != "gpt-c" {
		t.Fatalf("recovery rearm ignored the latest selection: %+v", stored.UsageLimitRecovery)
	}
}

type selectionSwitchLoadedACPTestDriver struct {
	*selectionSwitchTestDriver
	loaded map[string]bool
}

func (d *selectionSwitchLoadedACPTestDriver) IsThreadLoaded(threadID string) bool {
	return d.loaded[threadID]
}

func TestLiveSessionSnapshotUsesEffectiveSelection(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	driver := &selectionSwitchLoadedACPTestDriver{
		selectionSwitchTestDriver: &selectionSwitchTestDriver{
			crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.DriverACP},
		},
		loaded: map[string]bool{"agy-thr": true},
	}
	svc.RegisterDriver(driver)
	sess := agentproto.Session{
		ID: "sess-live-selection",
		UserSelection: agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverACP,
			ProviderInstanceID: "acp:antigravity",
			Model:              "gemini-a",
		}),
		PendingSelection: func() *agentproto.ExecutionProfile {
			p := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
				Driver:             agentproto.DriverACP,
				ProviderInstanceID: "acp:antigravity",
				Model:              "gemini-b",
				Effort:             "high",
			})
			return &p
		}(),
	}
	sess.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "agy-thr", 1)
	snap := svc.liveSessionSnapshot(sess.ID, sess)
	if !snap.Active || snap.Model != "gemini-b" || snap.Effort != "high" {
		t.Fatalf("live snapshot ignored effective selection: %+v", snap)
	}
}

func TestSessionUpdatePatchKeepsPendingSelection(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	project, _, err := svc.AddProject("mcp-pending", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	pending := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-b",
	})
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	raw := json.RawMessage(`{"session_id":"` + sess.ID + `","model":"gpt-c","reasoning_effort":"high"}`)
	if _, err := svc.HandleSessionUpdateMCP(context.Background(), "", raw); err != nil {
		t.Fatalf("HandleSessionUpdateMCP: %v", err)
	}
	stored, _, _ := svc.store.FindSession(sess.ID)
	if stored.PendingSelection == nil || stored.PendingSelection.Model != "gpt-c" ||
		stored.PendingSelection.Effort != "high" {
		t.Fatalf("MCP patch did not update pending selection: %+v", stored.PendingSelection)
	}
	if stored.UserSelection.Model != "claude-a" {
		t.Fatalf("MCP patch touched live selection: %+v", stored.UserSelection)
	}
}

func TestManagedLifecycleTurnPersistsLatestSelection(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	project, _, err := svc.AddProject("managed-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	target := sess.UserSelection.Clone()
	target.Model = "claude-b"
	target.Effort = "high"
	ps := &crossEngineSteerMockSession{
		cfg: ProviderSessionConfig{
			SessionID: sess.ID,
			Profile:   target,
		},
		drv:   &crossEngineSteerMockDriver{name: agentproto.DriverClaude},
		alive: true,
	}
	_, _, err = svc.startManagedLifecycleProviderTurn(context.Background(), managedLifecycleTurnInput{
		ps:                  ps,
		sess:                sess,
		prompt:              "Continue",
		opts:                agentproto.TurnOptions{Translation: agentproto.TranslationSkip},
		effProfile:          target,
		isScheduledOverride: false,
	})
	if err != nil {
		t.Fatalf("startManagedLifecycleProviderTurn: %v", err)
	}
	stored, _, _ := svc.store.FindSession(sess.ID)
	if stored.UserSelection.Model != "claude-b" || stored.UserSelection.Effort != "high" || stored.PendingSelection != nil {
		t.Fatalf("managed lifecycle did not persist the latest selection: %+v", stored)
	}
}

func TestManagedLifecycleTurnPreservesNewerSelectionDuringStart(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	project, _, err := svc.AddProject("managed-race", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	newer := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-b",
		Effort:             "high",
	})
	var stageErr error
	driver := &crossEngineSteerMockDriver{
		name: agentproto.DriverClaude,
		onStartHook: func() {
			if _, _, stageErr = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
				st.PendingSelection = &newer
			}); stageErr != nil {
				return
			}
		},
	}
	ps := &crossEngineSteerMockSession{
		cfg: ProviderSessionConfig{
			SessionID: sess.ID,
			Profile:   sess.UserSelection,
		},
		drv:   driver,
		alive: true,
	}
	applied := sess.UserSelection.Clone()
	if _, _, err := svc.startManagedLifecycleProviderTurn(context.Background(), managedLifecycleTurnInput{
		ps:                  ps,
		sess:                sess,
		prompt:              "Continue",
		opts:                agentproto.TurnOptions{Translation: agentproto.TranslationSkip},
		effProfile:          applied,
		isScheduledOverride: false,
	}); err != nil {
		t.Fatalf("startManagedLifecycleProviderTurn: %v", err)
	}
	if stageErr != nil {
		t.Fatalf("stage newer selection: %v", stageErr)
	}
	stored, _, ok := svc.store.FindSession(sess.ID)
	if !ok || stored.PendingSelection == nil ||
		stored.PendingSelection.Model != "gpt-b" ||
		stored.UserSelection.Model != "claude-a" {
		t.Fatalf("turn start overwrote the newer selection: %+v", stored)
	}
}

func TestSideChatInheritsEffectiveSelection(t *testing.T) {
	svc, _, parent := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	pending := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-b",
		Effort:             "high",
	})
	if _, _, err := svc.store.UpdateSession(parent.ID, func(st *agentproto.Session) {
		st.PendingSelection = &pending
	}); err != nil {
		t.Fatalf("stage pending selection: %v", err)
	}

	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatalf("CreateSideChat: %v", err)
	}
	if agentproto.EngineForProfile(side.UserSelection) != agentproto.EngineCodex ||
		side.UserSelection.Model != "gpt-b" || side.UserSelection.Effort != "high" {
		t.Fatalf("side chat inherited the stale selection: %+v", side.UserSelection)
	}
}

// The user picked another agent or model "from the next turn": messages into
// the running turn leave it on what it runs on, and the pick waits for its end.
func TestNextTurnPickLeavesTheRunningTurnAlone(t *testing.T) {
	for _, pick := range []agentproto.SessionSelectionUpdate{
		{Engine: agentproto.EngineClaude, Model: "claude-b", Effort: "high", NextTurn: true},
		{Engine: agentproto.EngineCodex, Model: "gpt-b", Effort: "high", NextTurn: true},
	} {
		t.Run(pick.Engine, func(t *testing.T) {
			svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
			var steers []ProviderTurnRequest
			driver.steerHook = func(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
				steers = append(steers, req)
				return selectionSwitchActiveTurn(driver, sess.ID), true, nil
			}
			if _, _, err := svc.SetSessionSelectionFull(sess.ID, pick); err != nil {
				t.Fatalf("SetSessionSelectionFull: %v", err)
			}
			// The chat sends the pick along with every message.
			message := agentproto.StartTurnOptions{
				SessionID: sess.ID, Prompt: "one more thing", Engine: pick.Engine,
				Model: pick.Model, ReasoningEffort: pick.Effort, SkipTranslation: true,
			}
			for range 2 {
				if _, _, steered, err := svc.SteerTurnDetailed(context.Background(), message); err != nil || !steered {
					t.Fatalf("SteerTurnDetailed: steered=%v err=%v", steered, err)
				}
			}
			for _, req := range steers {
				if req.Model != "claude-a" || req.Profile.Model != "claude-a" || req.Effort != "low" {
					t.Fatalf("a message switched the running turn: %+v", req)
				}
			}
			driver.mu.Lock()
			starts, interrupts := len(driver.startedPrompts), driver.interruptCalls
			driver.mu.Unlock()
			if len(steers) != 2 || starts != 1 || interrupts != 0 {
				t.Fatalf("steers=%d starts=%d interrupts=%d, want 2, 1, 0", len(steers), starts, interrupts)
			}
			stored, _, _ := svc.store.FindSession(sess.ID)
			if got := stored.EffectiveUserSelection(); agentproto.EngineForProfile(got) != pick.Engine || got.Model != pick.Model || got.Effort != pick.Effort {
				t.Fatalf("the next turn lost the pick: %+v", got)
			}

			svc.takeTurnTracking(sess.ID) // the turn ends
			if svc.turnKeepsSelection(sess.ID) {
				t.Fatal("the pick still waits after the turn")
			}
		})
	}
}

func TestSwitchingNowEndsTheWaitForTheNextTurn(t *testing.T) {
	svc, driver, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	var model string
	driver.steerHook = func(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
		model = req.Model
		return selectionSwitchActiveTurn(driver, sess.ID), true, nil
	}
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude, Model: "claude-b", NextTurn: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID: sess.ID, Prompt: "Continue", Engine: agentproto.EngineClaude, Model: "claude-c",
		ForceSelectionSwitch: true, SkipTranslation: true,
	}); err != nil {
		t.Fatal(err)
	}
	if model != "claude-c" || svc.turnKeepsSelection(sess.ID) {
		t.Fatalf("model=%q keeps=%v, want the switch at once", model, svc.turnKeepsSelection(sess.ID))
	}
}
