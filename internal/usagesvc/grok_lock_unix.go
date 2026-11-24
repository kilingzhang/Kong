//go:build unix

package usagesvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type grokAuthLock struct {
	f *os.File
}

// acquireGrokAuthLock acquires an advisory exclusive flock on <dir>/auth.json.lock
// matching Grok CLI's cross-process OIDC refresh lockfile protocol.
func acquireGrokAuthLock(ctx context.Context, authPath string, now time.Time, timeout time.Duration) (*grokAuthLock, error) {
	lockPath := filepath.Join(filepath.Dir(authPath), "auth.json.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			// Write "<pid>:<unix_sec>" metadata matching Grok CLI's lockfile format.
			meta := fmt.Sprintf("%d:%d", os.Getpid(), now.Unix())
			_ = f.Truncate(0)
			_, _ = f.Seek(0, 0)
			_, _ = f.WriteString(meta)
			return &grokAuthLock{f: f}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errGrokLockTimeout
		}
		wait := 50 * time.Millisecond
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait <= 0 {
			_ = f.Close()
			return nil, errGrokLockTimeout
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (l *grokAuthLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	err := l.f.Close()
	l.f = nil
	return err
}
