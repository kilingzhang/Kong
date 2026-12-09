//go:build !windows && !ios && !android

package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestSpawnAntigravityStdioProcessKillsChildProcessGroup(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh is unavailable")
	}

	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := `sleep 30 & child=$!; printf '%s\n' "$child" > "$1"; wait "$child"`
	pipes, err := spawnAntigravityStdioProcess(agentproto.AntigravitySpawnSpec{
		ExecutablePath: "/bin/sh",
		Args:           []string{"-c", script, "sh", pidPath},
	})
	if err != nil {
		t.Fatalf("spawnAntigravityStdioProcess: %v", err)
	}
	defer func() {
		_ = pipes.Kill()
		_ = pipes.Wait()
	}()

	childPID := readPIDFile(t, pidPath)
	if !unixProcessAlive(childPID) {
		t.Fatalf("child process %d is not running before Kill", childPID)
	}

	if err := pipes.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- pipes.Wait() }()
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the root process to exit")
	}

	deadline := time.Now().Add(5 * time.Second)
	for unixProcessAlive(childPID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if unixProcessAlive(childPID) {
		t.Fatalf("child process %d survived process-group Kill", childPID)
	}
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if parseErr == nil && pid > 1 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for child PID file %s", path)
	return 0
}

func unixProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
