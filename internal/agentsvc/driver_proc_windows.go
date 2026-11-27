//go:build windows

package agentsvc

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const (
	winCreateNewProcessGroup = 0x00000200
	winCreateNoWindow        = 0x08000000
)

// SetProcessGroup places a child process in a hidden new Windows process group.
func SetProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNewProcessGroup | winCreateNoWindow,
	}
}

// KillProcessGroup terminates the Windows process tree rooted at pid.
func KillProcessGroup(pid int, _ time.Duration) error {
	if pid <= 1 {
		return nil
	}
	tk := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winCreateNoWindow}
	_ = tk.Run()
	if proc, err := os.FindProcess(pid); err == nil && proc != nil {
		_ = proc.Kill()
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
