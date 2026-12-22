//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/resourcediag"
)

type stallTestDriver struct {
	name        string
	onStart     func(turnID string, emit func(agentproto.SessionEvent))
	onInterrupt func(turnID string, emit func(agentproto.SessionEvent))
	probeFn     func(sessionID string, cachedPaths map[string]string, cachedStats map[string]TurnStallTaskLogStat, cachedChildren map[string]int64, now time.Time) TurnStallProbeResult
	timeoutFn   func(sessionID, turnID, kind, reason string) bool
}

func (d *stallTestDriver) Name() string { return d.name }
func (d *stallTestDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return &stallTestSession{cfg: cfg, drv: d}, nil
}
func (d *stallTestDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *stallTestDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *stallTestDriver) Close() error { return nil }

func (d *stallTestDriver) ExtendDetachedTools(string, time.Time, time.Duration) bool { return false }

func (d *stallTestDriver) ProbeActiveTurnActivity(sessionID string, cachedPaths map[string]string, cachedStats map[string]TurnStallTaskLogStat, cachedChildren map[string]int64, now time.Time) TurnStallProbeResult {
	if d.probeFn != nil {
		return d.probeFn(sessionID, cachedPaths, cachedStats, cachedChildren, now)
	}
	return TurnStallProbeResult{}
}

func (d *stallTestDriver) TimeoutActiveTurn(sessionID, turnID, kind, reason string) bool {
	if d.timeoutFn != nil {
		return d.timeoutFn(sessionID, turnID, kind, reason)
	}
	return false
}

type stallTestSession struct {
	cfg     ProviderSessionConfig
	drv     *stallTestDriver
	mu      sync.Mutex
	turnSeq int
}

func (s *stallTestSession) Driver() string             { return s.drv.name }
func (s *stallTestSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *stallTestSession) ServerID() string           { return s.cfg.ServerID }
func (s *stallTestSession) NativeThreadID() string     { return "thr-" + s.cfg.SessionID }
func (s *stallTestSession) Cwd() string                { return s.cfg.Cwd }
func (s *stallTestSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *stallTestSession) CurrentModel() string       { return "mock-model" }
func (s *stallTestSession) CurrentEffort() string      { return "medium" }
func (s *stallTestSession) Alive() bool                { return true }
func (s *stallTestSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *stallTestSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *stallTestSession) StartTurn(_ context.Context, _ ProviderTurnRequest) (string, error) {
	s.mu.Lock()
	s.turnSeq++
	turnID := fmt.Sprintf("turn-stall-%d", s.turnSeq)
	s.mu.Unlock()
	go func() {
		if s.drv.onStart != nil {
			s.drv.onStart(turnID, s.cfg.OnEvent)
		}
	}()
	return turnID, nil
}
func (s *stallTestSession) SteerTurn(context.Context, ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *stallTestSession) InterruptTurn(_ context.Context, turnID string) error {
	if s.drv.onInterrupt != nil {
		go s.drv.onInterrupt(turnID, s.cfg.OnEvent)
	}
	return nil
}
func (s *stallTestSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", nil
}
func (s *stallTestSession) Close() error { return nil }

func configureFastStallMonitor(svc *Service, check, highWarn, highTimeout, genWarn, genTimeout, chanTimeout time.Duration) {
	svc.stallMonitor.mu.Lock()
	svc.stallMonitor.checkInterval = check
	svc.stallMonitor.highConfWarnAfter = highWarn
	svc.stallMonitor.highConfTimeout = highTimeout
	svc.stallMonitor.generalWarnAfter = genWarn
	svc.stallMonitor.generalTimeout = genTimeout
	svc.stallMonitor.channelTimeout = chanTimeout
	svc.stallMonitor.interruptGrace = 300 * time.Millisecond
	svc.stallMonitor.mu.Unlock()
}

func waitForSessionIndex(t *testing.T, svc *Service, sessionID string, timeout time.Duration, pred func(agentproto.Session) bool) agentproto.Session {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, s := range svc.Index().Sessions {
			if s.ID == sessionID && pred(s) {
				return s
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, s := range svc.Index().Sessions {
		if s.ID == sessionID {
			t.Fatalf("timed out waiting for session %s condition; last=%+v stall=%+v", sessionID, s, s.TurnStall)
		}
	}
	t.Fatalf("session %s not found in index", sessionID)
	return agentproto.Session{}
}

func TestTurnStallMonitorGenericDriverWarnSnoozeAndAutoStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		emitMu       sync.Mutex
		emitFn       func(agentproto.SessionEvent)
		activeTurnID atomic.Value
		interrupted  atomic.Int32
	)
	drv := &stallTestDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
			activeTurnID.Store(turnID)
			emitMu.Lock()
			emitFn = emit
			emitMu.Unlock()
			emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			emit(agentproto.SessionEvent{
				Type:   "item_started",
				TurnID: turnID,
				Item:   &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Command: "python3 parse.py", Status: "running"},
			})
		},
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

	if svc.stallMonitor.isRunning() {
		t.Fatal("stallMonitor must not run before any turn starts")
	}
	configureFastStallMonitor(svc, 15*time.Millisecond, 50*time.Millisecond, 220*time.Millisecond, 80*time.Millisecond, 260*time.Millisecond, 220*time.Millisecond)

	proj, _, err := svc.AddProject("GenericStall", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Claude Stall",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run long task", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if !svc.stallMonitor.isRunning() {
		t.Fatal("expected stallMonitor loop to run while turn is active")
	}

	// Non-progress token_usage_updated must NOT prevent stall warning.
	time.Sleep(45 * time.Millisecond)
	emitMu.Lock()
	emit := emitFn
	emitMu.Unlock()
	if emit != nil {
		emit(agentproto.SessionEvent{Type: "token_usage_updated", TurnID: activeTurnID.Load().(string), TokenUsage: &agentproto.TokenUsageSnapshot{TotalTokens: 100}})
	}

	warned := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall != nil && s.TurnStall.Kind == agentproto.StallKindSilentOutput
	})
	if warned.TurnStall.Command != "python3 parse.py" {
		t.Fatalf("expected active command in TurnStall, got %+v", warned.TurnStall)
	}

	// Real progress delta clears TurnStall.
	emit(agentproto.SessionEvent{Type: "command_output_delta", TurnID: activeTurnID.Load().(string), ItemID: "cmd-1", Delta: "line 2\n"})
	waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall == nil
	})

	// Wait for warning again, then test ExtendTurnStall snooze clears it past normal timeout.
	waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall != nil
	})
	if err := svc.ExtendTurnStall(sess.ID, 2*time.Minute); err != nil {
		t.Fatalf("ExtendTurnStall: %v", err)
	}
	snoozed := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall == nil
	})
	if snoozed.Status != "running" {
		t.Fatalf("expected session still running after ExtendTurnStall, got %q", snoozed.Status)
	}
	time.Sleep(180 * time.Millisecond)
	if interrupted.Load() != 0 {
		t.Fatalf("expected ExtendTurnStall to defer auto-stop, got interrupted=%d", interrupted.Load())
	}

	// Reset extendedUntil to simulate snooze expiry, then let auto-stop fire cleanly.
	svc.stallMonitor.mu.Lock()
	if tr := svc.stallMonitor.sessions[sess.ID]; tr != nil {
		tr.extendedUntil = time.Time{}
		tr.lastActivityAt = time.Now().Add(-300 * time.Millisecond)
	}
	svc.stallMonitor.mu.Unlock()

	stopped := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Status == "error" && s.TurnStall == nil
	})
	if interrupted.Load() != 1 || !strings.Contains(stopped.LastError, "auto-stopped") {
		t.Fatalf("expected auto-stop with LastError and 1 interrupt, got interrupted=%d status=%q err=%q", interrupted.Load(), stopped.Status, stopped.LastError)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.stallMonitor.isRunning() {
		time.Sleep(10 * time.Millisecond)
	}
	if svc.stallMonitor.isRunning() {
		t.Fatal("expected stallMonitor loop to stop when 0 sessions remain active")
	}
}

func TestTurnStallMonitorResourceActivityFusion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		actMu sync.Mutex
		acts  = make(map[string]resourcediag.SessionActivity)
	)
	drv := &stallTestDriver{
		name: agentproto.DriverCodex,
		onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
			emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			emit(agentproto.SessionEvent{
				Type:   "item_started",
				TurnID: turnID,
				Item:   &agentproto.TurnItem{ID: "cmd-spin", Kind: "command", Command: "python3 migrate.py", Status: "running"},
			})
		},
		onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
			emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "interrupted"})
		},
	}

	svc, err := New(Options{
		StateDir: t.TempDir(),
		Drivers:  map[string]ProviderDriver{agentproto.DriverCodex: drv},
		SessionResourceActivity: func(sid string) (resourcediag.SessionActivity, bool) {
			actMu.Lock()
			defer actMu.Unlock()
			a, ok := acts[sid]
			return a, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Make high-conf tier noticeably faster than general tier so order is verifiable.
	configureFastStallMonitor(svc, 15*time.Millisecond, 40*time.Millisecond, 180*time.Millisecond, 120*time.Millisecond, 500*time.Millisecond, 400*time.Millisecond)

	proj, _, err := svc.AddProject("FusionProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessSpin, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex, Title: "Spin"})
	if err != nil {
		t.Fatal(err)
	}
	sessIdle, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex, Title: "IdleProc"})
	if err != nil {
		t.Fatal(err)
	}

	actMu.Lock()
	acts[sessSpin.ID] = resourcediag.SessionActivity{
		SampledAt:         time.Now(),
		ProcessCount:      1,
		TotalCPUPercent:   99.8,
		TopProcessName:    "python3.12",
		TopProcessPID:     97228,
		TopProcessCPU:     99.8,
		SingleCoreSpinFor: 60 * time.Millisecond,
	}
	acts[sessIdle.ID] = resourcediag.SessionActivity{
		SampledAt:      time.Now(),
		ProcessCount:   1,
		TopProcessName: "curl",
		TopProcessPID:  97229,
		IdleHungFor:    60 * time.Millisecond,
	}
	actMu.Unlock()

	if _, _, err := svc.StartTurnWithOptions(ctx, sessSpin.ID, "spin", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sessIdle.ID, "idle", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	spinWarn := waitForSessionIndex(t, svc, sessSpin.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall != nil
	})
	if spinWarn.TurnStall.Kind != agentproto.StallKindSingleCoreSpin || spinWarn.TurnStall.ProcessName != "python3.12" || spinWarn.TurnStall.CPUPercent != 100 {
		t.Fatalf("expected early single_core_spin warning, got %+v", spinWarn.TurnStall)
	}

	idleWarn := waitForSessionIndex(t, svc, sessIdle.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall != nil
	})
	if idleWarn.TurnStall.Kind != agentproto.StallKindIdleProcess || idleWarn.TurnStall.ProcessName != "curl" {
		t.Fatalf("expected early idle_process warning, got %+v", idleWarn.TurnStall)
	}

	// Both high-conf sessions should auto-stop before generalTimeout (500ms).
	spinDone := waitForSessionIndex(t, svc, sessSpin.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.Status == "error"
	})
	if !strings.Contains(spinDone.LastError, "python3.12") || !strings.Contains(spinDone.LastError, "possible loop") {
		t.Fatalf("unexpected spin stop error: %q", spinDone.LastError)
	}
}

func TestTurnStallMonitorAntigravityInTurnCommandBlindSpotRegression(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "task-4097.log")
	if err := os.WriteFile(logPath, []byte("started\n"), 0644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	var timedOut atomic.Bool
	drv := &stallTestDriver{
		name: agentproto.EngineAntigravity,
		onInterrupt: func(turnID string, emit func(agentproto.SessionEvent)) {
			emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "failed", Error: "auto-stopped stalled turn"})
		},
		probeFn: func(_ string, _ map[string]string, cachedStats map[string]TurnStallTaskLogStat, _ map[string]int64, _ time.Time) TurnStallProbeResult {
			fi, sErr := os.Stat(logPath)
			if sErr != nil {
				return TurnStallProbeResult{IsAntigravity: true, HasOpenNonDaemonTools: true, ActiveCommand: "python3 migrate_agentsvc.py"}
			}
			cur := TurnStallTaskLogStat{Size: fi.Size(), ModTimeNano: fi.ModTime().UnixNano()}
			grew := false
			if prev, ok := cachedStats["call_in_turn_4097"]; ok && (cur.Size != prev.Size || cur.ModTimeNano != prev.ModTimeNano) {
				grew = true
			}
			return TurnStallProbeResult{
				IsAntigravity:         true,
				HasOpenNonDaemonTools: true,
				ActiveCommand:         "python3 migrate_agentsvc.py",
				Grew:                  grew,
				InitialModTime:        fi.ModTime(),
				LogPaths:              map[string]string{"call_in_turn_4097": logPath},
				LogStats:              map[string]TurnStallTaskLogStat{"call_in_turn_4097": cur},
			}
		},
		timeoutFn: func(sessionID, turnID, _, reason string) bool {
			if timedOut.Swap(true) {
				return true
			}
			go func() {
				time.Sleep(10 * time.Millisecond)
				svc.handleDriverSessionEvent(sessionID, agentproto.SessionEvent{
					Type:      "turn_completed",
					SessionID: sessionID,
					TurnID:    turnID,
					Status:    "failed",
					Error:     reason,
				})
			}()
			return true
		},
	}
	svc.RegisterDriver(drv)
	// A wide gap between warning and stop, so a busy machine cannot skip past the
	// warning before the test sees it.
	configureFastStallMonitor(svc, 15*time.Millisecond, 60*time.Millisecond, time.Second, 60*time.Millisecond, time.Second, time.Second)

	proj, _, err := svc.AddProject("AgyBlindSpot", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run migration", agentproto.TurnOptions{Engine: agentproto.EngineAntigravity}); err != nil {
		t.Fatal(err)
	}

	// While task-4097.log keeps growing past 100ms (> 60ms warnAfter), TurnStall must NOT appear.
	for range 5 {
		time.Sleep(25 * time.Millisecond)
		if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0644); err == nil {
			_, _ = f.WriteString("progress\n")
			_ = f.Close()
		}
		for _, s := range svc.Index().Sessions {
			if s.ID == sess.ID && s.TurnStall != nil {
				t.Fatalf("must not warn while task log is still growing: %+v", s.TurnStall)
			}
		}
	}

	// Now freeze task-4097.log -> TurnStall warns and auto-stops!
	warned := waitForSessionIndex(t, svc, sess.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TurnStall != nil
	})
	if warned.TurnStall.Command == "" {
		t.Fatalf("expected active command in Antigravity in-turn TurnStall, got %+v", warned.TurnStall)
	}

	stopped := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Status == "error"
	})
	if !strings.Contains(stopped.LastError, "auto-stopped") {
		t.Fatalf("expected Antigravity in-turn stall auto-stop error, got %q", stopped.LastError)
	}
}

func (m *turnStallMonitor) isRunning() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// Codex's Persistent mode sleeps between checks, up to 12 hours. A planned sleep
// is waiting on purpose: no stall warning and no auto-stop until it is due, and
// silence after it ends counts again.
func TestTurnStallMonitorPlannedSleepIsNotAStall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		emitMu       sync.Mutex
		emitFn       func(agentproto.SessionEvent)
		activeTurnID atomic.Value
		interrupted  atomic.Int32
	)
	drv := &stallTestDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
			activeTurnID.Store(turnID)
			emitMu.Lock()
			emitFn = emit
			emitMu.Unlock()
			emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			emit(agentproto.SessionEvent{
				Type:   "item_started",
				TurnID: turnID,
				Item:   &agentproto.TurnItem{ID: "sleep-1", Kind: "sleep", DurationMs: int64(time.Hour / time.Millisecond), Status: "running"},
			})
		},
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
	configureFastStallMonitor(svc, 15*time.Millisecond, 50*time.Millisecond, 120*time.Millisecond, 50*time.Millisecond, 120*time.Millisecond, 120*time.Millisecond)

	proj, _, err := svc.AddProject("SleepStall", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude, Title: "Sleeping"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "watch the deploy", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	// Several times the auto-stop limit passes while the hour-long sleep is open.
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		for _, s := range svc.Index().Sessions {
			if s.ID == sess.ID && s.TurnStall != nil {
				t.Fatalf("planned sleep reported as a stall: %+v", s.TurnStall)
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if interrupted.Load() != 0 {
		t.Fatalf("planned sleep was auto-stopped %d times", interrupted.Load())
	}

	// Once the sleep ends, silence counts again.
	emitMu.Lock()
	emit := emitFn
	emitMu.Unlock()
	emit(agentproto.SessionEvent{
		Type:   "item_completed",
		TurnID: activeTurnID.Load().(string),
		Item:   &agentproto.TurnItem{ID: "sleep-1", Kind: "sleep", Status: "completed"},
	})
	waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Status == "error"
	})
	if interrupted.Load() != 1 {
		t.Fatalf("silence after the sleep should auto-stop once, got %d", interrupted.Load())
	}
}
