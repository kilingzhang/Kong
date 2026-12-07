package kongd

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// fakeScreenSharing speaks as much of macOS Screen Sharing as unlocking needs.
// It accepts or rejects the sign-in, and calls onReturn when the typed password
// is entered.
func fakeScreenSharing(t *testing.T, reject bool, onReturn func()) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	serve := func(conn net.Conn) {
		defer conn.Close()
		read := func(n int) []byte {
			b := make([]byte, n)
			if _, err := io.ReadFull(conn, b); err != nil {
				return nil
			}
			return b
		}
		_, _ = conn.Write([]byte("RFB 003.889\n"))
		if read(12) == nil {
			return // the listening probe
		}
		_, _ = conn.Write([]byte{1, rfbSecTypeAppleARD})
		read(1)
		dh := make([]byte, 4+256)
		binary.BigEndian.PutUint16(dh[0:2], 2)
		binary.BigEndian.PutUint16(dh[2:4], 128)
		for i := 4; i < len(dh); i++ {
			dh[i] = 0xff
		}
		_, _ = conn.Write(dh)
		read(256)
		if reject {
			_, _ = conn.Write([]byte{0, 0, 0, 1, 0, 0, 0, 0})
			return
		}
		_, _ = conn.Write([]byte{0, 0, 0, 0})
		read(1)
		_, _ = conn.Write(make([]byte, 24))
		for {
			kind := read(1)
			if kind == nil {
				return
			}
			if kind[0] == 5 { // pointer
				read(5)
				continue
			}
			key := read(7)
			if key == nil {
				return
			}
			if key[0] == 1 && binary.BigEndian.Uint32(key[3:]) == rfbKeySymReturn {
				onReturn()
			}
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return ln.Addr().String()
}

type typingBackend struct {
	*fakeRemoteHostBackend
	typed atomic.Int32
}

func (b *typingBackend) UnlockWithPassword(context.Context, string) error {
	b.typed.Add(1)
	return nil
}

func newLockedHost(t *testing.T) (env *remoteHostTestEnv, backend *typingBackend, locked *atomic.Bool) {
	t.Helper()
	env = newRemoteHostTestEnv(t, true)
	backend = &typingBackend{fakeRemoteHostBackend: env.backend}
	locked = &atomic.Bool{}
	locked.Store(true)
	env.mgr.mu.Lock()
	env.mgr.env.Backend = backend
	env.mgr.env.ScreenLocked = locked.Load
	env.mgr.mu.Unlock()
	return env, backend, locked
}

func tryUnlock(t *testing.T, ctx context.Context, env *remoteHostTestEnv) kongproto.RemoteHostUnlockResult {
	t.Helper()
	res, err := env.mgr.TryAutoUnlockWithRequest(ctx, env.localUI(env.mgr), kongproto.RemoteHostUnlockRequest{Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestUnlockNeverTypesAgainWhileASlowMacOpens(t *testing.T) {
	env, backend, locked := newLockedHost(t)
	env.mgr.unlockState.unlockRFBAddr = fakeScreenSharing(t, false, func() {
		time.AfterFunc(4*time.Second, func() { locked.Store(false) })
	})
	res := tryUnlock(t, context.Background(), env)
	if n := backend.typed.Load(); n != 0 {
		t.Errorf("password typed %d more times", n)
	}
	if !res.Unlocked {
		t.Errorf("result %+v, want unlocked", res)
	}
}

func TestUnlockSaysWhyTheHostStayedLocked(t *testing.T) {
	t.Run("password sent", func(t *testing.T) {
		env, backend, _ := newLockedHost(t)
		env.mgr.unlockState.unlockRFBAddr = fakeScreenSharing(t, false, func() {})
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if res := tryUnlock(t, ctx, env); res.Detail != kongproto.RemoteHostUnlockStillLocked {
			t.Errorf("detail %q", res.Detail)
		}
		if n := backend.typed.Load(); n != 0 {
			t.Errorf("password typed %d more times", n)
		}
	})
	t.Run("sign-in rejected", func(t *testing.T) {
		env, backend, _ := newLockedHost(t)
		env.mgr.unlockState.unlockRFBAddr = fakeScreenSharing(t, true, func() {})
		if res := tryUnlock(t, context.Background(), env); res.Detail != kongproto.RemoteHostUnlockRejected {
			t.Errorf("detail %q", res.Detail)
		}
		// Nothing was typed yet, so the second method still gets its turn.
		if n := backend.typed.Load(); n != 1 {
			t.Errorf("second method typed %d times, want 1", n)
		}
	})
	t.Run("screen sharing off", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("macOS only")
		}
		env, _, _ := newLockedHost(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		env.mgr.unlockState.unlockRFBAddr = ln.Addr().String()
		_ = ln.Close()
		if res := tryUnlock(t, context.Background(), env); res.Detail != kongproto.RemoteHostUnlockScreenSharingOff {
			t.Errorf("detail %q", res.Detail)
		}
	})
}
