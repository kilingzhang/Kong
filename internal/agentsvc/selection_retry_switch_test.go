//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

type selectionRecordingChain struct {
	*HookChainRunner
	outcome TurnOutcome
}

func (c *selectionRecordingChain) RunOnTurnSettled(
	_ context.Context,
	_ *agentproto.Session,
	outcome TurnOutcome,
) (SettledAction, error) {
	c.outcome = outcome
	return SettledAction{Kind: SettledLetRest}, nil
}

func TestSynchronousStartFailureUsesLatestUserSelection(t *testing.T) {
	svc, _, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	chain := &selectionRecordingChain{HookChainRunner: NewHookChain(NewProfileRegistry())}
	svc.SetHookChain(chain)

	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
		Effort: "high",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}

	oldProfile := sess.UserSelection.Clone()
	if _, _, err := svc.handleSynchronousStartError(
		context.Background(),
		sess.ID,
		"work",
		oldProfile,
		false,
		false,
		errors.New("429 rate limit"),
	); err == nil {
		t.Fatal("expected the original start error")
	}
	if chain.outcome.ActiveProfile.Model != "claude-b" || chain.outcome.ActiveProfile.Effort != "high" {
		t.Fatalf("synchronous failover kept the stale profile: %+v", chain.outcome.ActiveProfile)
	}
}

func TestSynchronousStartFailureKeepsScheduledOverride(t *testing.T) {
	svc, _, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	chain := &selectionRecordingChain{HookChainRunner: NewHookChain(NewProfileRegistry())}
	svc.SetHookChain(chain)

	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}

	override := sess.UserSelection.Clone()
	override.ID = agentproto.ProfileSlotPlanner
	override.Model = "claude-planner"
	if _, _, err := svc.handleSynchronousStartError(
		context.Background(),
		sess.ID,
		"plan",
		override,
		true,
		true,
		errors.New("503 overloaded"),
	); err == nil {
		t.Fatal("expected the original start error")
	}
	if chain.outcome.ActiveProfile.ID != agentproto.ProfileSlotPlanner ||
		chain.outcome.ActiveProfile.Model != "claude-planner" {
		t.Fatalf("scheduled override was replaced by the user selection: %+v", chain.outcome.ActiveProfile)
	}
}

func TestBeginTurnTrackingUsesLatestSelectionForAutoRetry(t *testing.T) {
	svc, _, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	svc.sched.schedMu.Lock()
	delete(svc.sched.turnTrackBySess, sess.ID)
	svc.sched.schedMu.Unlock()

	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
		Effort: "high",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}

	oldProfile := sess.UserSelection.Clone()
	svc.beginTurnTracking(sess.ID, "work", oldProfile, false, false)
	svc.sched.schedMu.Lock()
	tr := svc.sched.turnTrackBySess[sess.ID]
	svc.sched.schedMu.Unlock()
	latest, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	outcome := svc.buildTurnOutcome(sess.ID, "turn-1", "failed", "503 overloaded", 10, tr, latest)
	if outcome.ActiveProfile.Model != "claude-b" || outcome.ActiveProfile.Effort != "high" {
		t.Fatalf("auto retry started from the stale turn profile: %+v", outcome.ActiveProfile)
	}
}

func TestUserSelectionChangeResetsFailoverOriginForAutoRetry(t *testing.T) {
	svc, _, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	primary := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		ID:                 "primary",
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-a",
		FailoverChain:      []string{"fallback"},
	})
	fallback := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		ID:                 "fallback",
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-fallback",
	})
	reg := NewProfileRegistry()
	reg.Upsert(primary)
	reg.Upsert(fallback)
	chain := NewHookChain(reg)
	svc.SetHookChain(chain)

	first, err := chain.RunOnTurnSettled(context.Background(), &agentproto.Session{ID: sess.ID}, TurnOutcome{
		Status:        "failed",
		IsRateLimited: true,
		ActiveProfile: primary,
		ErrorText:     "429 rate limit",
	})
	if err != nil {
		t.Fatalf("seed failover: %v", err)
	}
	if first.Kind != SettledRetryWithFailover || first.ProfileOverride == nil ||
		first.ProfileOverride.ID != "fallback" {
		t.Fatalf("expected the initial failover to fallback, got %+v", first)
	}

	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	latest, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	second, err := chain.RunOnTurnSettled(context.Background(), &agentproto.Session{ID: sess.ID}, TurnOutcome{
		Status:           "failed",
		IsTransientFault: true,
		ActiveProfile:    latest.EffectiveUserSelection(),
		ErrorText:        "503 overloaded",
	})
	if err != nil {
		t.Fatalf("retry after selection change: %v", err)
	}
	if second.Kind != SettledLetRest {
		t.Fatalf("auto retry reused the old failover origin: %+v", second)
	}
}

func TestRollbackOnlyRewindsWithoutAutoTurn(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &closeEventUnifiedDriver{driverName: agentproto.DriverACP, closeDone: make(chan struct{})}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("RollbackOnly", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineOpenCode,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	ctx := context.Background()
	for _, prompt := range []string{"First prompt", "Second prompt"} {
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, prompt, agentproto.TurnOptions{Engine: agentproto.EngineOpenCode}); err != nil {
			t.Fatalf("StartTurnWithOptions(%q): %v", prompt, err)
		}
		waitForSessionIdle(t, svc, sess.ID)
	}
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineOpenCode,
		Model:  "opencode-b",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	drv.mu.Lock()
	startsBefore := drv.turnSeq
	drv.mu.Unlock()

	hyd, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	drv.mu.Lock()
	startsAfter := drv.turnSeq
	drv.mu.Unlock()
	if startsAfter != startsBefore {
		t.Fatalf("rollback started %d extra turn(s)", startsAfter-startsBefore)
	}
	if len(hyd.Turns) != 1 || hyd.Session.Status != "idle" {
		t.Fatalf("unexpected rollback result: turns=%d status=%q", len(hyd.Turns), hyd.Session.Status)
	}
	if got := hyd.Session.EffectiveUserSelection().Model; got != "opencode-b" {
		t.Fatalf("rollback changed the newest selection to %q", got)
	}
}

func TestResourceDiagnosticUsesNewestSameEngineSelection(t *testing.T) {
	pending := agentproto.ExecutionProfile{
		Driver: agentproto.DriverCodex,
		Model:  "gpt-new",
		Effort: "high",
	}
	sess := agentproto.Session{
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex,
			Model:  "gpt-live",
			Effort: "low",
		},
		PendingSelection: &pending,
	}

	got := resourceDiagnosticSelection(sess, agentproto.EngineCodex)
	if got.Model != "gpt-new" || got.Effort != "high" {
		t.Fatalf("resource diagnosis used a stale selection: %+v", got)
	}
}

func TestResourceDiagnosticDefersStagedCrossEngineSelection(t *testing.T) {
	pending := agentproto.ExecutionProfile{
		Driver: agentproto.DriverClaude,
		Model:  "claude-new",
	}
	sess := agentproto.Session{
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex,
			Model:  "gpt-live",
			Effort: "low",
		},
		PendingSelection: &pending,
	}

	got := resourceDiagnosticSelection(sess, agentproto.EngineCodex)
	if got.Model != "gpt-live" || agentproto.EngineForProfile(got) != agentproto.EngineCodex {
		t.Fatalf("resource diagnosis crossed engines: %+v", got)
	}
}

func TestMissingReplyContinueUsesLatestSelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	started := make(chan struct{})
	allowComplete := make(chan struct{})
	var (
		mu     sync.Mutex
		models []string
	)
	drv := &mockHandoffProviderDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnNum int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			mu.Lock()
			models = append(models, req.Model)
			mu.Unlock()
			if turnNum == 1 {
				close(started)
				<-allowComplete
				emit(agentproto.SessionEvent{
					Type:      "turn_completed",
					SessionID: req.SessionID,
					ThreadID:  "thr-" + req.SessionID,
					TurnID:    turnID,
					Status:    "completed",
					TurnItems: []agentproto.TurnItem{
						{ID: "u-1", Kind: "user", Text: req.Prompt, Status: "completed"},
						{ID: "cmd-1", Kind: "command", Command: "go test ./...", Status: "completed"},
					},
				})
				return
			}
			emit(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: req.SessionID,
				ThreadID:  "thr-" + req.SessionID,
				TurnID:    turnID,
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{
					{ID: "a-1", Kind: "assistant", Text: "done", Status: "completed"},
				},
			})
		},
	}
	svc, err := New(Options{StateDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("missing-reply-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "work", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first turn did not start")
	}
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude,
		Model:  "claude-b",
		Effort: "high",
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	close(allowComplete)
	waitForSessionIdle(t, svc, sess.ID)

	mu.Lock()
	got := append([]string(nil), models...)
	mu.Unlock()
	if len(got) < 2 {
		t.Fatalf("expected an automatic continuation turn, got %v", got)
	}
	if got[1] != "claude-b" {
		t.Fatalf("missing-reply continuation used %q, want claude-b", got[1])
	}
}

func TestRestartRecoveryContinueUsesLatestSelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu     sync.Mutex
		models []string
	)
	drv := &mockHandoffProviderDriver{
		name: agentproto.DriverClaude,
		onStart: func(_ int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			mu.Lock()
			models = append(models, req.Model)
			mu.Unlock()
			emit(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: req.SessionID,
				ThreadID:  "thr-" + req.SessionID,
				TurnID:    turnID,
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{
					{ID: "a-1", Kind: "assistant", Text: "done", Status: "completed"},
				},
			})
		},
	}
	svc, err := New(Options{StateDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("restart-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-a",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	pending := sess.UserSelection.Clone()
	pending.Model = "claude-b"
	pending.Effort = "high"
	if _, _, _, err := svc.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		st.Status = "interrupted"
		st.InterruptedByRestart = true
		st.PendingSelection = &pending
		st.UpdatedAt = time.Now().UnixMilli()
		return true
	}); err != nil {
		t.Fatalf("stage restart interruption: %v", err)
	}

	if n := svc.ResumeRestartedSessions(ctx); n != 1 {
		t.Fatalf("ResumeRestartedSessions dispatched %d sessions, want 1", n)
	}
	waitForSessionIdle(t, svc, sess.ID)

	mu.Lock()
	got := append([]string(nil), models...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "claude-b" {
		t.Fatalf("restart continuation models = %v, want [claude-b]", got)
	}
}

func TestCreateForkedSessionUsesLatestSameEngineSelection(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	proj, _, err := svc.AddProject("fork-latest-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	src := agentproto.Session{
		ID:        "sess-fork-source",
		ProjectID: proj.ID,
		UserSelection: agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-live",
			Effort:             "low",
		}),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	}
	src.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "thread-source", 1)
	latest := src.UserSelection.Clone()
	latest.Model = "gpt-latest"
	latest.Effort = "high"
	src.PendingSelection = &latest

	forked, _, err := svc.store.CreateForkedSession(src, "thread-fork", "Fork", "", "", src.RuntimeMode, false)
	if err != nil {
		t.Fatalf("CreateForkedSession: %v", err)
	}
	if forked.PendingSelection != nil {
		t.Fatalf("same-engine fork should not stage a pending selection: %+v", forked.PendingSelection)
	}
	if forked.UserSelection.Model != "gpt-latest" || forked.UserSelection.Effort != "high" {
		t.Fatalf("fork used a stale selection: %+v", forked.UserSelection)
	}
	if forked.ActiveNativeThreadID() != "thread-fork" {
		t.Fatalf("fork native thread = %q, want thread-fork", forked.ActiveNativeThreadID())
	}
}

func TestCreateForkedSessionStagesCrossEngineSelectionOverNativeFork(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	proj, _, err := svc.AddProject("fork-cross-engine-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	src := agentproto.Session{
		ID:        "sess-fork-cross-source",
		ProjectID: proj.ID,
		UserSelection: agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-live",
			Effort:             "low",
		}),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	}
	src.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "thread-source", 1)
	latest := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-latest",
		Effort:             "high",
	})
	src.PendingSelection = &latest

	forked, _, err := svc.store.CreateForkedSession(src, "thread-fork", "Fork", "", "", src.RuntimeMode, false)
	if err != nil {
		t.Fatalf("CreateForkedSession: %v", err)
	}
	if agentproto.EngineForProfile(forked.UserSelection) != agentproto.EngineCodex {
		t.Fatalf("native fork live selection = %+v, want Codex", forked.UserSelection)
	}
	if forked.PendingSelection == nil ||
		agentproto.EngineForProfile(*forked.PendingSelection) != agentproto.EngineClaude ||
		forked.PendingSelection.Model != "claude-latest" {
		t.Fatalf("cross-engine fork did not stage the latest selection: %+v", forked.PendingSelection)
	}
	if got := forked.EffectiveUserSelection(); agentproto.EngineForProfile(got) != agentproto.EngineClaude ||
		got.Model != "claude-latest" || got.Effort != "high" {
		t.Fatalf("fork effective selection = %+v", got)
	}
	active, ok := forked.ActiveThread()
	if !ok || active.Driver != agentproto.DriverCodex || active.NativeThreadID != "thread-fork" {
		t.Fatalf("native fork binding = %+v, ok=%v", active, ok)
	}
}

func TestForkSelectionProfilesKeepsNativeProviderOnCrossEngineSwitch(t *testing.T) {
	src := agentproto.Session{
		UserSelection: agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-live",
			Effort:             "low",
		}),
	}
	latest := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-latest",
		Effort:             "high",
	})
	src.PendingSelection = &latest

	native, selected := ForkSelectionProfiles(src, "", "")
	if agentproto.EngineForProfile(native) != agentproto.EngineCodex ||
		native.Model != "gpt-live" || native.Effort != "low" {
		t.Fatalf("native fork profile = %+v, want the live Codex selection", native)
	}
	if agentproto.EngineForProfile(selected) != agentproto.EngineClaude ||
		selected.Model != "claude-latest" || selected.Effort != "high" {
		t.Fatalf("fork target profile = %+v, want the latest Claude selection", selected)
	}
}

func TestForkSelectionProfilesUsesLatestSameProviderSelection(t *testing.T) {
	src := agentproto.Session{
		UserSelection: agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-live",
			Effort:             "low",
		}),
	}
	latest := src.UserSelection.Clone()
	latest.Model = "gpt-latest"
	latest.Effort = "high"
	src.PendingSelection = &latest

	native, selected := ForkSelectionProfiles(src, "", "")
	if native.Model != "gpt-latest" || native.Effort != "high" {
		t.Fatalf("native fork profile = %+v, want the latest same-provider selection", native)
	}
	if selected.Model != "gpt-latest" || selected.Effort != "high" {
		t.Fatalf("fork target profile = %+v, want the latest same-provider selection", selected)
	}
}

// A room member whose turn cannot even start is a failed turn to its room,
// so the room shows its trouble instead of waiting on it forever.
func TestStartFailureReachesTheRoom(t *testing.T) {
	svc, _, sess := newSelectionSwitchTestService(t, agentproto.EngineClaude, agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude))
	chain := NewHookChain(NewProfileRegistry())
	var got TurnOutcome
	room := &stubRoomModule{stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom}, idleFn: func(_ context.Context, _ *agentproto.Session, outcome TurnOutcome) error {
		got = outcome
		return nil
	}}
	chain.Register(room)
	svc.SetHookChain(chain)
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Room = &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.handleSynchronousStartError(context.Background(), sess.ID, "work", sess.UserSelection.Clone(), true, false,
		errors.New("claude initialize failed: claude: not found")); err == nil {
		t.Fatal("expected the original start error")
	}
	if room.idleCalls.Load() != 1 || got.Status != "failed" || got.ErrorText == "" {
		t.Fatalf("the room heard %d times: %+v", room.idleCalls.Load(), got)
	}
	if room.settledCalls.Load() != 0 {
		t.Fatal("a start that failed is retried or continued from the room")
	}
}
