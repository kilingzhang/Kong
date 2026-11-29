//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

func TestAgentBinIdleRecycleVsActiveRestartFlag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	binDirA := t.TempDir()
	binDirB := t.TempDir()
	binA := filepath.Join(binDirA, "codex-a")
	binB := filepath.Join(binDirB, "codex-b")
	if err := os.WriteFile(binA, []byte(agentsvc.TestMakeMockCodexScript("0.169.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binB, []byte(agentsvc.TestMakeMockCodexScript("0.170.0", "")), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return &codexMockTransport{}, binA, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	defer svc.Close()

	// Start mock daemon process cleanly without spawning a real subprocess.
	if err := drv.EnsureProcessReady(context.Background()); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ConfigureManagedProviderBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: binA,
	}); err != nil {
		t.Fatal(err)
	}

	// Active turn blocks immediate process close and sets RestartRequired=true.
	svc.TestSetActiveTurn("sess-active", "turn-active")
	stActive, err := svc.ConfigureManagedProviderBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: binB,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stActive.DaemonRunning || !stActive.RestartRequired {
		t.Fatalf("expected running daemon to stay alive with RestartRequired=true during active turn, got %+v", stActive)
	}

	// Clearing active turn and re-syncing cleanly recycles idle proc.
	svc.TestClearActiveTurn("sess-active")
	if _, _, err := svc.TestResolveAndSyncDaemon(context.Background()); err != nil {
		t.Fatal(err)
	}
	stIdle := svc.ManagedProviderBinaryStatus(context.Background())
	if stIdle.DaemonRunning || stIdle.RestartRequired {
		t.Fatalf("expected idle daemon to recycle cleanly, got %+v", stIdle)
	}
}

func TestAgentSamePathUpgradeAndAutoDeferredRecycleOnTurnEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}

	prefixDir := t.TempDir()
	binDir := filepath.Join(prefixDir, "bin")
	pkgBinDir := filepath.Join(prefixDir, "lib", "node_modules", "@openai", "codex", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkgBinDir, 0755); err != nil {
		t.Fatal(err)
	}

	realCodex := filepath.Join(pkgBinDir, "codex")
	linkCodex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(realCodex, []byte(agentsvc.TestMakeMockCodexScript("0.169.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realCodex, linkCodex); err != nil {
		t.Fatal(err)
	}

	nextVersionFile := filepath.Join(prefixDir, "next_version.txt")
	if err := os.WriteFile(nextVersionFile, []byte("0.170.0"), 0644); err != nil {
		t.Fatal(err)
	}

	// Mock npm overwrites realCodex in place at the exact same path using shell builtins only.
	npmScript := fmt.Sprintf(`#!/bin/sh
read -r ver < %q
printf '%%s\n' '#!/bin/sh' \
  'if [ "$1" = "--version" ]; then' \
  "  echo \"codex-cli $ver\"" \
  '  exit 0' \
  'fi' \
  'if [ "$1" = "app-server" ] && [ "$2" = "--help" ]; then' \
  '  echo "codex app-server"' \
  '  exit 0' \
  'fi' \
  'exit 0' > %q
`, nextVersionFile, realCodex)
	npmBin := filepath.Join(binDir, "npm")
	if err := os.WriteFile(npmBin, []byte(npmScript), 0755); err != nil {
		t.Fatal(err)
	}

	target := agentsvc.TestAgentHostTarget()
	if target == "" {
		t.Skip("unsupported host target")
	}

	var feedMu sync.Mutex
	feedLatest := "0.170.0"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feedMu.Lock()
		ver := feedLatest
		feedMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": ver,
			"assets": map[string]any{
				target: map[string]any{
					"version":       ver,
					"target":        target,
					"url":           srv.URL + "/pkg.tar.gz",
					"sha256":        strings.Repeat("a", 64),
					"archive_bytes": 1024,
				},
			},
		})
	}))
	defer srv.Close()

	var evMu sync.Mutex
	var events []agentproto.ProviderBinaryState
	var curBinMu sync.Mutex
	curBin := linkCodex

	t.Setenv("PATH", binDir)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       t.TempDir(),
		ReleaseFeedURL: srv.URL,
		PurePATHOnly:   true,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			curBinMu.Lock()
			bin := curBin
			curBinMu.Unlock()
			return &codexMockTransport{}, bin, nil
		},
		OnBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			evMu.Lock()
			events = append(events, st)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	defer svc.Close()

	seedRunningDaemon := func(binPath string) {
		_, _ = drv.RecycleIdleProcess("")
		curBinMu.Lock()
		curBin = binPath
		curBinMu.Unlock()
		if err := drv.EnsureProcessReady(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Same-path npm upgrade while idle MUST recycle the running daemon automatically.
	seedRunningDaemon(linkCodex)
	chk1, err := svc.CheckManagedProviderBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckManagedProviderBinaryUpdates(0.170.0): %v", err)
	}
	if chk1.Source != agentproto.BinarySourceNpm || !chk1.UpdateAvailable || !chk1.CanUpdate {
		t.Fatalf("expected npm update available, got %+v", chk1)
	}
	if _, err := svc.StartManagedProviderBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartManagedProviderBinaryUpdate(idle): %v", err)
	}
	idleUpgraded := agentsvc.TestWaitBinaryState(t, svc, 5*time.Second, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "0.170.0"
	})
	if idleUpgraded.DaemonRunning || idleUpgraded.RestartRequired {
		t.Fatalf("expected same-path idle upgrade to recycle daemon immediately, got %+v", idleUpgraded)
	}

	// 2. Same-path npm upgrade during an active turn defers with RestartRequired=true,
	//    and finishing the active turn via clearActiveTurn automatically recycles the daemon.
	if err := os.WriteFile(nextVersionFile, []byte("0.171.0"), 0644); err != nil {
		t.Fatal(err)
	}
	feedMu.Lock()
	feedLatest = "0.171.0"
	feedMu.Unlock()

	seedRunningDaemon(linkCodex)
	svc.TestSetActiveTurn("sess-busy", "turn-busy")

	if _, err := svc.CheckManagedProviderBinaryUpdates(context.Background()); err != nil {
		t.Fatalf("CheckManagedProviderBinaryUpdates(0.171.0): %v", err)
	}
	if _, err := svc.StartManagedProviderBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartManagedProviderBinaryUpdate(active): %v", err)
	}
	deferredSt := agentsvc.TestWaitBinaryState(t, svc, 5*time.Second, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "0.171.0"
	})
	if !deferredSt.DaemonRunning || !deferredSt.RestartRequired {
		t.Fatalf("expected active turn to keep daemon running with RestartRequired=true after same-path upgrade, got %+v", deferredSt)
	}

	// Ending the active turn without calling resolveAndSyncDaemon must auto-recycle and broadcast!
	svc.TestClearActiveTurn("sess-busy")
	settledAfterClear := agentsvc.TestWaitBinaryState(t, svc, 5*time.Second, func(st agentproto.ProviderBinaryState) bool {
		return !st.DaemonRunning && !st.RestartRequired
	})
	if settledAfterClear.InstalledVersion != "0.171.0" {
		t.Fatalf("unexpected version after deferred recycle: %+v", settledAfterClear)
	}
	var lastBroadcast agentproto.ProviderBinaryState
	evDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(evDeadline) {
		evMu.Lock()
		if len(events) > 0 {
			lastBroadcast = events[len(events)-1]
		}
		evMu.Unlock()
		if !lastBroadcast.DaemonRunning && !lastBroadcast.RestartRequired {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastBroadcast.DaemonRunning || lastBroadcast.RestartRequired {
		t.Fatalf("expected OnBinaryStateChanged broadcast with DaemonRunning=false & RestartRequired=false, got %+v", lastBroadcast)
	}

	// 3. Turn completion via completeTurnRuntime + runPostTurnWithDeferredRecycle also recycles automatically.
	altDir := t.TempDir()
	altBin := filepath.Join(altDir, "codex-custom")
	if err := os.WriteFile(altBin, []byte(agentsvc.TestMakeMockCodexScript("0.172.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	seedRunningDaemon(linkCodex)
	svc.TestSetActiveTurn("sess-turn", "turn-99")

	// Switching custom path -> RestartRequired=true; switching back without in-place upgrade -> RestartRequired=false.
	swSt, err := svc.ConfigureManagedProviderBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: altBin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !swSt.DaemonRunning || !swSt.RestartRequired {
		t.Fatalf("expected RestartRequired=true after path switch during active turn, got %+v", swSt)
	}
	revertSt, err := svc.ConfigureManagedProviderBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode: agentproto.BinaryModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !revertSt.DaemonRunning || revertSt.RestartRequired {
		t.Fatalf("expected RestartRequired=false when switching back to running binary path, got %+v", revertSt)
	}

	// Switch again to altBin during active turn, then complete turn via runPostTurnWithDeferredRecycle.
	if _, err := svc.ConfigureManagedProviderBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: altBin,
	}); err != nil {
		t.Fatal(err)
	}
	_ = svc.TestCompleteTurnRuntime("sess-turn", "turn-99")
	_ = svc.TestMaybeRecycleDeferredDaemon()

	settledAfterTurn := agentsvc.TestWaitBinaryState(t, svc, 5*time.Second, func(st agentproto.ProviderBinaryState) bool {
		return !st.DaemonRunning && !st.RestartRequired
	})
	if settledAfterTurn.InstalledVersion != "0.172.0" {
		t.Fatalf("unexpected state after turn completion auto-recycle: %+v", settledAfterTurn)
	}
}
