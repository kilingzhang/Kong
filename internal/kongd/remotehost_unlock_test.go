package kongd

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// fakeLockScreen is the lock screen of a Mac. Its password field has the
// keyboard, and check is what it makes of a typed password.
type fakeLockScreen struct {
	*fakeRemoteHostBackend
	locked atomic.Bool
	asks   atomic.Bool
	typed  atomic.Int32
	early  atomic.Bool // something was typed before the field was there
	wrong  bool        // macOS knows that it is not the person's password
	check  func(s *fakeLockScreen)
}

func (s *fakeLockScreen) UnlockWithPassword(context.Context, string) error {
	if s.wrong {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodePasswordWrong, "wrong")
	}
	if !s.asks.Load() {
		s.early.Store(true)
	}
	s.typed.Add(1)
	go s.check(s)
	return nil
}

func (s *fakeLockScreen) after(d time.Duration, asks, locked bool) {
	time.Sleep(d)
	s.asks.Store(asks)
	s.locked.Store(locked)
}

func newLockedMac(t *testing.T, check func(s *fakeLockScreen)) (*remoteHostTestEnv, *fakeLockScreen) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the lock screen of a Mac")
	}
	env := newRemoteHostTestEnv(t, true)
	screen := &fakeLockScreen{fakeRemoteHostBackend: env.backend, check: check}
	screen.locked.Store(true)
	screen.asks.Store(true)
	env.mgr.mu.Lock()
	env.mgr.env.Backend = screen
	env.mgr.env.ScreenLocked = screen.locked.Load
	env.mgr.env.PasswordFor = func() (string, bool) {
		if screen.asks.Load() {
			return lockScreenProgram, true
		}
		return "", false
	}
	env.mgr.mu.Unlock()
	return env, screen
}

func tryUnlock(t *testing.T, ctx context.Context, env *remoteHostTestEnv) kongproto.RemoteHostUnlockResult {
	t.Helper()
	res, err := env.mgr.TryAutoUnlockWithRequest(ctx, env.localUI(env.mgr), kongproto.RemoteHostUnlockRequest{Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Every wrong try counts at the lock screen, up to a Mac that lets nobody in for
// a while. So the password is typed once, whatever the field does then: macOS 26
// takes the keyboard away from it while it checks, macOS 27 often does not.
func TestAMacOpensWithThePasswordTypedOnce(t *testing.T) {
	for name, check := range map[string]func(s *fakeLockScreen){
		"at once": func(s *fakeLockScreen) { s.after(300*time.Millisecond, false, false) },
		"slowly":  func(s *fakeLockScreen) { s.after(4*time.Second, false, false) },
		"after the field was back for a moment": func(s *fakeLockScreen) {
			s.after(100*time.Millisecond, false, true)
			s.after(300*time.Millisecond, true, true)
			s.after(300*time.Millisecond, false, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env, screen := newLockedMac(t, check)
			if res := tryUnlock(t, t.Context(), env); !res.Unlocked || screen.typed.Load() != 1 {
				t.Errorf("result %+v, typed %d times", res, screen.typed.Load())
			}
		})
	}
	t.Run("a wrong one is not typed", func(t *testing.T) {
		t.Parallel()
		env, screen := newLockedMac(t, nil)
		screen.wrong = true
		if res := tryUnlock(t, t.Context(), env); res.Unlocked || res.Detail != kongproto.RemoteHostUnlockRejected || screen.typed.Load() != 0 {
			t.Errorf("result %+v, typed %d times", res, screen.typed.Load())
		}
	})
	t.Run("it stays locked", func(t *testing.T) {
		t.Parallel()
		env, screen := newLockedMac(t, func(*fakeLockScreen) {})
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if res := tryUnlock(t, ctx, env); res.Detail != kongproto.RemoteHostUnlockStillLocked || screen.typed.Load() != 1 {
			t.Errorf("result %+v, typed %d times", res, screen.typed.Load())
		}
	})
}

// A screen that just woke up shows its password field a moment later. What is
// typed before is lost, and the rest counts as a wrong password.
func TestThePasswordWaitsForItsField(t *testing.T) {
	env, screen := newLockedMac(t, func(s *fakeLockScreen) { s.after(0, false, false) })
	screen.asks.Store(false)
	time.AfterFunc(400*time.Millisecond, func() { screen.asks.Store(true) })
	if res := tryUnlock(t, t.Context(), env); !res.Unlocked || screen.early.Load() {
		t.Errorf("result %+v, typed too early: %v", res, screen.early.Load())
	}
}
