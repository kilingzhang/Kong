package agentsvc

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

type restartTestMockSession struct {
	mu          sync.Mutex
	onEvent     func(agentproto.SessionEvent)
	turnCount   int
	interrupted int
	closed      bool
	appendCtxs  [][]string
	prompts     []string
}

func (s *restartTestMockSession) Driver() string             { return agentproto.DriverClaude }
func (s *restartTestMockSession) ProviderInstanceID() string { return "claude:default" }
func (s *restartTestMockSession) ServerID() string           { return "" }
func (s *restartTestMockSession) NativeThreadID() string     { return "thr-restart-1" }
func (s *restartTestMockSession) Cwd() string                { return "" }
func (s *restartTestMockSession) RuntimeMode() string        { return "full-access" }
func (s *restartTestMockSession) CurrentModel() string       { return "claude-sonnet-4-6" }
func (s *restartTestMockSession) CurrentEffort() string      { return "" }
func (s *restartTestMockSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}
func (s *restartTestMockSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *restartTestMockSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *restartTestMockSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	if req.OnTurnStartSent != nil {
		req.OnTurnStartSent()
	}
	s.mu.Lock()
	s.turnCount++
	tid := "turn-r-" + string(rune('0'+s.turnCount))
	s.prompts = append(s.prompts, req.Prompt)
	s.appendCtxs = append(s.appendCtxs, append([]string(nil), req.AppendContext...))
	onEv := s.onEvent
	s.mu.Unlock()
	if onEv != nil {
		go func() {
			time.Sleep(10 * time.Millisecond)
			onEv(agentproto.SessionEvent{Type: "turn_started", TurnID: tid})
			onEv(agentproto.SessionEvent{Type: "turn_completed", TurnID: tid, Status: "completed"})
		}()
	}
	return tid, nil
}
func (s *restartTestMockSession) SteerTurn(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
	tid, err := s.StartTurn(ctx, req)
	return tid, false, err
}
func (s *restartTestMockSession) InterruptTurn(context.Context, string) error {
	s.mu.Lock()
	s.interrupted++
	s.mu.Unlock()
	return nil
}
func (s *restartTestMockSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", nil
}
func (s *restartTestMockSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func TestPrepareForShutdownAndRecoverSettledAwaitedBackground(t *testing.T) {
	stateDir := t.TempDir()
	svc1, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New(svc1): %v", err)
	}
	proj, _, err := svc1.AddProject("restart-proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessActive, _, err := svc1.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Active Turn",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessSettledBg, _, err := svc1.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Settled Bg",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc1.store.UpdateSession(sessActive.ID, func(st *agentproto.Session) {
		st.Status = "running"
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark sessSettledBg settled yet simulate an open awaited background command in stream state.
	if _, _, err := svc1.SetSessionSettled(sessSettledBg.ID, true); err != nil {
		t.Fatal(err)
	}
	pLive := svc1.beginTurnStart(sessActive.ID, "")
	_ = svc1.finishTurnStart(sessActive.ID, pLive, "turn-live-1")
	svc1.streams.streamMu.Lock()
	stActive := svc1.ensureSessionStreamLocked(sessActive.ID)
	stActive.activeTurnID = "turn-live-1"
	stBg := svc1.ensureSessionStreamLocked(sessSettledBg.ID)
	li := stBg.upsertLiveItemLocked("turn-bg-1", "cmd-bg-1")
	li.item = agentproto.TurnItem{
		ID:          "cmd-bg-1",
		Kind:        "command",
		Command:     "npm run watch",
		Status:      "running",
		StartedAtMs: time.Now().UnixMilli(),
	}
	svc1.streams.streamMu.Unlock()

	svc1.PrepareForShutdown(t.Context())

	doc := svc1.loadLocalHistory(LocalHistoryNamespaceClaude, sessActive.ID)
	if len(doc.Turns) != 1 || doc.Turns[0].Status != "interrupted" {
		t.Fatalf("expected unsettled live turn interrupted during shutdown, got %+v", doc.Turns)
	}
	hasShutdownNotice := false
	for _, it := range doc.Turns[0].Items {
		if it.Kind == agentproto.TurnItemKindNotification && strings.Contains(it.Text, "Server shut down") {
			hasShutdownNotice = true
		}
	}
	if !hasShutdownNotice {
		t.Fatalf("expected Server shut down notice item, got %+v", doc.Turns[0].Items)
	}
	_ = svc1.Close()

	// Restart into svc2 with mock driver so ResumeRestartedSessions can dispatch.
	mockSess := &restartTestMockSession{}
	drv := &usageLimitProbeTestDriver{
		name: agentproto.DriverClaude,
		openFn: func(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
			mockSess.mu.Lock()
			mockSess.onEvent = cfg.OnEvent
			mockSess.mu.Unlock()
			return mockSess, nil
		},
	}
	svc2, err := New(Options{
		StateDir: stateDir,
		Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
	})
	if err != nil {
		t.Fatalf("New(svc2): %v", err)
	}
	defer func() { _ = svc2.Close() }()

	gotActive, _, _ := svc2.store.FindSession(sessActive.ID)
	gotBg, _, _ := svc2.store.FindSession(sessSettledBg.ID)
	if gotActive.Status != "interrupted" || !gotActive.InterruptedByRestart || gotActive.RestartRecovery == nil || gotActive.RestartRecovery.ContinuationChain != 1 {
		t.Fatalf("expected active session recovered with InterruptedByRestart & chain=1, got %+v %+v", gotActive.Status, gotActive.RestartRecovery)
	}
	if gotBg.Status != "interrupted" || !gotBg.InterruptedByRestart || gotBg.SettledAt != nil {
		t.Fatalf("expected settled session with awaited bg work reopened as InterruptedByRestart (#44771), got status=%q restart=%v settled=%v",
			gotBg.Status, gotBg.InterruptedByRestart, gotBg.SettledAt)
	}

	// Mark sessSettledBg settled explicitly via SettledOverride; recovery should skip it.
	if _, _, err := svc2.SetSessionSettled(sessSettledBg.ID, true); err != nil {
		t.Fatal(err)
	}
	dispatched := svc2.ResumeRestartedSessions(t.Context())
	if dispatched != 1 {
		t.Fatalf("expected 1 dispatched restart continuation (skipping SettledOverride), got %d", dispatched)
	}
	mockSess.mu.Lock()
	defer mockSess.mu.Unlock()
	if len(mockSess.appendCtxs) != 1 || len(mockSess.appendCtxs[0]) == 0 || !strings.Contains(mockSess.appendCtxs[0][0], "Server shut down") {
		t.Fatalf("expected one-shot PendingRestartNote passed in AppendContext, got %+v", mockSess.appendCtxs)
	}
}

func TestRestartContinuationChainCapsAtThreeAndForceStopSession(t *testing.T) {
	svc := newPropService(t, Options{})
	proj, _, err := svc.AddProject("chain-proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Chain Cap",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate 4 back-to-back restarts; chain 1..3 allow auto-continue, chain 4 clears InterruptedByRestart.
	for step := 1; step <= MaxRestartContinuationChain+1; step++ {
		_, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.Status = "running"
		})
		if err != nil {
			t.Fatal(err)
		}
		recovered, _ := svc.store.RecoverRunningSessions()
		if len(recovered) != 1 {
			t.Fatalf("step %d: expected 1 recovered session, got %d", step, len(recovered))
		}
		wantAuto := step <= MaxRestartContinuationChain
		if recovered[0].InterruptedByRestart != wantAuto {
			t.Fatalf("step %d: InterruptedByRestart=%v, want %v (chain=%d)", step, recovered[0].InterruptedByRestart, wantAuto, recovered[0].RestartRecovery.ContinuationChain)
		}
	}

	// Verify ForceStopSession aborts running session, clears queue, closes live provider session, and emits turn_completed.
	mockSess := &restartTestMockSession{}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: mockSess}
	svc.providers.providerMu.Unlock()
	_, _, _ = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.InterruptedByRestart = true
	})
	pForce := svc.beginTurnStart(sess.ID, "")
	_ = svc.finishTurnStart(sess.ID, pForce, "turn-force-1")
	_, _ = svc.EnqueueTurn(t.Context(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "queued follow-up"})

	if err := svc.ForceStopSession(t.Context(), sess.ID); err != nil {
		t.Fatalf("ForceStopSession: %v", err)
	}
	after, _, ok := svc.store.FindSession(sess.ID)
	if !ok || after.Status != "interrupted" || after.InterruptedByRestart {
		t.Fatalf("expected interrupted session with cleared restart marker, got status=%q restart=%v", after.Status, after.InterruptedByRestart)
	}
	if q := svc.QueuedTurns(sess.ID); len(q) != 0 {
		t.Fatalf("expected queue cleared by ForceStopSession, got %+v", q)
	}
	mockSess.mu.Lock()
	closed := mockSess.closed
	mockSess.mu.Unlock()
	if !closed {
		t.Fatal("expected ForceStopSession to close live provider session")
	}
}
