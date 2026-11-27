//go:build !windows && !ios && !android

package agentsvc

import (
	"bufio"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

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
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.Sleep(grace)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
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
