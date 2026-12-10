//go:build !windows && !ios && !android

package agentsvc

import (
	"bufio"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

const descendantTrackerSupported = true

// DefaultKillProcess signals pid directly using syscall.Kill on Unix.
func DefaultKillProcess(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

func killProcessGroupWithFn(pid int, sig syscall.Signal, killFn func(int, syscall.Signal) error) {
	if pid > 1 && killFn != nil {
		_ = killFn(-pid, sig)
	}
}

func killEscapedDescendant(rootPID, pid, pgid int) {
	// Only signal -pgid when the child leads its own group; otherwise signal pid directly.
	if pgid == pid && pgid != rootPID && pgid > 1 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return
	}
	if pid > 1 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// SetProcessGroup places a child process in its own Unix process group so teardown reaps the tree.
func SetProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// KillProcessGroup terminates the Unix process group -pid with SIGTERM followed by SIGKILL after grace.
func KillProcessGroup(pid int, grace time.Duration) error {
	if pid <= 1 {
		return nil
	}
	if grace > 0 {
		if err := syscall.Kill(-pid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
			return nil
		}
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
				return nil
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return nil
}

// ReadBoundedLine reads one newline-delimited frame from r while enforcing maxBytes.
func ReadBoundedLine(r *bufio.Reader, maxBytes int, label string) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, fmt.Errorf("%s exceeded %d byte line limit", label, maxBytes)
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}
