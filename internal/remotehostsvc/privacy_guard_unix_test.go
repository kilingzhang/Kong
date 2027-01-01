//go:build unix && !ios && !android

package remotehostsvc

import (
	"encoding/json"
	"errors"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPrivacyGuardSIGKILLParentPipeEOFRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGKILL test targets POSIX SIGKILL pipe EOF latency")
	}
	stateDir := t.TempDir()
	markerPath := filepath.Join(t.TempDir(), "restored.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	parent := exec.Command(exe, "-test.run=^TestPrivacyGuardHelperProcess$")
	parent.Env = append(os.Environ(),
		envTestGuardHelperRole+"=parent",
		envTestGuardStateDir+"="+stateDir,
		envTestGuardMarkerFile+"="+markerPath,
	)
	parent.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if parent.Process != nil {
			_ = parent.Process.Kill()
		}
		_ = parent.Wait()
	}()

	armedCh := make(chan int, 1)
	go func() {
		buf := make([]byte, 128)
		n, _ := stdout.Read(buf)
		line := strings.TrimSpace(string(buf[:n]))
		if rest, ok := strings.CutPrefix(line, "ARMED "); ok {
			if pid, convErr := strconv.Atoi(strings.Fields(rest)[0]); convErr == nil {
				armedCh <- pid
				return
			}
		}
		armedCh <- 0
	}()

	var guardPID int
	select {
	case guardPID = <-armedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mock parent to arm guard")
	}
	if guardPID <= 0 {
		t.Fatal("mock parent failed to arm privacy guard")
	}

	recPath := filepath.Join(stateDir, privacyRecoveryFilename)
	if _, err := os.Stat(recPath); err != nil {
		t.Fatalf("expected recovery file before SIGKILL: %v", err)
	}

	started := time.Now()
	// Like launchd, which kills the whole group of a server that died.
	if err := syscall.Kill(-parent.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL mock parent: %v", err)
	}
	_ = parent.Wait()

	deadline := time.Now().Add(1 * time.Second)
	var recovered bool
	for time.Now().Before(deadline) {
		_, markerErr := os.Stat(markerPath)
		_, recErr := os.Stat(recPath)
		if markerErr == nil && errors.Is(recErr, os.ErrNotExist) {
			recovered = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	elapsed := time.Since(started)
	if !recovered {
		t.Fatalf("guard did not restore + delete recovery record within 1s after SIGKILL (elapsed=%v)", elapsed)
	}
	if elapsed >= 1*time.Second {
		t.Fatalf("SIGKILL pipe-EOF recovery took %v, want < 1s", elapsed)
	}

	payload, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	var got kongd.PrivacyRecoveryRecord
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != kongproto.RemoteHostPrivacyScreenOff || !got.HostMuted {
		t.Fatalf("unexpected recovered record: %+v", got)
	}
}
