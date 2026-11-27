//go:build windows

package claude

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"kong/internal/agentsvc"
)

const (
	createNoWindow                        = 0x08000000
	processQueryLimitedInformation        = 0x1000
	windowsStatusStillActive       uint32 = 259
)

func setProcessGroup(cmd *exec.Cmd) {
	agentsvc.SetProcessGroup(cmd)
}

// KillProcessGroupTree terminates the child process and all of its descendants on Windows.
func KillProcessGroupTree(pgid int) {
	if pgid <= 1 {
		return
	}
	tk := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pgid))
	tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = tk.Run()
	if proc, err := os.FindProcess(pgid); err == nil && proc != nil {
		_ = proc.Kill()
	}
}

//archlint:keep platform-specific helper invoked by package tests
func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == windowsStatusStillActive
}

type noopDescendantTracker struct{}

var sharedDescendantTracker = &noopDescendantTracker{}

func (*noopDescendantTracker) MarkWorking(int)   {}
func (*noopDescendantTracker) MarkSettled(int)   {}
func (*noopDescendantTracker) CleanupOnExit(int) {}
