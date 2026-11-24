//go:build (darwin || linux || freebsd) && !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// osFileLock is the cross-endpoint graphical-session control mutex. The kernel
// releases it when the process exits, so a crashed endpoint cannot wedge the
// desktop.
type osFileLock struct {
	file *os.File
}

// EnvRemoteHostLockDir overrides where the graphical-session control lock lives.
// Tests set it so their isolated StateDirs never fight the user's desktop.
const EnvRemoteHostLockDir = "KONG_REMOTEHOST_LOCK_DIR"

// remoteHostControlLockDir is shared by every Kong endpoint in one graphical
// session. Two servers with different StateDirs still control the same physical
// desktop, so the lock must not be scoped to a StateDir.
func remoteHostControlLockDir() string {
	if dir := strings.TrimSpace(os.Getenv(EnvRemoteHostLockDir)); dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "kong-remotehost-"+itoaSmall(os.Getuid()))
}

func acquireRemoteHostControlLock(now time.Time) (*osFileLock, error) {
	dir := remoteHostControlLockDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "control-"+itoaSmall(int(os.Getuid()))+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &osFileLock{file: f}, nil
}

// Release drops the lock. It is safe to call more than once.
func (l *osFileLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}
