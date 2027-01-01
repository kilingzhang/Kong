//go:build unix && !ios && !android

package kongd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestRunRemoteExecTimeoutKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile)}
		in.TimeoutMs = 1000
	})
	started := time.Now()
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv(), nil)
	if err != nil {
		t.Fatalf("a timed-out run must not be an error: %v", err)
	}
	if !out.TimedOut || time.Since(started) > 10*time.Second {
		t.Fatalf("expected a prompt timeout, got %+v after %s", out, time.Since(started))
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child did not write its background pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid background pid %q", string(data))
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("background child %d survived the timeout", pid)
	}
}
