//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestTurnLoopRadarRepeatCommandAndScopeDriftAndFileLoop(t *testing.T) {
	t.Parallel()

	t.Run("repeat_command_fail", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var (
			emitMu      sync.Mutex
			emitFn      func(agentproto.SessionEvent)
			interrupted atomic.Int32
		)
		drv := &stallTestDriver{
			name: agentproto.DriverClaude,
			onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
				emitMu.Lock()
				emitFn = emit
				emitMu.Unlock()
				emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			},
			onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
				interrupted.Add(1)
				emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "interrupted"})
			},
		}
		svc, err := New(Options{
			StateDir: t.TempDir(),
			Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
			Locale:   func() string { return "zh-Hans" },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()

		proj, _, _ := svc.AddProject("LoopCmd", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
			Title:     "Loop Test",
		})
		_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "fix tests", agentproto.TurnOptions{})
		if err != nil {
			t.Fatal(err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			emitMu.Lock()
			ready := emitFn != nil
			emitMu.Unlock()
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		exitFail := int32(1)
		for i := 1; i <= 4; i++ {
			emitMu.Lock()
			emit := emitFn
			emitMu.Unlock()
			emit(agentproto.SessionEvent{
				Type:   "item_completed",
				TurnID: turnID,
				Item: &agentproto.TurnItem{
					ID:       "cmd-fail-" + string(rune('0'+i)),
					Kind:     "command",
					Command:  "go test ./internal/foo",
					Status:   "failed",
					ExitCode: &exitFail,
				},
			})
		}

		got := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.LoopAlert != nil && s.Status == "idle" && s.HasUnread
		})
		if got.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatCommandFail || got.Triage.LoopAlert.Count != 4 {
			t.Fatalf("unexpected loop alert: %+v", got.Triage.LoopAlert)
		}
		if interrupted.Load() == 0 {
			t.Fatal("expected loop radar to interrupt active turn")
		}

		// Starting a new turn clears the loop alert.
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "try another fix", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
		cleared := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
			return s.Triage == nil || s.Triage.LoopAlert == nil
		})
		if cleared.Triage != nil && cleared.Triage.LoopAlert != nil {
			t.Fatalf("expected loop alert cleared on next turn, got %+v", cleared.Triage.LoopAlert)
		}
	})

	t.Run("scope_drift_and_repeat_file_edit", func(t *testing.T) {
		wsRoot := t.TempDir()
		outsideRoot := t.TempDir()
		if err := os.WriteFile(filepath.Join(outsideRoot, "secret.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		var interrupted atomic.Int32
		drv := &stallTestDriver{
			name: agentproto.DriverClaude,
			onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
				interrupted.Add(1)
				emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "interrupted"})
			},
		}
		svc, err := New(Options{
			StateDir: t.TempDir(),
			Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()

		proj, _, _ := svc.AddProject("ScopeProj", wsRoot)
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
		})
		// Scope drift via 2 outside edits.
		svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-scope")
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-scope", &agentproto.TurnItem{
			ID:      "fc-1",
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(outsideRoot, "a.go"), Kind: "update"}},
		})
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-scope", &agentproto.TurnItem{
			ID:      "fc-2",
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(outsideRoot, "b.go"), Kind: "update"}},
		})
		got := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.LoopAlert != nil
		})
		if got.Triage.LoopAlert.Kind != agentproto.LoopAlertScopeDrift {
			t.Fatalf("expected scope_drift, got %+v", got.Triage.LoopAlert)
		}

		// Repeat file edit with failed tools.
		svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-file")
		exitFail := int32(1)
		for i := 1; i <= 2; i++ {
			svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-file", &agentproto.TurnItem{
				ID:       "cmd-" + string(rune('a'+i)),
				Kind:     "command",
				Command:  "go test ./" + string(rune('a'+i)),
				Status:   "failed",
				ExitCode: &exitFail,
			})
		}
		for i := 1; i <= 4; i++ {
			svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-file", &agentproto.TurnItem{
				ID:      "edit-" + string(rune('0'+i)),
				Kind:    "file_change",
				Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, "foo.go"), Kind: "update"}},
			})
		}
		gotFile := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.LoopAlert != nil
		})
		if gotFile.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatFileEdit || gotFile.Triage.LoopAlert.Target != "foo.go" {
			t.Fatalf("expected repeat_file_edit on foo.go, got %+v", gotFile.Triage.LoopAlert)
		}
	})
}

func TestTurnLoopGuardModesAndRepeatCount(t *testing.T) {
	t.Parallel()

	t.Run("observe_records_without_interrupting", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var (
			emitMu      sync.Mutex
			emitFn      func(agentproto.SessionEvent)
			interrupted atomic.Int32
		)
		drv := &stallTestDriver{
			name: agentproto.DriverClaude,
			onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
				emitMu.Lock()
				emitFn = emit
				emitMu.Unlock()
				emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			},
			onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
				interrupted.Add(1)
				emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "interrupted"})
			},
		}
		svc, err := New(Options{
			StateDir: t.TempDir(),
			Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
			Locale:   func() string { return "zh-Hans" },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		svc.ConfigureLoopGuard(kongproto.LoopGuardConfig{
			Mode:        kongproto.LoopGuardModeObserve,
			RepeatCount: kongproto.DefaultLoopGuardRepeatCount,
		})

		proj, _, _ := svc.AddProject("LoopObserve", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
			Title:     "Loop Observe Test",
		})
		_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "fix tests", agentproto.TurnOptions{})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			emitMu.Lock()
			ready := emitFn != nil
			emitMu.Unlock()
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		exitFail := int32(1)
		for i := 1; i <= 4; i++ {
			emitMu.Lock()
			emit := emitFn
			emitMu.Unlock()
			emit(agentproto.SessionEvent{
				Type:   "item_completed",
				TurnID: turnID,
				Item: &agentproto.TurnItem{
					ID:       "observe-cmd-" + string(rune('0'+i)),
					Kind:     "command",
					Command:  "go test ./internal/foo",
					Status:   "failed",
					ExitCode: &exitFail,
				},
			})
		}

		got := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.LoopAlert != nil
		})
		if got.Triage.LoopAlert.PausedTurn {
			t.Fatalf("observe mode must not mark the turn paused: %+v", got.Triage.LoopAlert)
		}
		if interrupted.Load() != 0 {
			t.Fatalf("observe mode interrupted the turn %d time(s)", interrupted.Load())
		}
		if cfg := svc.LoopGuard(); cfg.Mode != kongproto.LoopGuardModeObserve {
			t.Fatalf("LoopGuard mode = %q, want observe", cfg.Mode)
		}
	})

	t.Run("custom_repeat_count_delays_trigger", func(t *testing.T) {
		var interrupted atomic.Int32
		drv := &stallTestDriver{
			name: agentproto.DriverClaude,
			onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
				interrupted.Add(1)
				emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "interrupted"})
			},
		}
		svc, err := New(Options{
			StateDir: t.TempDir(),
			Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		svc.ConfigureLoopGuard(kongproto.LoopGuardConfig{
			Mode:        kongproto.LoopGuardModeBlock,
			RepeatCount: 6,
		})
		if cfg := svc.LoopGuard(); cfg.RepeatCount != 6 {
			t.Fatalf("LoopGuard repeat count = %d, want 6", cfg.RepeatCount)
		}

		proj, _, _ := svc.AddProject("LoopCount", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
		})
		svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-count")
		exitFail := int32(1)
		emitFailure := func(i int) {
			svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-count", &agentproto.TurnItem{
				ID:       "count-cmd-" + string(rune('0'+i)),
				Kind:     "command",
				Command:  "go test ./internal/count",
				Status:   "failed",
				ExitCode: &exitFail,
			})
		}
		for i := 1; i <= 3; i++ {
			emitFailure(i)
		}
		early, _, ok := svc.store.FindSession(sess.ID)
		if !ok {
			t.Fatal("session not found")
		}
		if early.Triage != nil && early.Triage.LoopAlert != nil {
			t.Fatalf("loop alert fired before the configured repeat count: %+v", early.Triage.LoopAlert)
		}
		for i := 4; i <= 6; i++ {
			emitFailure(i)
		}
		got := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.LoopAlert != nil
		})
		if got.Triage.LoopAlert.Count != 6 {
			t.Fatalf("loop alert count = %d, want 6", got.Triage.LoopAlert.Count)
		}
	})
}

func TestLoopGuardConfigNormalization(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.ConfigureLoopGuard(kongproto.LoopGuardConfig{Mode: " OBSERVE ", RepeatCount: 99})
	if got := svc.LoopGuard(); got.Mode != kongproto.LoopGuardModeObserve || got.RepeatCount != kongproto.MaxLoopGuardRepeatCount {
		t.Fatalf("LoopGuard() = %+v, want observe with %d repeats", got, kongproto.MaxLoopGuardRepeatCount)
	}
	th := svc.sched.loopRadar.currentThresholds()
	if th.cmdTotal != kongproto.MaxLoopGuardRepeatCount ||
		th.fileWithFail != kongproto.MaxLoopGuardRepeatCount || th.filePure != kongproto.MaxLoopGuardRepeatCount {
		t.Fatalf("thresholds = %+v", th)
	}
}
