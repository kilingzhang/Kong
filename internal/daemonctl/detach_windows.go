//go:build windows

package daemonctl

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const (
	createNewProcessGroup                 = 0x00000200
	detachedProcess                       = 0x00000008
	createNoWindow                        = 0x08000000
	LockfileFailImmediately               = 0x00000001
	LockfileExclusiveLock                 = 0x00000002
	processQueryLimitedInformation        = 0x1000
	windowsStatusStillActive       uint32 = 259
	errLockViolation                      = syscall.Errno(33)
	errIOIncomplete                       = syscall.Errno(996)
)

var (
	modKernel32      = syscall.NewLazyDLL("kernel32.dll")
	ProcLockFileEx   = modKernel32.NewProc("LockFileEx")
	ProcUnlockFileEx = modKernel32.NewProc("UnlockFileEx")
)

type fileLock struct {
	f *os.File
}

// acquireFileLock waits for an exclusive Windows file lock via LockFileEx
// without blocking indefinitely.
func acquireFileLock(ctx context.Context, path string) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return nil, err
	}
	for {
		var ol syscall.Overlapped
		r1, _, e1 := ProcLockFileEx.Call(
			f.Fd(),
			uintptr(LockfileExclusiveLock|LockfileFailImmediately),
			0,
			1,
			0,
			uintptr(unsafe.Pointer(&ol)),
		)
		if r1 != 0 {
			return &fileLock{f: f}, nil
		}
		if e1 != errLockViolation && e1 != errIOIncomplete {
			_ = f.Close()
			return nil, e1
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("acquire start lock: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *fileLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	var ol syscall.Overlapped
	_, _, _ = ProcUnlockFileEx.Call(
		l.f.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	err := l.f.Close()
	l.f = nil
	return err
}

// createFIFO is a no-op on Windows; Start detects server readiness via its
// 40ms ProbeStatus polling loop.
func createFIFO(string) error {
	return nil
}

func configureDetachedCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | detachedProcess | createNoWindow,
	}
}

func ProcessAlive(pid int) bool {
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

func terminateProcess(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil && p != nil {
		_ = p.Kill()
	}
}

//archlint:keep platform-specific helper invoked by package tests
func SetExtProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | createNoWindow,
	}
}

func SignalExtProcessGroup(pid int) {
	KillExtProcessGroup(pid)
}

func KillExtProcessGroup(pid int) {
	if pid <= 1 {
		return
	}
	tk := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = tk.Run()
	terminateProcess(pid)
}

func CheckSafeUnixSocketDir(string) bool {
	return true
}
