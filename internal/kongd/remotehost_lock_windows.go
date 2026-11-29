//go:build windows

package kongd

import (
	"kong/internal/daemonctl"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// osFileLock is the cross-endpoint graphical-session control mutex. Windows
// releases the LockFileEx lock automatically if the process exits.
type osFileLock struct {
	file *os.File
}

// EnvRemoteHostLockDir overrides where the graphical-session control lock lives.
const EnvRemoteHostLockDir = "KONG_REMOTEHOST_LOCK_DIR"

func remoteHostControlLockDir() string {
	if dir := strings.TrimSpace(os.Getenv(EnvRemoteHostLockDir)); dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "kong-remotehost")
}

func acquireRemoteHostControlLock(_ time.Time) (*osFileLock, error) {
	dir := remoteHostControlLockDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "control.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	var ol syscall.Overlapped
	r1, _, e1 := daemonctl.ProcLockFileEx.Call(
		f.Fd(),
		uintptr(daemonctl.LockfileExclusiveLock|daemonctl.LockfileFailImmediately),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		_ = f.Close()
		return nil, e1
	}
	return &osFileLock{file: f}, nil
}

// Release drops the lock. It is safe to call more than once.
func (l *osFileLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	var ol syscall.Overlapped
	_, _, _ = daemonctl.ProcUnlockFileEx.Call(
		l.file.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	_ = l.file.Close()
	l.file = nil
}
