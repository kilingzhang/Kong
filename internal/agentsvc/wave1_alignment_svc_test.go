package agentsvc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

type steerOwnTurnMockSession struct {
	*crossEngineSteerMockSession
	needsOwn bool
}

func (m *steerOwnTurnMockSession) SteerNeedsOwnTurn(_ context.Context, _ ProviderTurnRequest) bool {
	return m.needsOwn
}

type steerOwnTurnMockDriver struct {
	*crossEngineSteerMockDriver
	session ProviderSession
}

func (d *steerOwnTurnMockDriver) OpenSession(_ context.Context, _ ProviderSessionConfig) (ProviderSession, error) {
	return d.session, nil
}

func TestWave1AttachmentPromptSuggestionSuppression(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	svc.SetPromptSuggestionsEnabled(true)
	proj, _, err := svc.AddProject("SuggProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Sugg",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, _, err = svc.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "thr-sugg", 1000)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.recordLastTurnUserPrompt(sess.ID, "turn-1", "Summarize this file", true, sess)
	if !svc.RepeatsAttachmentPromptSuggestion(sess.ID, "  summarize THIS file  ") {
		t.Fatal("expected exact attachment prompt repetition detected")
	}
	svc.applyServerPredictionText("thr-sugg", "turn-1", "summarize THIS file")
	if ps := svc.promptSuggestionForSession(sess.ID); ps != nil {
		t.Fatalf("expected repeating attachment prompt suggestion suppressed, got %+v", ps)
	}

	svc.applyServerPredictionText("thr-sugg", "turn-1", "Now write unit tests")
	if ps := svc.promptSuggestionForSession(sess.ID); ps == nil || ps.Text != "Now write unit tests" {
		t.Fatalf("expected non-repeating prediction stored, got %+v", ps)
	}
}

func TestWave1SteerQueuedTurnPromotesSlashAndSkillWhenBusy(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	baseDrv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
	proj, _, err := svc.AddProject("QueuePromo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "QueuePromo",
		Engine:      agentproto.EngineClaude,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	mockPS := &steerOwnTurnMockSession{
		crossEngineSteerMockSession: &crossEngineSteerMockSession{
			cfg:          ProviderSessionConfig{SessionID: sess.ID, RuntimeMode: agentproto.RuntimeModeFullAccess},
			drv:          baseDrv,
			alive:        true,
			activeTurnID: "turn-running",
		},
		needsOwn: true,
	}
	svc.RegisterDriver(&steerOwnTurnMockDriver{
		crossEngineSteerMockDriver: baseDrv,
		session:                    mockPS,
	})

	svc.providers.providerMu.Lock()
	if svc.providers.providerSessions == nil {
		svc.providers.providerSessions = make(map[string]*managedProviderSession)
	}
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: mockPS, driverName: agentproto.DriverClaude}
	svc.providers.providerMu.Unlock()
	svc.turnRT.runtimeMu.Lock()
	svc.turnRT.activeTurnBySession[sess.ID] = "turn-running"
	svc.turnRT.runtimeMu.Unlock()

	if _, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "first regular"}); err != nil {
		t.Fatalf("EnqueueTurn 1: %v", err)
	}
	res2, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "run skill second"})
	if err != nil {
		t.Fatalf("EnqueueTurn 2: %v", err)
	}
	if len(res2.QueuedTurns) != 2 {
		t.Fatalf("expected 2 queued turns, got %d", len(res2.QueuedTurns))
	}
	secondID := res2.QueuedTurns[1].ID

	// Promoting second skill item moves it to front (index 0) without steering or error.
	prom, err := svc.SteerQueuedTurn(context.Background(), sess.ID, secondID)
	if err != nil {
		t.Fatalf("SteerQueuedTurn promote failed: %v", err)
	}
	if prom.Steered || prom.TurnID != "" || len(prom.QueuedTurns) != 2 || prom.QueuedTurns[0].ID != secondID {
		t.Fatalf("expected non-steerable turn moved to index 0, got %+v", prom)
	}

	// Steering already-first skill item returns ErrSteerNeedsOwnTurn and keeps it at index 0.
	_, err = svc.SteerQueuedTurn(context.Background(), sess.ID, secondID)
	if !errors.Is(err, ErrSteerNeedsOwnTurn) {
		t.Fatalf("expected ErrSteerNeedsOwnTurn for already-first skill item, got %v", err)
	}
	if q := svc.QueuedTurns(sess.ID); len(q) != 2 || q[0].ID != secondID {
		t.Fatalf("expected queue preserved after rejection, got %+v", q)
	}

	// Enqueue slash command at end, promote to front, then verify index-0 rejection message.
	res3, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "/compact"})
	if err != nil {
		t.Fatalf("EnqueueTurn 3: %v", err)
	}
	cmdID := res3.QueuedTurns[2].ID
	if _, err := svc.SteerQueuedTurn(context.Background(), sess.ID, cmdID); err != nil {
		t.Fatalf("expected slash command promotion to front to succeed: %v", err)
	}
	if _, err := svc.SteerQueuedTurn(context.Background(), sess.ID, cmdID); err == nil || !strings.Contains(err.Error(), "Commands can't") {
		t.Fatalf("expected command-at-front steer refusal, got %v", err)
	}
}
