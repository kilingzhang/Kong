//go:build !ios && !android

package daemonctl

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsKongServerCommandLine(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	endpoint := "unix://" + filepath.Join(stateDir, "server.sock")
	cfg := Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "server.sock"),
		Endpoint:   endpoint,
	}

	winCfg := Config{
		StateDir:   `C:\Users\dev\AppData\Roaming\Kong`,
		SocketPath: `C:\Users\dev\AppData\Roaming\Kong\server.sock`,
		Endpoint:   `unix://C:/Users/dev/AppData/Roaming/Kong/server.sock`,
	}

	cases := []struct {
		name    string
		cmdline string
		cfg     Config
		want    bool
	}{
		{
			name:    "unix matching kong server",
			cmdline: `/Applications/Kong.app/Contents/Helpers/kong server run --listen "` + endpoint + `" --state-dir "` + stateDir + `" --ui`,
			cfg:     cfg,
			want:    true,
		},
		{
			name:    "windows matching kong server",
			cmdline: `C:\Users\dev\AppData\Roaming\Kong\KongServer\Versions\abc\kong.exe server run --listen unix://C:/Users/dev/AppData/Roaming/Kong/server.sock --state-dir C:\Users\dev\AppData\Roaming\Kong --ui`,
			cfg:     winCfg,
			want:    true,
		},
		{
			name:    "mismatched state dir rejected",
			cmdline: `/Applications/Kong.app/Contents/Helpers/kong server run --listen "` + endpoint + `" --state-dir /tmp/other-state`,
			cfg:     cfg,
			want:    false,
		},
		{
			name:    "mismatched listen endpoint rejected",
			cmdline: `/Applications/Kong.app/Contents/Helpers/kong server run --listen unix:///tmp/other.sock --state-dir "` + stateDir + `"`,
			cfg:     cfg,
			want:    false,
		},
		{
			name:    "desktop GUI binary without server run rejected",
			cmdline: `"D:\Program Files\Kong\Kong.exe"`,
			cfg:     winCfg,
			want:    false,
		},
		{
			name:    "unrelated recycled OS PID rejected",
			cmdline: `/usr/bin/sleep 60`,
			cfg:     cfg,
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isKongServerCommandLine(tc.cmdline, tc.cfg); got != tc.want {
				t.Fatalf("isKongServerCommandLine(%q) = %v, want %v", tc.cmdline, got, tc.want)
			}
		})
	}
}

func writeTestRuntimeAndDeadSocket(t *testing.T, resolved Config, pid int) {
	t.Helper()
	if err := os.MkdirAll(resolved.ServerDir(), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(kongproto.RuntimeRecord{
		Endpoint:   resolved.Endpoint,
		PID:        pid,
		InstanceID: "test-inst",
		StartedAt:  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resolved.RuntimePath(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", resolved.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	// Recreate an unaccepted/dead socket file via listen+unlink vs stalled accept:
	// create a placeholder file if Close removed it so SocketPath exists for tests.
	if _, statErr := os.Lstat(resolved.SocketPath); os.IsNotExist(statErr) {
		if err := os.WriteFile(resolved.SocketPath, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func spawnTestSleeper(t *testing.T, ignoreTerm bool) int {
	t.Helper()
	var cmd *exec.Cmd
	if ignoreTerm {
		cmd = exec.Command("/bin/sh", "-c", "trap '' TERM; while true; do sleep 1; done")
	} else {
		cmd = exec.Command("/bin/sh", "-c", "sleep 30")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		if ProcessAlive(pid) {
			forceKillProcess(pid)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	return pid
}

func TestReconcileExistingDaemonEvictsHungServerEscalatingKill(t *testing.T) {
	origLookup := processCommandLineLookup
	origProbeTimeout := unresponsiveConfirmTimeout
	origGrace := evictGracefulWait
	origKillWait := evictKillWait
	t.Cleanup(func() {
		processCommandLineLookup = origLookup
		unresponsiveConfirmTimeout = origProbeTimeout
		evictGracefulWait = origGrace
		evictKillWait = origKillWait
	})
	unresponsiveConfirmTimeout = 80 * time.Millisecond
	evictGracefulWait = 120 * time.Millisecond
	evictKillWait = 2 * time.Second

	tmp := t.TempDir()
	resolved, err := ResolveConfig(Config{
		StateDir:   tmp,
		SocketPath: filepath.Join(tmp, "server.sock"),
		Endpoint:   "unix://" + filepath.Join(tmp, "server.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}

	pid := spawnTestSleeper(t, true)
	writeTestRuntimeAndDeadSocket(t, resolved, pid)

	processCommandLineLookup = func(gotPID int) (string, bool) {
		if gotPID != pid {
			return "", false
		}
		return "/tmp/helper/kong server run --listen " + resolved.Endpoint + " --state-dir " + resolved.StateDir, true
	}

	adopted, err := reconcileExistingDaemonBeforeStart(context.Background(), resolved, "")
	if err != nil {
		t.Fatalf("reconcileExistingDaemonBeforeStart error: %v", err)
	}
	if adopted != nil {
		t.Fatalf("expected nil adopted status, got %+v", adopted)
	}
	if ProcessAlive(pid) {
		t.Fatalf("expected hung server PID %d to be killed", pid)
	}
	if _, err := os.Lstat(resolved.RuntimePath()); !os.IsNotExist(err) {
		t.Fatalf("expected runtime.json to be removed, err=%v", err)
	}
	if _, err := os.Lstat(resolved.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket to be removed, err=%v", err)
	}
}

func TestReconcileExistingDaemonDoesNotKillUnrelatedOrForeignPID(t *testing.T) {
	origLookup := processCommandLineLookup
	origProbeTimeout := unresponsiveConfirmTimeout
	t.Cleanup(func() {
		processCommandLineLookup = origLookup
		unresponsiveConfirmTimeout = origProbeTimeout
	})
	unresponsiveConfirmTimeout = 80 * time.Millisecond

	for _, tc := range []struct {
		name    string
		cmdline string
	}{
		{name: "unrelated command", cmdline: "/usr/bin/tail -f /dev/null"},
		{name: "foreign state dir", cmdline: "/tmp/kong server run --state-dir /tmp/another-state-dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			resolved, err := ResolveConfig(Config{
				StateDir:   tmp,
				SocketPath: filepath.Join(tmp, "server.sock"),
				Endpoint:   "unix://" + filepath.Join(tmp, "server.sock"),
			})
			if err != nil {
				t.Fatal(err)
			}

			pid := spawnTestSleeper(t, false)
			writeTestRuntimeAndDeadSocket(t, resolved, pid)

			processCommandLineLookup = func(gotPID int) (string, bool) {
				if gotPID != pid {
					return "", false
				}
				return strings.ReplaceAll(tc.cmdline, "\n", ""), true
			}

			adopted, err := reconcileExistingDaemonBeforeStart(context.Background(), resolved, "")
			if err != nil {
				t.Fatalf("reconcileExistingDaemonBeforeStart error: %v", err)
			}
			if adopted != nil {
				t.Fatalf("expected nil adopted result")
			}
			if !ProcessAlive(pid) {
				t.Fatalf("non-matching PID %d must NOT have been killed", pid)
			}
		})
	}
}

func TestCleanupUnresponsiveServerForRun(t *testing.T) {
	origLookup := processCommandLineLookup
	origProbeTimeout := unresponsiveConfirmTimeout
	origGrace := evictGracefulWait
	origKillWait := evictKillWait
	t.Cleanup(func() {
		processCommandLineLookup = origLookup
		unresponsiveConfirmTimeout = origProbeTimeout
		evictGracefulWait = origGrace
		evictKillWait = origKillWait
	})
	unresponsiveConfirmTimeout = 80 * time.Millisecond
	evictGracefulWait = 80 * time.Millisecond
	evictKillWait = 2 * time.Second

	tmp := t.TempDir()
	cfg := Config{
		StateDir:   tmp,
		SocketPath: filepath.Join(tmp, "server.sock"),
		Endpoint:   "unix://" + filepath.Join(tmp, "server.sock"),
	}
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}

	pid := spawnTestSleeper(t, true)
	writeTestRuntimeAndDeadSocket(t, resolved, pid)
	processCommandLineLookup = func(gotPID int) (string, bool) {
		if gotPID != pid {
			return "", false
		}
		return "/tmp/bin/kong server run --listen " + resolved.Endpoint + " --state-dir " + resolved.StateDir, true
	}

	if err := CleanupUnresponsiveServerForRun(context.Background(), cfg); err != nil {
		t.Fatalf("CleanupUnresponsiveServerForRun error: %v", err)
	}
	if ProcessAlive(pid) {
		t.Fatalf("expected CleanupUnresponsiveServerForRun to terminate PID %d", pid)
	}
}

