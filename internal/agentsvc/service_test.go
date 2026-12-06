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
	"unicode/utf8"

	"kong/internal/kongdb"
)

func TestStorePersistenceAndDeduplication(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	storePath := filepath.Join(tmp, "state", "agent_store.json")
	st, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	p1, _, created1, err := st.AddProject("", projDir)
	if err != nil {
		t.Fatalf("AddProject 1: %v", err)
	}
	if !created1 || p1.Name != "repo" {
		t.Fatalf("unexpected project 1: created=%v proj=%+v", created1, p1)
	}

	// Same path should return existing project cleanly.
	p2, _, created2, err := st.AddProject("ignored", projDir)
	if err != nil || created2 || p2.ID != p1.ID {
		t.Fatalf("expected existing project, got p2=%+v created2=%v err=%v", p2, created2, err)
	}

	sess, _, err := st.CreateSession(p1.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	snap := reloaded.Snapshot()
	if len(snap.Projects) != 1 || len(snap.Sessions) != 1 || snap.Sessions[0].ID != sess.ID {
		t.Fatalf("unexpected reloaded snapshot: %+v", snap)
	}

	snap, err = reloaded.RemoveProject(p1.ID)
	if err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	if len(snap.Projects) != 0 || len(snap.Sessions) != 0 {
		t.Fatalf("expected archived project & session excluded, got %+v", snap)
	}
}

func TestDeltaBatcherOrderingAndUTF8Chunking(t *testing.T) {
	var mu sync.Mutex
	var events []agentproto.SessionEvent
	b := newDeltaBatcherWithConfig(25*time.Millisecond, 10, func(ev agentproto.SessionEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	defer b.Close()

	// Multi-byte UTF-8 text ("你好世界测试") exceeds 10 bytes and must split on rune boundaries.
	b.Add(agentproto.SessionEvent{SessionID: "s1", TurnID: "t1", ItemID: "i1", Type: "agent_delta", Delta: "你好世界"})
	b.Add(agentproto.SessionEvent{SessionID: "s1", TurnID: "t1", ItemID: "i1", Type: "agent_delta", Delta: "测试"})
	b.FlushItem("s1", "t1", "i1")

	mu.Lock()
	got := append([]agentproto.SessionEvent(nil), events...)
	mu.Unlock()

	if len(got) < 2 {
		t.Fatalf("expected chunked events >= 2, got %+v", got)
	}
	var joined strings.Builder
	for idx, ev := range got {
		if !utf8.ValidString(ev.Delta) {
			t.Fatalf("chunk %d invalid UTF-8: %q", idx, ev.Delta)
		}
		if len(ev.Delta) > 10 {
			t.Fatalf("chunk %d exceeded maxBytes: %d", idx, len(ev.Delta))
		}
		if ev.ChunkIndex != idx || ev.ChunkTotal != len(got) {
			t.Fatalf("chunk %d metadata mismatch: %+v", idx, ev)
		}
		joined.WriteString(ev.Delta)
	}
	if joined.String() != "你好世界测试" {
		t.Fatalf("reconstructed delta=%q", joined.String())
	}
}

func TestMergedPathEnvFindsShellProbedBinary(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "shellbin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCodex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	mergedPath, gotEnv := buildMergedPathEnv(
		context.Background(),
		func(k string) string {
			if k == "SHELL" {
				return "/bin/zsh"
			}
			return "/usr/bin"
		},
		func() []string { return []string{"PATH=/usr/bin", "HOME=" + tmp} },
		func() (string, error) { return tmp, nil },
		func(context.Context, string) string { return binDir + ":/usr/local/bin" },
	)
	gotBin, err := findBinaryInPath(mergedPath, "codex")
	if err != nil {
		t.Fatalf("findBinaryInPath: %v", err)
	}
	if gotBin != fakeCodex {
		t.Fatalf("codexPath=%q, want %q", gotBin, fakeCodex)
	}
	foundPath := false
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "PATH=") && strings.Contains(kv, binDir) {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("merged PATH missing shell bin in env: %v", gotEnv)
	}
}

func TestUnwrapShellCommand(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`/bin/zsh -lc 'cat go.mod'`, `cat go.mod`},
		{`/bin/zsh -lc pwd`, `pwd`},
		{`'/bin/zsh' -lc pwd`, `pwd`},
		{`/bin/bash -c ./script/check.sh`, `./script/check.sh`},
		{`/usr/bin/env zsh -lc 'git status'`, `git status`},
		{`/bin/zsh -l -c pwd`, `pwd`},
		{`/bin/zsh -lc 'echo $1' _ foo`, `/bin/zsh -lc 'echo $1' _ foo`},
		{`bash -lc "rg -n 'foo' ."`, `rg -n 'foo' .`},
		{`/bin/sh -c 'echo '\''hi'\'''`, `echo 'hi'`},
		{`/bin/zsh -lc "echo \"quoted\" && ls"`, `echo "quoted" && ls`},
		{`go test ./...`, `go test ./...`},
		{`/bin/zsh -lc 'echo line1
echo line2'`, "echo line1\necho line2"},
		{"/bin/zsh -lc \"keel-browser nodejs <<'JS'\n\"'console.log(`${url}`);'\"\nJS\"", "keel-browser nodejs <<'JS'\nconsole.log(`${url}`);\nJS"},
	}
	for _, tc := range cases {
		if got := agentproto.UnwrapShellCommand(tc.in); got != tc.want {
			t.Fatalf("UnwrapShellCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := unwrapShellArgv([]string{"/bin/zsh", "-lc", "git status --short"}); got != "git status --short" {
		t.Fatalf("unwrapShellArgv = %q, want %q", got, "git status --short")
	}
	if got := unwrapShellArgv([]string{"/bin/zsh", "-lc", "pwd"}); got != "pwd" {
		t.Fatalf("unwrapShellArgv bareword = %q, want %q", got, "pwd")
	}
}

// settleCodexServiceState lets background title and suggestion samples finish
// their final store write before t.TempDir removes the state directory. Close
// cancels and waits for sample RPCs, but a sample that has already claimed its
// slot can still be persisting its result when Close returns.
func settleAgentServiceState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
}

func TestStorePinningAndFractionalReorder(t *testing.T) {
	tmp := t.TempDir()
	projADir := filepath.Join(tmp, "alpha")
	projBDir := filepath.Join(tmp, "beta")
	if err := os.MkdirAll(projADir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projBDir, 0o755); err != nil {
		t.Fatal(err)
	}

	nowTick := int64(1000)
	stateDir := filepath.Join(tmp, "state")
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.store.now = func() time.Time {
		nowTick += 10
		return time.UnixMilli(nowTick)
	}
	defer svc.Close()

	pA, _, err := svc.AddProject("Alpha", projADir)
	if err != nil {
		t.Fatal(err)
	}
	pB, snap, err := svc.AddProject("Beta", projBDir)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pA.ID || snap.Projects[1].ID != pB.ID {
		t.Fatalf("expected unpinned projects in creation order, got %+v", snap.Projects)
	}

	// Pinning Beta moves Beta ahead of Alpha.
	if _, snap, err = svc.SetProjectPinned(pB.ID, true); err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pB.ID || snap.Projects[0].PinnedAt == nil {
		t.Fatalf("expected pinned project Beta first, got %+v", snap.Projects)
	}
	if _, snap, err = svc.SetProjectPinned(pB.ID, false); err != nil {
		t.Fatal(err)
	}
	if snap.Projects[0].ID != pA.ID || snap.Projects[1].PinnedAt != nil {
		t.Fatalf("expected unpinned project Beta restored after Alpha, got %+v", snap.Projects)
	}

	// Pin 3 sessions and verify fractional PinOrderKey ordering & MovePinnedSession up/down.
	s1, _, err := svc.CreateSession(pA.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := svc.CreateSession(pA.ID, "S2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s3, _, err := svc.CreateSession(pB.ID, "S3", "", "")
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err = svc.SetSessionPinned(s1.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.SetSessionPinned(s2.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, snap, err = svc.SetSessionPinned(s3.ID, true); err != nil {
		t.Fatal(err)
	}
	pinnedIDs := func(s agentproto.IndexSnapshot) []string {
		var onlyPinned []agentproto.Session
		for _, item := range s.Sessions {
			if item.PinnedAt != nil {
				onlyPinned = append(onlyPinned, item)
			}
		}
		sorted := agentproto.SortPinnedSessions(onlyPinned)
		ids := make([]string, len(sorted))
		for i, item := range sorted {
			ids[i] = item.ID
		}
		return ids
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s2.ID+","+s3.ID {
		t.Fatalf("initial pinned order=%v, want [%s %s %s]", got, s1.ID, s2.ID, s3.ID)
	}

	// Move S3 up twice -> S3 becomes first.
	if _, snap, err = svc.MovePinnedSession(s3.ID, -1); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s3.ID+","+s2.ID {
		t.Fatalf("after 1st move up=%v", got)
	}
	if _, snap, err = svc.MovePinnedSession(s3.ID, -1); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s3.ID+","+s1.ID+","+s2.ID {
		t.Fatalf("after 2nd move up=%v", got)
	}

	// Re-pinning Beta and reloading from disk must preserve both project pin and session pin order.
	if _, _, err = svc.SetProjectPinned(pB.ID, true); err != nil {
		t.Fatal(err)
	}
	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	snap2 := svc2.Index()
	if snap2.Projects[0].ID != pB.ID || snap2.Projects[0].PinnedAt == nil {
		t.Fatalf("reloaded pinned project lost: %+v", snap2.Projects)
	}
	if got := pinnedIDs(snap2); strings.Join(got, ",") != s3.ID+","+s1.ID+","+s2.ID {
		t.Fatalf("reloaded pinned session order=%v", got)
	}

	// Archiving s3 clears its pin state.
	if snap, err = svc2.ArchiveSession(context.Background(), s3.ID); err != nil {
		t.Fatal(err)
	}
	if got := pinnedIDs(snap); strings.Join(got, ",") != s1.ID+","+s2.ID {
		t.Fatalf("after archive pinned order=%v", got)
	}
}

func TestNewServiceRecoversStaleRunningSessions(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	storePath := filepath.Join(stateDir, "agent_store.json")

	st, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("CrashRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSessionWithSandbox(proj.ID, "Stuck Running", "gpt-5.4", "medium", agentproto.RuntimeModeWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UnixMilli()
	if _, _, err := st.UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.SetActiveNativeThreadID("thr-crashed")
		s.TurnStartedAt = &started
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	snap := svc.Index()
	if len(snap.Sessions) != 1 || snap.Sessions[0].Status != "interrupted" || snap.Sessions[0].TurnStartedAt != nil || !snap.Sessions[0].InterruptedByRestart {
		t.Fatalf("expected stale running session recovered to restart-interrupted with nil TurnStartedAt, got %+v", snap.Sessions)
	}

	reopened, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	rs, _, ok := reopened.FindSession(sess.ID)
	if !ok || rs.Status != "interrupted" || rs.TurnStartedAt != nil || !rs.InterruptedByRestart {
		t.Fatalf("expected recovered restart-interrupted state persisted on disk, got %+v ok=%v", rs, ok)
	}
}

// Reopen just the durable session metadata, as a fresh server would after losing its runtime.
func checkBackgroundRestartFromDisk(t *testing.T, svc *Service, sessionID string, wantStatus string, wantContinue bool) {
	t.Helper()
	stateDir := t.TempDir()
	srcDB, err := kongdb.OpenStateDir(svc.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := srcDB.LoadAgentStore()
	_ = srcDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	copyDB, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDB.SaveAgentStore(st); err != nil {
		_ = copyDB.Close()
		t.Fatal(err)
	}
	_ = copyDB.Close()
	restarted, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	got, _, found := restarted.store.FindSession(sessionID)
	if !found || got.Status != wantStatus || got.InterruptedByRestart != wantContinue || got.HasActiveWork() || got.TurnStartedAt != nil {
		t.Errorf("after restart: status=%q continue=%v active=%v started=%v, want status=%q continue=%v and no live work",
			got.Status, got.InterruptedByRestart, got.HasActiveWork(), got.TurnStartedAt, wantStatus, wantContinue)
	}
}

func TestProviderBackgroundWorkRestartRecovery(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Background recovery", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	provider := &stubBgCountProviderSession{}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: provider}
	svc.providers.providerMu.Unlock()
	setCount := func(n int32) {
		provider.bgCount.Store(n)
		svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{Type: "background_tasks_changed", BackgroundTaskCount: int(n)})
	}

	setCount(2)
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{Type: "turn_completed", TurnID: "t1", Status: "completed"})
	setCount(1)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
	setCount(0)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "idle", false)

	setCount(1)
	svc.setSessionAwaitingInput(sess.ID, true)
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", false)
	svc.setSessionAwaitingInput(sess.ID, false)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
}

type spyBgInterruptSession struct {
	ProviderSession
	svc           *Service
	sessionID     string
	mu            sync.Mutex
	bgCount       int
	interruptArgs []string
}

func (s *spyBgInterruptSession) Driver() string { return agentproto.EngineClaude }
func (s *spyBgInterruptSession) Alive() bool    { return true }
func (s *spyBgInterruptSession) Close() error   { return nil }
func (s *spyBgInterruptSession) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bgCount
}
func (s *spyBgInterruptSession) HasRunningBackgroundTasks() bool {
	return s.RunningBackgroundTaskCount() > 0
}
func (s *spyBgInterruptSession) InterruptTurn(_ context.Context, turnID string) error {
	s.mu.Lock()
	s.interruptArgs = append(s.interruptArgs, turnID)
	s.bgCount = 0
	s.mu.Unlock()
	s.svc.handleDriverSessionEvent(s.sessionID, agentproto.SessionEvent{
		Type:                "background_tasks_changed",
		BackgroundTaskCount: 0,
	})
	return nil
}

func TestInterruptTurnStopsProviderBackgroundTasksAfterTurnSettled(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("BgInterrupt", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Powershell bg", "", "")
	if err != nil {
		t.Fatal(err)
	}
	provider := &spyBgInterruptSession{svc: svc, sessionID: sess.ID, bgCount: 1}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: provider}
	svc.providers.providerMu.Unlock()

	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{Type: "turn_completed", TurnID: "t1", Status: "completed"})
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 || idx.Sessions[0].Status != "running" {
		t.Fatalf("expected running session with BackgroundTaskCount=1 after turn settled, got %+v", idx.Sessions)
	}
	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	provider.mu.Lock()
	args := append([]string(nil), provider.interruptArgs...)
	provider.mu.Unlock()
	if len(args) != 1 || args[0] != "" {
		t.Fatalf("expected InterruptTurn forwarded with empty turnID, got %+v", args)
	}
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 0 || idx.Sessions[0].Status != "idle" {
		t.Fatalf("expected idle session with BackgroundTaskCount=0 after InterruptTurn, got %+v", idx.Sessions)
	}
}

type spyWakeupProviderSession struct {
	ProviderSession
	svc           *Service
	sessionID     string
	mu            sync.Mutex
	bgCount       int
	wakeupPending bool
	interruptArgs []string
}

func (s *spyWakeupProviderSession) Driver() string         { return agentproto.DriverClaude }
func (s *spyWakeupProviderSession) NativeThreadID() string { return "claude-thread-wakeup" }
func (s *spyWakeupProviderSession) Alive() bool            { return true }
func (s *spyWakeupProviderSession) Close() error           { return nil }
func (s *spyWakeupProviderSession) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bgCount
}
func (s *spyWakeupProviderSession) HasRunningBackgroundTasks() bool {
	return s.RunningBackgroundTaskCount() > 0
}
func (s *spyWakeupProviderSession) HasPendingBackgroundWakeup() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wakeupPending
}
func (s *spyWakeupProviderSession) InterruptTurn(_ context.Context, turnID string) error {
	s.mu.Lock()
	s.interruptArgs = append(s.interruptArgs, turnID)
	s.bgCount = 0
	s.wakeupPending = false
	s.mu.Unlock()
	s.svc.handleDriverSessionEvent(s.sessionID, agentproto.SessionEvent{
		Type:                    "background_tasks_changed",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: false,
	})
	return nil
}

func TestOutOfTurnProviderWakeupMaintainsRunningStateAndPersistsHistory(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Game", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Single-player MMO design",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := &spyWakeupProviderSession{svc: svc, sessionID: sess.ID, bgCount: 1}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{
		ps:         provider,
		driverName: agentproto.DriverClaude,
	}
	svc.providers.providerMu.Unlock()

	// 1. Turn 1 finishes while 1 background task is still running.
	turn1Start := time.Now().Add(-2 * time.Minute).UnixMilli()
	svc.resolveTurnStartedAt(sess.ID, false, turn1Start)
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{Type: "turn_completed", TurnID: "claude-turn-1", Status: "completed"})
	idx := svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || idx.Sessions[0].BackgroundTaskCount != 1 || idx.Sessions[0].TurnStartedAt == nil {
		t.Fatalf("expected running session with bg=1 after turn 1, got %+v", idx.Sessions)
	}
	origStart := *idx.Sessions[0].TurnStartedAt

	// 2. Background task finishes and arms wakeupPending -> stays running with TurnStartedAt preserved.
	provider.mu.Lock()
	provider.bgCount = 0
	provider.wakeupPending = true
	provider.mu.Unlock()
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:                    "background_tasks_changed",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: true,
	})
	idx = svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || !idx.Sessions[0].BackgroundWakeupPending || !idx.Sessions[0].HasActiveWork() {
		t.Fatalf("expected running session during BackgroundWakeupPending, got %+v", idx.Sessions)
	}
	if idx.Sessions[0].TurnStartedAt == nil || *idx.Sessions[0].TurnStartedAt != origStart {
		t.Fatalf("expected TurnStartedAt=%d preserved during BackgroundWakeupPending, got %+v", origStart, idx.Sessions[0].TurnStartedAt)
	}

	// 3. Autonomous wakeup turn starts without StartTurn -> promotes directly to active running turn.
	provider.mu.Lock()
	provider.wakeupPending = false
	provider.mu.Unlock()
	wakeupTurnID := "claude-turn-wakeup-2"
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:     "turn_started",
		ThreadID: "claude-thread-wakeup",
		TurnID:   wakeupTurnID,
		Status:   "running",
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:     "item_started",
		ThreadID: "claude-thread-wakeup",
		TurnID:   wakeupTurnID,
		ItemID:   "asst-wakeup-1",
		Status:   "running",
		Item:     &agentproto.TurnItem{ID: "asst-wakeup-1", Kind: "assistant", Status: "running"},
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:     "agent_delta",
		ThreadID: "claude-thread-wakeup",
		TurnID:   wakeupTurnID,
		ItemID:   "asst-wakeup-1",
		Delta:    "The gateway test is done.",
	})
	svc.FlushSession(sess.ID)

	idx = svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || idx.Sessions[0].BackgroundWakeupPending || !idx.Sessions[0].HasActiveWork() {
		t.Fatalf("expected active running session during autonomous wakeup, got %+v", idx.Sessions)
	}
	if idx.Sessions[0].TurnStartedAt == nil || *idx.Sessions[0].TurnStartedAt != origStart {
		t.Fatalf("expected TurnStartedAt=%d preserved into autonomous wakeup, got %+v", origStart, idx.Sessions[0].TurnStartedAt)
	}
	if got := svc.ActiveTurnID(sess.ID); got != wakeupTurnID {
		t.Fatalf("expected ActiveTurnID=%q, got %q", wakeupTurnID, got)
	}
	if svc.ActiveTurnCount() != 1 {
		t.Fatalf("expected ActiveTurnCount=1 during autonomous wakeup, got %d", svc.ActiveTurnCount())
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession mid-wakeup: %v", err)
	}
	if hyd.Session.Status != "running" || hyd.ActiveTurnID != wakeupTurnID {
		t.Fatalf("expected HydrateSession running with ActiveTurnID=%q, got status=%q active=%q", wakeupTurnID, hyd.Session.Status, hyd.ActiveTurnID)
	}

	// 4. Autonomous wakeup completes -> persists turn to local history and transitions cleanly to idle.
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:     "item_completed",
		ThreadID: "claude-thread-wakeup",
		TurnID:   wakeupTurnID,
		ItemID:   "asst-wakeup-1",
		Status:   "completed",
		Item:     &agentproto.TurnItem{ID: "asst-wakeup-1", Kind: "assistant", Text: "The gateway test is done.", Status: "completed"},
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:     "turn_completed",
		ThreadID: "claude-thread-wakeup",
		TurnID:   wakeupTurnID,
		Status:   "completed",
	})

	idx = svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "idle" || idx.Sessions[0].HasActiveWork() || idx.Sessions[0].TurnStartedAt != nil || !idx.Sessions[0].HasUnread {
		t.Fatalf("expected idle unread session after autonomous wakeup settled, got %+v", idx.Sessions)
	}
	if svc.ActiveTurnCount() != 0 {
		t.Fatalf("expected ActiveTurnCount=0 after autonomous wakeup settled, got %d", svc.ActiveTurnCount())
	}

	hydAfter, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession after wakeup: %v", err)
	}
	var foundWakeupTurn *agentproto.HydrateTurn
	for i := range hydAfter.Turns {
		if hydAfter.Turns[i].TurnID == wakeupTurnID {
			foundWakeupTurn = &hydAfter.Turns[i]
			break
		}
	}
	if foundWakeupTurn == nil || len(foundWakeupTurn.Items) != 1 || foundWakeupTurn.Items[0].Kind != "assistant" || foundWakeupTurn.Items[0].Text != "The gateway test is done." {
		t.Fatalf("expected persisted wakeup turn with assistant item only, got %+v", hydAfter.Turns)
	}

	// 5. InterruptTurn while only BackgroundWakeupPending is true must forward to provider and settle to idle.
	provider.mu.Lock()
	provider.wakeupPending = true
	provider.mu.Unlock()
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:                    "background_tasks_changed",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: true,
	})
	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn during wakeupPending: %v", err)
	}
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].Status != "idle" || idx.Sessions[0].HasActiveWork() {
		t.Fatalf("expected idle session after InterruptTurn cleared wakeupPending, got %+v", idx.Sessions)
	}
}

func TestDeferredUnreadMarksSessionUnreadWhenBackgroundWorkFinishesNaturally(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("GW2", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Guild Wars 2",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := &spyWakeupProviderSession{svc: svc, sessionID: sess.ID, bgCount: 1}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{
		ps:         provider,
		driverName: agentproto.DriverClaude,
	}
	svc.providers.providerMu.Unlock()

	// 1. Foreground turn finishes while background task is still running -> stays running and not unread yet.
	svc.resolveTurnStartedAt(sess.ID, false, time.Now().Add(-time.Minute).UnixMilli())
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:   "turn_completed",
		TurnID: "claude-turn-bg-1",
		Status: "completed",
	})
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || idx.Sessions[0].HasUnread {
		t.Fatalf("expected running non-unread session while bg task runs, got %+v", idx.Sessions)
	}

	// 2. Background task finishes and arms wakeup grace -> still running, still not unread yet.
	provider.mu.Lock()
	provider.bgCount = 0
	provider.wakeupPending = true
	provider.mu.Unlock()
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:                    "background_tasks_changed",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: true,
	})
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || idx.Sessions[0].HasUnread {
		t.Fatalf("expected running non-unread session during wakeupPending, got %+v", idx.Sessions)
	}

	// 3. Wakeup grace expires without a follow-up turn -> transitions to idle and flushes deferred unread.
	provider.mu.Lock()
	provider.wakeupPending = false
	provider.mu.Unlock()
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:                    "background_tasks_changed",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: false,
	})
	idx := svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "idle" || idx.Sessions[0].HasActiveWork() || !idx.Sessions[0].HasUnread || idx.Sessions[0].LastUnreadKey != "turn:claude-turn-bg-1" {
		t.Fatalf("expected idle unread session with LastUnreadKey=turn:claude-turn-bg-1 after bg work finished, got %+v", idx.Sessions)
	}

	// 4. Mark read, start another turn ending with a background task, then user clicks Stop -> must NOT mark unread.
	if _, _, err := svc.MarkSessionRead(sess.ID); err != nil {
		t.Fatalf("MarkSessionRead: %v", err)
	}
	provider.mu.Lock()
	provider.bgCount = 1
	provider.mu.Unlock()
	svc.resolveTurnStartedAt(sess.ID, false, time.Now().UnixMilli())
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:   "turn_completed",
		TurnID: "claude-turn-bg-2",
		Status: "completed",
	})
	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	idx = svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].Status != "idle" || idx.Sessions[0].HasActiveWork() || idx.Sessions[0].HasUnread {
		t.Fatalf("expected idle non-unread session after user interrupted background work, got %+v", idx.Sessions)
	}
}

func TestStartTurnConsumesRestartInterruptionMarker(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	st, err := NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("RestartRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSession(proj.ID, "Restarted Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.Status = "interrupted"
		s.InterruptedByRestart = true
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	svc.consumeRestartInterruption(sess.ID)
	got, _, ok := svc.store.FindSession(sess.ID)
	if !ok || got.InterruptedByRestart {
		t.Fatalf("restart marker should be consumed before the next turn, got %+v ok=%v", got, ok)
	}
}

func TestRecoveryDoesNotMarkManualStopOrErrorAsRestart(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	st, err := NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("ExistingEndStates", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	stopped, _, err := st.CreateSession(proj.ID, "Stopped", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	failed, _, err := st.CreateSession(proj.ID, "Failed", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	waiting, _, err := st.CreateSession(proj.ID, "Waiting", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(stopped.ID, func(s *agentproto.Session) { s.Status = "interrupted" }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(failed.ID, func(s *agentproto.Session) {
		s.Status = "error"
		s.LastError = "ordinary failure"
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(waiting.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.AwaitingInput = true
	}); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	snap := svc.Index()
	for _, sess := range snap.Sessions {
		if sess.ID == waiting.ID {
			if sess.Status != "interrupted" || sess.InterruptedByRestart || sess.AwaitingInput {
				t.Fatalf("waiting session should recover as manually resumable, got %+v", sess)
			}
			continue
		}
		if sess.InterruptedByRestart {
			t.Fatalf("manual stop/error session %s must not be marked as restart-interrupted", sess.ID)
		}
	}
}

func TestAwaitingInputPersistsAcrossPendingRequestLifecycle(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(filepath.Join(tmp, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("WaitingRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSession(proj.ID, "Waiting Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store: st,
		reqs: pendingRequestStore{
			pendingReqs: make(map[string]*pendingRequestEntry),
		},
	}
	waitDone := make(chan error, 1)
	go func() {
		_, err := svc.waitPendingRequest(context.Background(), agentproto.PendingRequest{
			ID:        "req-waiting",
			SessionID: sess.ID,
			Kind:      agentproto.PendingRequestUserInput,
		}, "cancelled", func(agentproto.RequestDecision) (any, string, error) {
			return "ok", "answered", nil
		})
		waitDone <- err
	}()

	awaitSessionFlag := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			got, _, ok := st.FindSession(sess.ID)
			if ok && got.AwaitingInput == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		got, _, ok := st.FindSession(sess.ID)
		t.Fatalf("AwaitingInput = %v (ok=%v), want %v", got.AwaitingInput, ok, want)
	}
	awaitSessionFlag(true)
	if err := svc.RespondRequest(context.Background(), sess.ID, "req-waiting", agentproto.RequestDecision{}); err != nil {
		t.Fatal(err)
	}
	awaitSessionFlag(false)
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending request did not finish")
	}
}

func TestRespondRequestUserInputEmitsMaskedAnsweredInputBeforeUnblock(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []agentproto.SessionEvent
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("AnsweredRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Answered Secret Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}

	waitDone := make(chan any, 1)
	go func() {
		resp, waitErr := svc.waitPendingRequest(context.Background(), agentproto.PendingRequest{
			ID:        "req-secret-1",
			SessionID: sess.ID,
			TurnID:    "turn-secret-1",
			ItemID:    "item-ask-secret",
			Kind:      agentproto.PendingRequestUserInput,
			Questions: []agentproto.PendingQuestion{
				{ID: "q_env", Question: "Target?"},
				{ID: "q_tok", Question: "Token?", IsSecret: true},
			},
		}, "cancelled", func(dec agentproto.RequestDecision) (any, string, error) {
			return dec, "answered", nil
		})
		if waitErr != nil {
			waitDone <- waitErr
			return
		}
		waitDone <- resp
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		opened := len(events) > 0 && events[0].Type == "request_opened"
		mu.Unlock()
		if opened {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for request_opened")
		}
		time.Sleep(time.Millisecond)
	}

	const rawSecret = "sk-live-super-secret-value"
	if err := svc.RespondRequest(context.Background(), sess.ID, "req-secret-1", agentproto.RequestDecision{
		Action: "accept",
		Answers: map[string][]string{
			"q_env": {"staging"},
			"q_tok": {rawSecret},
		},
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatal(err)
	}
	got := <-waitDone
	dec, ok := got.(agentproto.RequestDecision)
	if !ok || dec.Answers["q_tok"][0] != rawSecret {
		t.Fatalf("expected provider response to keep unmasked secret, got %#v", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) < 3 || events[1].Type != "item_completed" || events[2].Type != "request_resolved" {
		t.Fatalf("expected [request_opened, item_completed, request_resolved], got %+v", events)
	}
	ansItem := events[1].Item
	if ansItem == nil || ansItem.Kind != agentproto.TurnItemKindAnsweredInput || ansItem.ID != agentproto.AnsweredInputTurnItemID("req-secret-1") || ansItem.AnsweredInput == nil {
		t.Fatalf("unexpected answered_input item: %+v", ansItem)
	}
	if gotTok := ansItem.AnsweredInput.Answers["q_tok"]; len(gotTok) != 1 || gotTok[0] != "••••••" {
		t.Fatalf("expected secret masked in emitted TurnItem, got %v", gotTok)
	}
	if gotEnv := ansItem.AnsweredInput.Answers["q_env"]; len(gotEnv) != 1 || gotEnv[0] != "staging" {
		t.Fatalf("expected staging answer in emitted TurnItem, got %v", gotEnv)
	}
}

func TestTrimHydrateResultToBudgetBinarySearchMatchesMinimumDrop(t *testing.T) {
	makeTurns := func(n int) []agentproto.HydrateTurn {
		turns := make([]agentproto.HydrateTurn, n)
		for i := range turns {
			turns[i] = agentproto.HydrateTurn{
				TurnID: fmt.Sprintf("turn-%02d", i),
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: fmt.Sprintf("u-%02d", i), Kind: "user", Text: strings.Repeat("x", 1024)},
					{ID: fmt.Sprintf("a-%02d", i), Kind: "assistant", Text: strings.Repeat("y", 2048)},
				},
			}
		}
		return turns
	}

	full := agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-budget", Title: "Budget Test", Status: "idle"},
		Turns:   makeTurns(20),
	}
	totalSz, ok := fullHydrateResultSize(&full)
	if !ok {
		t.Fatal("failed to marshal full HydrateResult")
	}

	for _, budgetFrac := range []int{25, 50, 75, 95} {
		budget := (totalSz * budgetFrac) / 100

		// Compute reference minimum drop linearly.
		ref := agentproto.HydrateResult{
			Session: full.Session,
			Turns:   makeTurns(20),
		}
		for len(ref.Turns) > 1 {
			if sz, _ := fullHydrateResultSize(&ref); sz <= budget {
				break
			}
			ref.Turns = ref.Turns[1:]
			ref.Truncated = true
		}

		got := agentproto.HydrateResult{
			Session: full.Session,
			Turns:   makeTurns(20),
		}
		trimHydrateResultToBudget(&got, budget)
		if got.Truncated != ref.Truncated || len(got.Turns) != len(ref.Turns) || got.Turns[0].TurnID != ref.Turns[0].TurnID {
			t.Fatalf("budget %d (%d%%): got turns=%d first=%s, want turns=%d first=%s",
				budget, budgetFrac, len(got.Turns), got.Turns[0].TurnID, len(ref.Turns), ref.Turns[0].TurnID)
		}
	}
}

type stubBgCountProviderSession struct {
	ProviderSession
	bgCount atomic.Int32
}

func (s *stubBgCountProviderSession) Close() error                    { return nil }
func (s *stubBgCountProviderSession) RunningBackgroundTaskCount() int { return int(s.bgCount.Load()) }
func (s *stubBgCountProviderSession) HasRunningBackgroundTasks() bool { return s.bgCount.Load() > 0 }
