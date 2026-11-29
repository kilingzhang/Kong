//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"io"
	"kong/internal/kongproto"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
)

type fakeUnlockBackend struct {
	*fakeRemoteHostBackend
	mu             sync.Mutex
	keepAwake      bool
	keepAwakeCalls []bool
	passwords      map[string]string
	nativeUnlocks  []string
	onNativeUnlock func(pw string)
	lockCalls      int
}

func (b *fakeUnlockBackend) LockScreen(_ context.Context) error {
	b.mu.Lock()
	b.lockCalls++
	b.mu.Unlock()
	return nil
}

func newFakeUnlockBackend(base *fakeRemoteHostBackend) *fakeUnlockBackend {
	return &fakeUnlockBackend{
		fakeRemoteHostBackend: base,
		passwords:             make(map[string]string),
	}
}

func (b *fakeUnlockBackend) SetKeepAwake(_ context.Context, enabled bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keepAwake = enabled
	b.keepAwakeCalls = append(b.keepAwakeCalls, enabled)
	return nil
}

func (b *fakeUnlockBackend) SaveUnlockPassword(_ context.Context, account, password string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.passwords[account] = password
	return nil
}

func (b *fakeUnlockBackend) LoadUnlockPassword(_ context.Context, account string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.passwords[account], nil
}

func (b *fakeUnlockBackend) DeleteUnlockPassword(_ context.Context, account string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.passwords, account)
	return nil
}

func (b *fakeUnlockBackend) UnlockWithPassword(_ context.Context, password string) error {
	b.mu.Lock()
	b.nativeUnlocks = append(b.nativeUnlocks, password)
	cb := b.onNativeUnlock
	b.mu.Unlock()
	if cb != nil {
		cb(password)
	}
	return nil
}

// startFakeAppleARDServer starts a local TCP server speaking RFB 3.8 + Apple ARD
// (Security Type 30, DH + AES-128-ECB) and unlocks via onUnlock when credentials
// match and Return is received over RFB KeyEvents.
func startFakeAppleARDServer(t *testing.T, wantUser, wantPass string, onUnlock func()) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake ARD server: %v", err)
	}

	// Small 512-bit safe-enough prime for fast deterministic-free unit test DH.
	prime, err := rand.Prime(rand.Reader, 512)
	if err != nil {
		t.Fatalf("generate DH prime: %v", err)
	}
	keyLen := 64
	g := big.NewInt(2)
	privBytes := make([]byte, keyLen)
	_, _ = rand.Read(privBytes)
	priv := new(big.Int).SetBytes(privBytes)
	serverPub := new(big.Int).Exp(g, priv, prime)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte("RFB 003.889\n"))
				var ver [12]byte
				if _, err := io.ReadFull(c, ver[:]); err != nil {
					return
				}
				// Advertise Apple ARD (30).
				_, _ = c.Write([]byte{1, rfbSecTypeAppleARD})
				var chosen [1]byte
				if _, err := io.ReadFull(c, chosen[:]); err != nil || chosen[0] != rfbSecTypeAppleARD {
					return
				}
				var hdr [4]byte
				binary.BigEndian.PutUint16(hdr[0:2], 2)
				binary.BigEndian.PutUint16(hdr[2:4], uint16(keyLen))
				_, _ = c.Write(hdr[:])
				_, _ = c.Write(padBigEndian(prime, keyLen))
				_, _ = c.Write(padBigEndian(serverPub, keyLen))

				resp := make([]byte, 128+keyLen)
				if _, err := io.ReadFull(c, resp); err != nil {
					return
				}
				encCreds := resp[:128]
				clientPub := new(big.Int).SetBytes(resp[128:])
				shared := new(big.Int).Exp(clientPub, priv, prime)
				aesKey := md5.Sum(padBigEndian(shared, keyLen))
				block, err := aes.NewCipher(aesKey[:])
				if err != nil {
					return
				}
				plain := make([]byte, 128)
				for off := 0; off < 128; off += aes.BlockSize {
					block.Decrypt(plain[off:off+aes.BlockSize], encCreds[off:off+aes.BlockSize])
				}
				gotUser := string(bytes.SplitN(plain[:64], []byte{0}, 2)[0])
				gotPass := string(bytes.SplitN(plain[64:128], []byte{0}, 2)[0])

				var secRes [4]byte
				if gotUser != wantUser || gotPass != wantPass {
					binary.BigEndian.PutUint32(secRes[:], 1)
					_, _ = c.Write(secRes[:])
					return
				}
				_, _ = c.Write(secRes[:]) // 0 = OK

				// ClientInit (1 byte).
				var ci [1]byte
				if _, err := io.ReadFull(c, ci[:]); err != nil {
					return
				}
				// ServerInit (24 bytes, nameLen=0).
				var si [24]byte
				binary.BigEndian.PutUint16(si[0:2], 1280)
				binary.BigEndian.PutUint16(si[2:4], 800)
				_, _ = c.Write(si[:])

				// Read PointerEvents & KeyEvents until Return unlocks.
				var typed strings.Builder
				for {
					var msgType [1]byte
					if _, err := io.ReadFull(c, msgType[:]); err != nil {
						return
					}
					switch msgType[0] {
					case 5: // PointerEvent (5 remaining bytes)
						var buf [5]byte
						if _, err := io.ReadFull(c, buf[:]); err != nil {
							return
						}
					case 4: // KeyEvent (7 remaining bytes)
						var buf [7]byte
						if _, err := io.ReadFull(c, buf[:]); err != nil {
							return
						}
						down := buf[0] != 0
						sym := binary.BigEndian.Uint32(buf[3:7])
						if !down {
							continue
						}
						if sym == rfbKeySymReturn {
							if typed.String() == wantPass && onUnlock != nil {
								onUnlock()
							}
							return
						}
						if sym >= 0x20 && sym <= 0x7E {
							typed.WriteByte(byte(sym))
						}
					default:
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		<-done
	}
}

func TestRemoteHostAutoUnlockViaRFBAndFallbackAndKeepAwake(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	ub := newFakeUnlockBackend(env.backend)
	env.mgr.env.Backend = ub
	env.addDevice("dd_a", "iPhone", true, true)
	env.addDevice("dd_view", "Viewer", true, false)
	local := env.localUI(env.mgr)
	remote := env.desktop(env.mgr, "dd_a")
	viewOnly := env.desktop(env.mgr, "dd_view")

	const secret = "s3cr3t-Pass!"
	wantUser := currentHostUsername()

	// View-only remote devices must never configure unlock credentials or keep-awake.
	enable := true
	pw := secret
	if _, err := env.mgr.ConfigureUnlock(context.Background(), viewOnly, kongproto.RemoteHostUnlockConfig{
		AutoUnlockEnabled: &enable,
		KeepAwake:         &enable,
		Password:          &pw,
	}); err == nil {
		t.Fatal("view-only device must not configure unlock settings")
	}

	// Local UI (or paired controller) configures Auto-Unlock + Auto-Lock + Keep-Awake + Keychain password.
	st, err := env.mgr.ConfigureUnlock(context.Background(), local, kongproto.RemoteHostUnlockConfig{
		AutoUnlockEnabled:    &enable,
		AutoLockOnDisconnect: &enable,
		KeepAwake:            &enable,
		Password:             &pw,
	})
	if err != nil {
		t.Fatalf("ConfigureUnlock: %v", err)
	}
	if !st.AutoUnlockEnabled || !st.AutoUnlockPasswordSet || !st.KeepAwake || !st.AutoLockOnDisconnect {
		t.Fatalf("unexpected status after ConfigureUnlock: %+v", st)
	}
	if !ub.keepAwake {
		t.Fatal("KeepAwake assertion was not activated on backend")
	}

	// Password must NEVER be persisted in kong.db remotehost config or audit logs.
	cfgRow, hasRow, err := readConfigValueFromDB(env.mgr.stateDir, remoteHostConfigKey)
	if err != nil || !hasRow {
		t.Fatalf("read remotehost config from kong.db: has=%v err=%v", hasRow, err)
	}
	if strings.Contains(cfgRow, secret) {
		t.Fatal("unlock password leaked into kong.db remotehost config")
	}
	recs, _ := env.mgr.AuditRecords(local, 20)
	for _, r := range recs {
		if strings.Contains(r.Detail, secret) {
			t.Fatal("unlock password leaked into audit log")
		}
	}

	// Channel 1: RFB/ARD loopback unlocks automatically when StartCapture runs on a locked Mac.
	var lockMu sync.Mutex
	locked := true
	env.mgr.env.ScreenLocked = func() bool {
		lockMu.Lock()
		defer lockMu.Unlock()
		return locked
	}
	addr, stopARD := startFakeAppleARDServer(t, wantUser, secret, func() {
		lockMu.Lock()
		locked = false
		lockMu.Unlock()
	})
	defer stopARD()
	env.mgr.mu.Lock()
	env.mgr.unlockState.unlockRFBAddr = addr
	env.mgr.mu.Unlock()

	if _, err := env.mgr.StartCapture(context.Background(), remote, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264,
	}); err != nil {
		t.Fatalf("StartCapture on locked Mac: %v", err)
	}
	if env.mgr.env.ScreenLocked() {
		t.Fatal("StartCapture must automatically unlock the Mac via local Screen Sharing RFB/ARD")
	}

	// Channel 2: When Screen Sharing RFB is unavailable, fall back to native LoginWindow/HID unlock.
	stopARD()
	lockMu.Lock()
	locked = true
	lockMu.Unlock()
	ub.onNativeUnlock = func(got string) {
		if got == secret {
			lockMu.Lock()
			locked = false
			lockMu.Unlock()
		}
	}
	res, err := env.mgr.TryAutoUnlock(context.Background(), remote)
	if err != nil || !res.Unlocked || res.Method != "native_hid" {
		t.Fatalf("expected native_hid fallback unlock, got res=%+v err=%v", res, err)
	}

	// Paired controller can also unlock with an explicit one-time password + save=true (UU Remote flow).
	disable := false
	_, _ = env.mgr.ConfigureUnlock(context.Background(), local, kongproto.RemoteHostUnlockConfig{
		AutoUnlockEnabled: &disable,
		ClearPassword:     true,
	})
	lockMu.Lock()
	locked = true
	lockMu.Unlock()
	res2, err := env.mgr.TryAutoUnlockWithRequest(context.Background(), remote, kongproto.RemoteHostUnlockRequest{
		Password: secret,
		Save:     true,
	})
	if err != nil || !res2.Unlocked {
		t.Fatalf("explicit remote controller unlock+save failed: res=%+v err=%v", res2, err)
	}
	if stAfter := env.mgr.Status(remote); !stAfter.AutoUnlockEnabled || !stAfter.AutoUnlockPasswordSet {
		t.Fatalf("unlock with save=true must enable auto-unlock and save password: %+v", stAfter)
	}

	// Stopping the last remote session locks the Mac when AutoLockOnDisconnect is enabled.
	sRes := mustStart(t, env.mgr, remote, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264,
	})
	if err := env.mgr.StopCapture(remote, sRes.SessionID); err != nil {
		t.Fatalf("StopCapture: %v", err)
	}
	ub.mu.Lock()
	locks := ub.lockCalls
	ub.mu.Unlock()
	if locks == 0 {
		t.Fatal("AutoLockOnDisconnect must lock the Mac when the last remote session ends")
	}

	// Clearing password removes it from Keychain and cache.
	st, err = env.mgr.ConfigureUnlock(context.Background(), local, kongproto.RemoteHostUnlockConfig{
		KeepAwake:            &disable,
		AutoLockOnDisconnect: &disable,
		ClearPassword:        true,
	})
	if err != nil {
		t.Fatalf("clear password: %v", err)
	}
	if st.AutoUnlockPasswordSet || st.KeepAwake || st.AutoLockOnDisconnect {
		t.Fatalf("expected password cleared and flags disabled: %+v", st)
	}
	if ub.keepAwake {
		t.Fatal("KeepAwake assertion was not released")
	}
}
