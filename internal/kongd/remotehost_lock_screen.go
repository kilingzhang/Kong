//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"runtime"
	"time"

	"kong/internal/kongproto"
)

// Kong opens a locked computer with its own keys, like a person at it. On a Mac
// that needs nothing but the permission remote control needs anyway: macOS's
// own Screen Sharing may be off.

const (
	lockScreenProgram = "/System/Library/CoreServices/loginwindow.app/Contents/MacOS/loginwindow"
	// lockScreenComes is how long the password field may take to appear on a
	// screen that just woke up. It takes 0.1 s.
	lockScreenComes = 3 * time.Second
)

var (
	errUnlockRejected    = errors.New("the password is wrong")
	errUnlockStillLocked = errors.New("the password was typed and the screen stayed locked")
)

// openLockScreen types the password at the lock screen, once: every wrong try
// counts there. A Mac says before whether it is wrong. After it was typed only
// the time tells, because its password field behaves differently in each version
// of macOS.
func (m *RemoteHostManager) openLockScreen(ctx context.Context, keys remoteHostNativeUnlockBackend, password string) error {
	opens, stays := remoteHostUnlockSettle, errUnlockStillLocked
	if runtime.GOOS == "darwin" {
		m.wakeScreen(ctx)
		m.awaitPasswordField(ctx)
	} else {
		var whole time.Duration
		var cancel context.CancelFunc
		whole, opens = nativeUnlockWait()
		ctx, cancel = context.WithTimeout(ctx, whole)
		defer cancel()
		stays = errUnlockRejected
	}
	if err := keys.UnlockWithPassword(ctx, password); err != nil {
		var known *kongproto.APIError
		if errors.As(err, &known) && known.Code == kongproto.ErrCodePasswordWrong {
			return errUnlockRejected
		}
		return err
	}
	if !waitUnlocked(ctx, m.env.IsScreenLocked, opens) {
		return stays
	}
	return nil
}

// awaitPasswordField waits until the password field of this Mac's lock screen
// has the keyboard. What is typed before is lost.
func (m *RemoteHostManager) awaitPasswordField(ctx context.Context) {
	if m.env.PasswordFor == nil {
		return
	}
	for until := time.Now().Add(lockScreenComes); time.Now().Before(until); {
		if program, _ := m.env.PasswordFor(); program == lockScreenProgram || !sleepCtx(ctx, 50*time.Millisecond) {
			return
		}
	}
}

// nativeUnlockWait is how long Kong may type at the lock screen of Windows and
// Linux, and how long that may take to open. Windows moves its clock away
// before, and greets the person after.
func nativeUnlockWait() (whole, opens time.Duration) {
	if runtime.GOOS == "windows" {
		return 14 * time.Second, 10 * time.Second
	}
	return 4 * time.Second, 2500 * time.Millisecond
}

// wakeScreen turns the screen of a computer on that shows none at all, as one
// does whose only screen sleeps.
func (m *RemoteHostManager) wakeScreen(ctx context.Context) {
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	dark := func() bool {
		all, err := backend.Displays(ctx)
		return err == nil && len(all) == 0
	}
	if !dark() {
		return
	}
	// Any input wakes it; where the pointer goes does not matter.
	_ = backend.SendInput(ctx, []kongproto.RemoteHostInputEvent{{Kind: "mouse_move", X: 0.5, Y: 0.5}})
	for until := time.Now().Add(remoteHostScreenWakes); dark() && time.Now().Before(until); {
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return
		}
	}
	// It lights up before it shows whether it is locked.
	sleepCtx(ctx, time.Second)
}

// leaveLocked remembers that Kong opened a computer it found locked, which
// locks again after the visit, and also when the server stops or crashes.
func (m *RemoteHostManager) leaveLocked() {
	ps := privacyStateFor(m)
	ps.opMu.Lock()
	defer ps.opMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		m.lockComputer()
		return
	}
	if ps.lastViewerCount == 0 && ps.leftAt.IsZero() {
		ps.leftAt = m.now() // its picture may never come
	}
	if ps.foundLocked {
		return
	}
	ps.foundLocked = true
	_ = m.applyPrivacyLocked(ps, ps.mode, ps.hostMuted) // tells the guard
	go func() {
		for m.stillFoundLocked(ps) {
			time.Sleep(privacyEscapePoll)
		}
	}()
}

// stillFoundLocked reports whether Kong is to lock the computer after the visit.
// Once it is locked for another reason, somebody who opens it at the computer
// keeps it open.
func (m *RemoteHostManager) stillFoundLocked(ps *remoteHostPrivacyState) bool {
	ps.opMu.Lock()
	defer ps.opMu.Unlock()
	if ps.foundLocked && m.env.IsScreenLocked() {
		ps.foundLocked = false
		_ = m.applyPrivacyLocked(ps, ps.mode, ps.hostMuted)
	}
	return ps.foundLocked
}

func waitUnlocked(ctx context.Context, screenLocked func() bool, maxWait time.Duration) bool {
	if screenLocked == nil {
		return true
	}
	if !screenLocked() {
		return true
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return false
		}
		if !screenLocked() {
			return true
		}
	}
	return !screenLocked()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
