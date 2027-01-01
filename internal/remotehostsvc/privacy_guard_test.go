//go:build !ios && !android

package remotehostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	envTestGuardHelperRole = "KONG_PRIVACY_GUARD_TEST_ROLE"
	envTestGuardMarkerFile = "KONG_PRIVACY_GUARD_TEST_MARKER"
	envTestGuardStateDir   = "KONG_PRIVACY_GUARD_TEST_STATE_DIR"
)

func TestPrivacyGuardHelperProcess(t *testing.T) {
	role := os.Getenv(envTestGuardHelperRole)
	switch role {
	case "guard":
		markerPath := os.Getenv(envTestGuardMarkerFile)
		code := RunPrivacyGuard(PrivacyGuardRunConfig{
			CheckEvery: 100 * time.Millisecond,
			Restore: func(_ context.Context, rec kongd.PrivacyRecoveryRecord) error {
				if markerPath == "" {
					return nil
				}
				payload, err := json.Marshal(rec)
				if err != nil {
					return err
				}
				return os.WriteFile(markerPath, payload, 0o600)
			},
		})
		os.Exit(code)
	case "parent":
		stateDir := os.Getenv(envTestGuardStateDir)
		markerPath := os.Getenv(envTestGuardMarkerFile)
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "parent resolve exe: %v\n", err)
			os.Exit(2)
		}
		mgr := NewPrivacyGuardManager(PrivacyGuardOptions{
			StateDir: stateDir,
			BuildCommand: func(_ int, _ string) *exec.Cmd {
				cmd := exec.Command(exe, "-test.run=^TestPrivacyGuardHelperProcess$")
				cmd.Env = append(os.Environ(),
					envTestGuardHelperRole+"=guard",
					envTestGuardMarkerFile+"="+markerPath,
				)
				return cmd
			},
		})
		pid, err := mgr.EnsureArmed(kongd.PrivacyRecoveryRecord{
			Mode:      kongproto.RemoteHostPrivacyScreenOff,
			HostMuted: true,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "parent arm failed: %v\n", err)
			os.Exit(3)
		}
		fmt.Printf("ARMED %d\n", pid)
		select {}
	default:
		return
	}
}

func TestPrivacyGuardEnsureArmedAndCleanDisarm(t *testing.T) {
	stateDir := t.TempDir()
	markerPath := filepath.Join(t.TempDir(), "restored.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewPrivacyGuardManager(PrivacyGuardOptions{
		StateDir: stateDir,
		BuildCommand: func(_ int, _ string) *exec.Cmd {
			cmd := exec.Command(exe, "-test.run=^TestPrivacyGuardHelperProcess$")
			cmd.Env = append(os.Environ(),
				envTestGuardHelperRole+"=guard",
				envTestGuardMarkerFile+"="+markerPath,
			)
			return cmd
		},
	})

	guardPID, err := mgr.EnsureArmed(kongd.PrivacyRecoveryRecord{
		Mode:      kongproto.RemoteHostPrivacyCurtain,
		HostMuted: true,
	})
	if err != nil {
		t.Fatalf("EnsureArmed failed: %v", err)
	}
	if guardPID <= 0 || mgr.GuardPID() != guardPID {
		t.Fatalf("unexpected guard pid=%d mgr.GuardPID=%d", guardPID, mgr.GuardPID())
	}

	recPath := filepath.Join(stateDir, privacyRecoveryFilename)
	info, err := os.Stat(recPath)
	if err != nil {
		t.Fatalf("stat recovery record: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("recovery record mode=%o, want 0600", perm)
	}
	raw, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	var got kongd.PrivacyRecoveryRecord
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != kongproto.RemoteHostPrivacyCurtain || !got.HostMuted {
		t.Fatalf("unexpected persisted record: %+v", got)
	}

	// Second EnsureArmed updates record atomically and reuses the running guard PID.
	pid2, err := mgr.EnsureArmed(kongd.PrivacyRecoveryRecord{
		Mode:      kongproto.RemoteHostPrivacyScreenOff,
		HostMuted: false,
	})
	if err != nil {
		t.Fatalf("second EnsureArmed failed: %v", err)
	}
	if pid2 != guardPID {
		t.Fatalf("expected guard reuse pid=%d, got %d", guardPID, pid2)
	}

	if err := mgr.Disarm(); err != nil {
		t.Fatalf("Disarm failed: %v", err)
	}
	if mgr.GuardPID() != 0 {
		t.Fatalf("expected GuardPID=0 after Disarm, got %d", mgr.GuardPID())
	}
	if _, err := os.Stat(recPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected recovery record deleted on Disarm, err=%v", err)
	}
	if _, err := os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean Disarm must not run restore, marker exists/err=%v", err)
	}
}

func TestPrivacyGuardRecoveryFirstFailureAborts(t *testing.T) {
	stateDir := t.TempDir()
	mgr := NewPrivacyGuardManager(PrivacyGuardOptions{
		StateDir:     stateDir,
		ReadyTimeout: 300 * time.Millisecond,
		BuildCommand: func(_ int, _ string) *exec.Cmd {
			return exec.Command(filepath.Join(stateDir, "nonexistent-guard-bin"))
		},
	})

	if _, err := mgr.EnsureArmed(kongd.PrivacyRecoveryRecord{Mode: kongproto.RemoteHostPrivacyCurtain}); err == nil {
		t.Fatal("expected EnsureArmed to fail when guard command fails to start")
	}
	recPath := filepath.Join(stateDir, privacyRecoveryFilename)
	if _, err := os.Stat(recPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected partial recovery record removed after arm failure, err=%v", err)
	}

	// Also fail cleanly if child starts and exits without emitting READY.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgrEarlyExit := NewPrivacyGuardManager(PrivacyGuardOptions{
		StateDir:     stateDir,
		ReadyTimeout: 500 * time.Millisecond,
		BuildCommand: func(_ int, _ string) *exec.Cmd {
			return exec.Command(exe, "-test.run=^TestPrivacyGuardHelperProcess$")
		},
	})
	if _, err := mgrEarlyExit.EnsureArmed(kongd.PrivacyRecoveryRecord{Mode: kongproto.RemoteHostPrivacyScreenOff}); err == nil {
		t.Fatal("expected EnsureArmed to fail when child exits before READY")
	}
	if _, err := os.Stat(recPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected partial recovery record removed after early exit, err=%v", err)
	}
}

type fakeRecoveryPrivacyBackend struct {
	mu    sync.Mutex
	modes []kongproto.RemoteHostPrivacyMode
	mutes []bool
}

func (f *fakeRecoveryPrivacyBackend) SetPrivacyMode(_ context.Context, mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, mode)
	return kongproto.RemoteHostPrivacyState{Mode: mode}, nil
}

func (f *fakeRecoveryPrivacyBackend) SetHostAudioMute(_ context.Context, muted bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mutes = append(f.mutes, muted)
	return nil
}

func TestPrivacyGuardRecoverStalePrivacyState(t *testing.T) {
	stateDir := t.TempDir()
	recPath := filepath.Join(stateDir, privacyRecoveryFilename)
	if err := WritePrivacyRecoveryAtomic(recPath, kongd.PrivacyRecoveryRecord{
		PID:       999999,
		StateDir:  stateDir,
		Mode:      kongproto.RemoteHostPrivacyScreenOff,
		HostMuted: true,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	fb := &fakeRecoveryPrivacyBackend{}
	if err := RecoverStalePrivacyState(context.Background(), stateDir, fb); err != nil {
		t.Fatalf("RecoverStalePrivacyState failed: %v", err)
	}
	if len(fb.modes) != 1 || fb.modes[0] != kongproto.RemoteHostPrivacyOff {
		t.Fatalf("expected privacy mode restore to off, got %v", fb.modes)
	}
	if len(fb.mutes) != 1 || fb.mutes[0] {
		t.Fatalf("expected host audio unmute restore, got %v", fb.mutes)
	}
	if _, err := os.Stat(recPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale recovery file deleted, err=%v", err)
	}
}

// lockingHost notes in which order it locked and lost its cover.
type lockingHost struct{ did []string }

func (h *lockingHost) SetPrivacyMode(_ context.Context, mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyState, error) {
	h.did = append(h.did, string(mode))
	return kongproto.RemoteHostPrivacyState{Mode: mode}, nil
}

func (h *lockingHost) SetHostAudioMute(context.Context, bool) error { return nil }

func (h *lockingHost) LockScreen(context.Context) error {
	h.did = append(h.did, "lock")
	return nil
}

// The curtain goes with a server that crashed, so the guard locks the computer.
// A server that starts finds the same record after a restart of the computer,
// when its user has just signed in.
func TestOnlyACrashLocksACoveredScreen(t *testing.T) {
	record := func(mode kongproto.RemoteHostPrivacyMode, foundLocked bool) string {
		path := filepath.Join(t.TempDir(), privacyRecoveryFilename)
		if err := WritePrivacyRecoveryAtomic(path, kongd.PrivacyRecoveryRecord{Mode: mode, HostMuted: !foundLocked, FoundLocked: foundLocked}); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, c := range map[string]struct {
		run  func(h *lockingHost) error
		want string
	}{
		"crash under a cover": {func(h *lockingHost) error {
			executeGuardRecovery(PrivacyGuardRunConfig{RecordPath: record(kongproto.RemoteHostPrivacyCurtain, false), Backend: h})
			return nil
		}, "[lock off]"},
		"crash after Kong opened it": {func(h *lockingHost) error {
			executeGuardRecovery(PrivacyGuardRunConfig{RecordPath: record(kongproto.RemoteHostPrivacyOff, true), Backend: h})
			return nil
		}, "[lock]"},
		"crash with only the sound off": {func(h *lockingHost) error {
			executeGuardRecovery(PrivacyGuardRunConfig{RecordPath: record(kongproto.RemoteHostPrivacyOff, false), Backend: h})
			return nil
		}, "[]"},
		"next start": {func(h *lockingHost) error {
			return RecoverStalePrivacyState(t.Context(), filepath.Dir(record(kongproto.RemoteHostPrivacyCurtain, false)), h)
		}, "[off]"},
	} {
		var h lockingHost
		if err := c.run(&h); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(h.did); got != c.want {
			t.Errorf("%s: did %s, want %s", name, got, c.want)
		}
	}
}
