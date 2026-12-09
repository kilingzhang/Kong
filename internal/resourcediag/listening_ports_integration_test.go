//go:build !ios && !android

package resourcediag

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const probeListenerHelperEnv = "KONG_RESOURCEDIAG_LISTENER_HELPER"

// TestProbeListeningDescendantPIDsFindsRealListener exercises the complete
// safety probe against a real TCP listener owned by a child process. Unit
// tests cover the matcher in isolation; this test proves the process table and
// listener discovery still agree on the host.
func TestProbeListeningDescendantPIDsFindsRealListener(t *testing.T) {
	if os.Getenv(probeListenerHelperEnv) == "1" {
		runProbeListenerHelper()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProbeListeningDescendantPIDsFindsRealListener$")
	cmd.Env = append(os.Environ(), probeListenerHelperEnv+"=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start listener helper: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	port := waitForListenerPort(t, stdout)
	pids, known := ProbeListeningDescendantPIDs(ctx, os.Getpid(), 1)
	if !known {
		t.Fatal("probe reported unknown after listener started")
	}
	if !containsPID(pids, cmd.Process.Pid) {
		t.Fatalf("listener pid %d (port %d) missing from probe result %v", cmd.Process.Pid, port, pids)
	}
}

func waitForListenerPort(t *testing.T, stdout io.Reader) int {
	t.Helper()
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "LISTENING ") {
			continue
		}
		var port int
		if _, err := fmt.Sscanf(line, "LISTENING %d", &port); err != nil || port <= 0 {
			t.Fatalf("malformed listener line %q: %v", line, err)
		}
		return port
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read listener helper output: %v", err)
	}
	t.Fatal("listener helper exited before reporting a port")
	return 0
}

func containsPID(pids []int, want int) bool {
	for _, pid := range pids {
		if pid == want {
			return true
		}
	}
	return false
}

func runProbeListenerHelper() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Printf("LISTEN_ERROR %v\n", err)
		os.Exit(2)
	}
	defer ln.Close()
	fmt.Printf("LISTENING %d\n", ln.Addr().(*net.TCPAddr).Port)
	time.Sleep(30 * time.Second)
}
