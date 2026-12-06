//go:build unix && !ios && !android

package kongd

import (
	"context"
	"errors"
	"io"
	"kong/internal/daemonctl"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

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
