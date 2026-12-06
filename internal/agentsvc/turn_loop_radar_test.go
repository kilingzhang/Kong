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

func loopTestOutsideRoot(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("resolve home directory: %v", err)
	}
	return filepath.Join(home, ".kong-loop-radar-test-outside")
}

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
		outsideRoot := loopTestOutsideRoot(t)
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

func TestTurnLoopRadarScopeDriftDedupesAndAllowsTemp(t *testing.T) {
	t.Parallel()

	wsRoot := t.TempDir()
	outsideRoot := loopTestOutsideRoot(t)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		Locale:   func() string { return "zh-Hans" },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, _ := svc.AddProject("ScopeDedupe", wsRoot)
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Scope Dedupe Test",
	})
	radar := svc.sched.loopRadar
	emitFile := func(turnID, itemID, path string) {
		radar.noteItemCompleted(sess.ID, turnID, &agentproto.TurnItem{
			ID:      itemID,
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: path, Kind: "update"}},
		})
	}
	triggered := func() bool {
		radar.mu.Lock()
		defer radar.mu.Unlock()
		_, ok := radar.triggered[sess.ID]
		return ok
	}

	turnID := "turn-same-outside-path"
	radar.noteTurnStarted(sess.ID, turnID)
	emitFile(turnID, "same-a", filepath.Join(outsideRoot, "repeat.go"))
	emitFile(turnID, "same-b", filepath.Join(outsideRoot, "repeat.go"))
	if triggered() {
		t.Fatal("repeated edits to the same outside path must count once")
	}
	radar.mu.Lock()
	samePathCount := len(radar.turns[sess.ID].outOfScopePaths)
	radar.mu.Unlock()
	if samePathCount != 1 {
		t.Fatalf("same outside path count = %d, want 1", samePathCount)
	}

	turnID = "turn-temp-paths"
	radar.noteTurnStarted(sess.ID, turnID)
	for _, root := range []string{os.TempDir(), "/tmp"} {
		emitFile(turnID, "temp-a-"+root, filepath.Join(root, "keel-issue13-vm", "a.sh"))
		emitFile(turnID, "temp-b-"+root, filepath.Join(root, "keel-issue13-vm", "b.sh"))
	}
	if triggered() {
		t.Fatal("system temp directories must not count as workspace drift")
	}
	radar.mu.Lock()
	tempPathCount := len(radar.turns[sess.ID].outOfScopePaths)
	radar.mu.Unlock()
	if tempPathCount != 0 {
		t.Fatalf("temp path count = %d, want 0", tempPathCount)
	}

	turnID = "turn-distinct-outside-paths"
	radar.noteTurnStarted(sess.ID, turnID)
	emitFile(turnID, "outside-a", filepath.Join(outsideRoot, "a.go"))
	emitFile(turnID, "outside-b", filepath.Join(outsideRoot, "b.go"))
	if !triggered() {
		t.Fatal("distinct outside paths must still trigger scope drift")
	}
	alerted, _, ok := svc.store.FindSession(sess.ID)
	if !ok || alerted.Triage == nil || alerted.Triage.LoopAlert == nil {
		t.Fatalf("expected stored scope drift alert, got %+v", alerted.Triage)
	}
	if alerted.Triage.LoopAlert.Count != 2 {
		t.Fatalf("scope drift count = %d, want 2", alerted.Triage.LoopAlert.Count)
	}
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

	defTh := svc.sched.loopRadar.currentThresholds()
	if defTh.cmdTotal != kongproto.DefaultLoopGuardRepeatCount ||
		defTh.fileWithFail != kongproto.DefaultLoopGuardRepeatCount ||
		defTh.filePure != kongproto.DefaultLoopGuardRepeatCount+2 {
		t.Fatalf("default thresholds = %+v, want cmd=4 fileWithFail=4 filePure=6", defTh)
	}

	svc.ConfigureLoopGuard(kongproto.LoopGuardConfig{Mode: " OBSERVE ", RepeatCount: 99})
	if got := svc.LoopGuard(); got.Mode != kongproto.LoopGuardModeObserve || got.RepeatCount != kongproto.MaxLoopGuardRepeatCount {
		t.Fatalf("LoopGuard() = %+v, want observe with %d repeats", got, kongproto.MaxLoopGuardRepeatCount)
	}
	th := svc.sched.loopRadar.currentThresholds()
	if th.cmdTotal != kongproto.MaxLoopGuardRepeatCount ||
		th.fileWithFail != kongproto.MaxLoopGuardRepeatCount ||
		th.filePure != kongproto.MaxLoopGuardRepeatCount+2 {
		t.Fatalf("thresholds = %+v", th)
	}
}

func TestIsLoopReadOnlyCommand(t *testing.T) {
	t.Parallel()

	cases := []struct {
		cmd  string
		want bool
	}{
		{cmd: "cd /repo && wc -l a.go b.go", want: true},
		{cmd: "cd /repo && grep -rn 'Foo' internal | head; grep -rn 'Bar' a.go", want: true},
		{cmd: "cd /repo && sed -n 200,235p a.go && rg -n 'ConnPeerInfo' b.go", want: true},
		{cmd: "sed -n '1,240p' a.go; echo ===; sed -n '1,120p' b.go | sed -n '380,430p'", want: true},
		{cmd: "rg -n 'go test' internal/", want: true},
		{cmd: "rg -n 'a > b' a.go", want: true},
		{cmd: "sed -n '1,200p' a.go 2>/dev/null || true", want: true},
		{cmd: `/bin/zsh -lc "cd /repo && rg -n 'a|b' internal"`, want: true},
		{cmd: "git -C /repo diff --stat", want: true},
		{cmd: "go test ./internal/foo", want: false},
		{cmd: "cd /repo && go tool mygo vet . 2>&1 | head -60", want: false},
		{cmd: "sed -i '' 's/a/b/' a.go", want: false},
		{cmd: "echo hi > out.txt", want: false},
		{cmd: "find . -delete", want: false},
		{cmd: "git checkout main", want: false},
		{cmd: "pkill -f grep; rg foo", want: false},
		{cmd: "echo $(go test)", want: false},
	}
	for _, tc := range cases {
		if got := isLoopReadOnlyCommand(tc.cmd); got != tc.want {
			t.Errorf("isLoopReadOnlyCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}

	if isLoopVerificationCommand("rg -n 'go test' internal/") {
		t.Fatal("expected rg search for 'go test' not to be treated as a verification command")
	}
	if !isLoopVerificationCommand("cd /repo && go tool mygo vet . 2>&1 | head -60") {
		t.Fatal("expected go tool mygo vet command to be treated as a verification command")
	}
}

func TestTurnLoopRadarAvoidsFalsePositives(t *testing.T) {
	t.Parallel()

	wsRoot := t.TempDir()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, _ := svc.AddProject("FalsePositiveProj", wsRoot)
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
	})

	exitFail := int32(1)
	exitOK := int32(0)
	assertNoAlert := func(step string) {
		t.Helper()
		s, _, ok := svc.store.FindSession(sess.ID)
		if !ok {
			t.Fatal("session not found")
		}
		if s.Triage != nil && s.Triage.LoopAlert != nil {
			t.Fatalf("%s: unexpected loop alert %+v", step, s.Triage.LoopAlert)
		}
	}

	// 1. Failed read-only probes + 4 non-consecutive edits to the same file do not trigger,
	// and repeating a failing rg probe 5 times does not trigger LoopAlertRepeatCommandFail.
	svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-readonly")
	for idx, cmd := range []string{
		"wc -l missing.go",
		"grep -rn 'ConnPeerInfo' internal | head",
		"sed -n 200,235p remote_hosts.go && rg -n 'ConnPeerInfo' remote_routes.go",
	} {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-readonly", &agentproto.TurnItem{
			ID:       "ro-fail-" + string(rune('a'+idx)),
			Kind:     "command",
			Command:  cmd,
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	for i := 1; i <= 5; i++ {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-readonly", &agentproto.TurnItem{
			ID:       "rg-repeat-" + string(rune('0'+i)),
			Kind:     "command",
			Command:  "rg -n 'NonExistentSymbol' internal/",
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	assertNoAlert("read-only probe failures")

	editFiles := []string{
		"remote_route_rows.go",
		"remote_route_rows.go",
		"remote_routes.go",
		"remote_route_rows.go",
		"remote_route_rows.go",
	}
	for i, name := range editFiles {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-readonly", &agentproto.TurnItem{
			ID:      "ro-edit-" + string(rune('0'+i)),
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, name), Kind: "update"}},
		})
	}
	assertNoAlert("4 non-consecutive edits after read-only failures")

	// 2. 5 consecutive edits without failures do not trigger at default RepeatCount=4,
	// while the 6th consecutive edit triggers LoopAlertRepeatFileEdit.
	svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-pure-file")
	for i := 1; i <= 5; i++ {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-pure-file", &agentproto.TurnItem{
			ID:      "pure-edit-" + string(rune('0'+i)),
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, "big.go"), Kind: "update"}},
		})
	}
	assertNoAlert("5 consecutive clean edits")
	svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-pure-file", &agentproto.TurnItem{
		ID:      "pure-edit-6",
		Kind:    "file_change",
		Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, "big.go"), Kind: "update"}},
	})
	gotPure := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.LoopAlert != nil
	})
	if gotPure.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatFileEdit || gotPure.Triage.LoopAlert.Count != 6 {
		t.Fatalf("expected 6th consecutive edit alert, got %+v", gotPure.Triage.LoopAlert)
	}

	// 3. Passing verification clears prior failure and file edit counts.
	svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-verify-reset")
	for i := 1; i <= 2; i++ {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-verify-reset", &agentproto.TurnItem{
			ID:       "pkgA-fail-init-" + string(rune('0'+i)),
			Kind:     "command",
			Command:  "go test ./pkgA",
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-verify-reset", &agentproto.TurnItem{
		ID:       "pkgA-pass-init",
		Kind:     "command",
		Command:  "go test ./pkgA",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	uiChanges := []string{"ui.go", "ui.go", "other.go", "ui.go", "ui.go"}
	for i, name := range uiChanges {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-verify-reset", &agentproto.TurnItem{
			ID:      "post-pass-edit-" + string(rune('0'+i)),
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, name), Kind: "update"}},
		})
	}
	assertNoAlert("edits after passing verification")

	svc.sched.loopRadar.noteTurnStarted(sess.ID, "turn-cmd-reset")
	for i := 1; i <= 3; i++ {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-cmd-reset", &agentproto.TurnItem{
			ID:       "pkgA-fail-1-" + string(rune('0'+i)),
			Kind:     "command",
			Command:  "go test ./pkgA",
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-cmd-reset", &agentproto.TurnItem{
		ID:       "pkgA-pass-mid",
		Kind:     "command",
		Command:  "go test ./pkgA",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	for i := 1; i <= 3; i++ {
		svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-cmd-reset", &agentproto.TurnItem{
			ID:       "pkgA-fail-2-" + string(rune('0'+i)),
			Kind:     "command",
			Command:  "go test ./pkgA",
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	assertNoAlert("3 fails -> pass -> 3 fails")

	// 4. A successful read-only command does NOT reset genuine command failure counts.
	svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-cmd-reset", &agentproto.TurnItem{
		ID:       "ro-mid-pass",
		Kind:     "command",
		Command:  "rg -n 'go test' internal/",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	svc.sched.loopRadar.noteItemCompleted(sess.ID, "turn-cmd-reset", &agentproto.TurnItem{
		ID:       "pkgA-fail-4th",
		Kind:     "command",
		Command:  "go test ./pkgA",
		Status:   "failed",
		ExitCode: &exitFail,
	})
	gotCmd := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.LoopAlert != nil
	})
	if gotCmd.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatCommandFail || gotCmd.Triage.LoopAlert.Count != 4 {
		t.Fatalf("expected 4th genuine command failure after read-only command to trigger, got %+v", gotCmd.Triage.LoopAlert)
	}
}

func TestTurnLoopRadarAutoClearsOnMidTurnRecovery(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		emitMu sync.Mutex
		emitFn func(agentproto.SessionEvent)
	)
	drv := &stallTestDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
			emitMu.Lock()
			emitFn = emit
			emitMu.Unlock()
			emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
		},
	}
	wsRoot := t.TempDir()
	outsideRoot := loopTestOutsideRoot(t)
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

	proj, _, _ := svc.AddProject("MidTurnRecovery", wsRoot)
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Mid Turn Recovery",
	})
	_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "fix header layout", agentproto.TurnOptions{})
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
	emitItem := func(item agentproto.TurnItem) {
		emitMu.Lock()
		emit := emitFn
		emitMu.Unlock()
		emit(agentproto.SessionEvent{Type: "item_completed", TurnID: turnID, ItemID: item.ID, Item: &item})
	}

	exitFail := int32(1)
	exitOK := int32(0)

	// 1. Trigger observe-mode RepeatFileEdit, then pass a verification command -> LoopAlert, summary, and unread clear.
	for i := 1; i <= 6; i++ {
		emitItem(agentproto.TurnItem{
			ID:      "edit-header-" + string(rune('0'+i)),
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(wsRoot, "header.go"), Kind: "update"}},
		})
	}
	alerted := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.LoopAlert != nil && s.HasUnread
	})
	if alerted.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatFileEdit || alerted.Triage.Summary == "" {
		t.Fatalf("expected RepeatFileEdit alert with summary, got %+v", alerted.Triage)
	}

	emitItem(agentproto.TurnItem{
		ID:       "verify-pass",
		Kind:     "command",
		Command:  "go test ./internal/ui/chat/sidebar",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	cleared := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return (s.Triage == nil || s.Triage.LoopAlert == nil) && !s.HasUnread
	})
	if cleared.Triage != nil && (cleared.Triage.LoopAlert != nil || cleared.Triage.Summary != "" || cleared.Triage.Tier != "") {
		t.Fatalf("expected loop alert, summary, and unrefined tier cleared on recovery, got %+v", cleared.Triage)
	}

	// 2. A genuine subsequent loop in the same turn can still trigger cleanly (RepeatCommandFail),
	// and is cleared when a passing compound && command contains the failed verification command.
	for i := 1; i <= 4; i++ {
		emitItem(agentproto.TurnItem{
			ID:       "foo-fail-" + string(rune('0'+i)),
			Kind:     "command",
			Command:  "go test ./internal/foo",
			Status:   "failed",
			ExitCode: &exitFail,
		})
	}
	cmdAlerted := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.LoopAlert != nil
	})
	if cmdAlerted.Triage.LoopAlert.Kind != agentproto.LoopAlertRepeatCommandFail {
		t.Fatalf("expected subsequent RepeatCommandFail in same turn, got %+v", cmdAlerted.Triage.LoopAlert)
	}

	emitItem(agentproto.TurnItem{
		ID:       "compound-pass",
		Kind:     "command",
		Command:  "echo '== vet' && go vet . && CI=true go test ./internal/foo",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	cmdCleared := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Triage == nil || s.Triage.LoopAlert == nil
	})
	if cmdCleared.Triage != nil && cmdCleared.Triage.LoopAlert != nil {
		t.Fatalf("expected compound passing command to clear RepeatCommandFail, got %+v", cmdCleared.Triage.LoopAlert)
	}

	// 3. ScopeDrift must NOT auto-clear when a verification command passes.
	for i := 1; i <= 2; i++ {
		emitItem(agentproto.TurnItem{
			ID:      "outside-edit-" + string(rune('0'+i)),
			Kind:    "file_change",
			Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(outsideRoot, "outside"+string(rune('0'+i))+".go"), Kind: "update"}},
		})
	}
	scopeAlerted := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.LoopAlert != nil
	})
	if scopeAlerted.Triage.LoopAlert.Kind != agentproto.LoopAlertScopeDrift {
		t.Fatalf("expected ScopeDrift alert, got %+v", scopeAlerted.Triage.LoopAlert)
	}
	emitItem(agentproto.TurnItem{
		ID:       "verify-after-scope",
		Kind:     "command",
		Command:  "go test ./...",
		Status:   "completed",
		ExitCode: &exitOK,
	})
	time.Sleep(80 * time.Millisecond)
	afterScope, _, ok := svc.store.FindSession(sess.ID)
	if !ok || afterScope.Triage == nil || afterScope.Triage.LoopAlert == nil ||
		afterScope.Triage.LoopAlert.Kind != agentproto.LoopAlertScopeDrift {
		t.Fatalf("ScopeDrift must remain active after passing verification, got %+v", afterScope.Triage)
	}
}
