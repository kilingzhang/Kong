//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestServerStopRefusesWhileDesktopShared(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	srv.remoteHost = env.mgr

	subj := env.localUI(env.mgr)
	res := mustStart(t, env.mgr, subj, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, subj)); err != nil {
		t.Fatal(err)
	}
	if apiErr := srv.stopBlockedLocked(false); apiErr == nil || apiErr.Code != kongproto.ErrCodeConflict {
		t.Fatalf("stop guard = %+v, want conflict", apiErr)
	}
	if apiErr := srv.stopBlockedLocked(true); apiErr != nil {
		t.Fatalf("forced stop guard = %+v", apiErr)
	}
}

func TestServerRunCleansSocketOnImmediateSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix signal test")
	}
	dir, err := os.MkdirTemp("/tmp", "kong-sig-*")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "s.sock")
	srv, err := NewServer(daemonctl.Config{
		StateDir:   dir,
		SocketPath: sockPath,
		Endpoint:   "unix://" + sockPath,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- srv.Run(context.Background())
	}()

	// Poll until /api/status first answers, mirroring awaitTrialHealthy, then
	// immediately deliver SIGTERM.
	deadline := time.Now().Add(5 * time.Second)
	for {
		pCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		st, pErr := daemonctl.ProbeStatus(pCtx, sockPath)
		cancel()
		if pErr == nil && st.Running {
			break
		}
		if time.Now().After(deadline) {
			srv.Shutdown()
			t.Fatalf("server did not answer /api/status in time (last err=%v)", pErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("srv.Run returned %v after SIGTERM, want nil", err)
		}
	case <-time.After(5 * time.Second):
		srv.Shutdown()
		t.Fatal("timed out waiting for srv.Run to exit on SIGTERM")
	}

	if _, err := os.Lstat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be removed on SIGTERM shutdown, lstat err = %v", sockPath, err)
	}
}

func TestServerRefusesCorruptPersistentState(t *testing.T) {
	t.Parallel()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := putRawConfigInDB(cfg.StateDir, nodeConfigKey, "{broken"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(cfg, nil); err == nil || !strings.Contains(err.Error(), "read node config") {
		t.Fatal("corrupt state ignored", err)
	}
	if _, err := os.Stat(cfg.SocketPath); !os.IsNotExist(err) {
		t.Fatal("listener created despite load failure", err)
	}
	if _, err := os.Stat(cfg.RuntimePath()); !os.IsNotExist(err) {
		t.Fatal("running status published despite load failure", err)
	}
}
