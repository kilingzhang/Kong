//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"time"
)

const (
	defaultLocalScreenSharingAddr = "127.0.0.1:5900"
	rfbSecTypeAppleARD            = 30
	rfbKeySymReturn               = 0xFF0D
)

var (
	errRFBRejected = errors.New("macOS Screen Sharing rejected credentials")
	// errRFBPasswordSent: macOS accepted the sign-in and the password was
	// typed, but the screen has not opened yet.
	errRFBPasswordSent = errors.New("macOS remained locked after Screen Sharing unlock attempt")
)

// probeLocalScreenSharing returns true if macOS built-in Screen Sharing
// (screensharingd) is accepting loopback RFB connections on addr.
func probeLocalScreenSharing(addr string) bool {
	if strings.TrimSpace(addr) == "" {
		addr = defaultLocalScreenSharingAddr
	}
	conn, err := net.DialTimeout("tcp", addr, 120*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// unlockViaLocalRFB connects to macOS screensharingd on localhost using RFB 3.8
// with Apple Remote Desktop (Security Type 30) Diffie-Hellman + AES-128-ECB
// authentication. If the session remains locked after authentication, it injects
// the password and Return as RFB KeyEvents through Apple's privileged
// screensharingd daemon, which is permitted to unlock loginwindow on all macOS
// versions.
func unlockViaLocalRFB(
	ctx context.Context,
	addr string,
	username string,
	password string,
	screenLocked func() bool,
) error {
	if strings.TrimSpace(addr) == "" {
		addr = defaultLocalScreenSharingAddr
	}
	if username == "" || password == "" {
		return errors.New("username and password are required for RFB unlock")
	}

	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial local screen sharing: %w", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(8 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	genVal, primeBytes, serverPubBytes, err := negotiateRFBARDHandshake(conn)
	if err != nil {
		return err
	}
	width, height, err := authenticateRFBAppleARD(conn, username, password, genVal, primeBytes, serverPubBytes)
	if err != nil {
		return err
	}

	// Give ARD authentication a brief moment in case it already unlocked the console.
	if waitUnlocked(ctx, screenLocked, 500*time.Millisecond) {
		return nil
	}

	// Wake loginwindow with a pointer wiggle, then type password + Return via RFB KeyEvents.
	if err := typePasswordViaRFB(ctx, conn, password, width, height); err != nil {
		return fmt.Errorf("%w: %w", errRFBPasswordSent, err)
	}
	if waitUnlocked(ctx, screenLocked, 3500*time.Millisecond) {
		return nil
	}
	return errRFBPasswordSent
}

func negotiateRFBARDHandshake(conn net.Conn) (uint16, []byte, []byte, error) {
	// 1. RFB protocol version handshake (12 bytes each way).
	var serverVer [12]byte
	if _, err := io.ReadFull(conn, serverVer[:]); err != nil {
		return 0, nil, nil, fmt.Errorf("read RFB version: %w", err)
	}
	if !strings.HasPrefix(string(serverVer[:]), "RFB ") {
		return 0, nil, nil, fmt.Errorf("unexpected RFB banner: %q", string(serverVer[:]))
	}
	if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
		return 0, nil, nil, fmt.Errorf("write RFB version: %w", err)
	}

	// 2. Security types negotiation — select Apple ARD (30).
	var countBuf [1]byte
	if _, err := io.ReadFull(conn, countBuf[:]); err != nil {
		return 0, nil, nil, fmt.Errorf("read RFB security count: %w", err)
	}
	secCount := int(countBuf[0])
	if secCount == 0 {
		return 0, nil, nil, errors.New("RFB server offered no security types")
	}
	secTypes := make([]byte, secCount)
	if _, err := io.ReadFull(conn, secTypes); err != nil {
		return 0, nil, nil, fmt.Errorf("read RFB security types: %w", err)
	}
	hasARD := false
	for _, st := range secTypes {
		if st == rfbSecTypeAppleARD {
			hasARD = true
			break
		}
	}
	if !hasARD {
		return 0, nil, nil, fmt.Errorf("macOS ARD authentication (type 30) not advertised: %v", secTypes)
	}
	if _, err := conn.Write([]byte{rfbSecTypeAppleARD}); err != nil {
		return 0, nil, nil, fmt.Errorf("select ARD auth: %w", err)
	}

	// 3. Apple ARD Diffie-Hellman parameters: generator(2) + keyLen(2) + prime(L) + serverPub(L).
	var dhHdr [4]byte
	if _, err := io.ReadFull(conn, dhHdr[:]); err != nil {
		return 0, nil, nil, fmt.Errorf("read ARD DH header: %w", err)
	}
	genVal := binary.BigEndian.Uint16(dhHdr[0:2])
	keyLen := int(binary.BigEndian.Uint16(dhHdr[2:4]))
	if keyLen < 64 || keyLen > 1024 {
		return 0, nil, nil, fmt.Errorf("invalid ARD DH key length: %d", keyLen)
	}
	primeBytes := make([]byte, keyLen)
	serverPubBytes := make([]byte, keyLen)
	if _, err := io.ReadFull(conn, primeBytes); err != nil {
		return 0, nil, nil, fmt.Errorf("read ARD DH prime: %w", err)
	}
	if _, err := io.ReadFull(conn, serverPubBytes); err != nil {
		return 0, nil, nil, fmt.Errorf("read ARD DH server public key: %w", err)
	}
	return genVal, primeBytes, serverPubBytes, nil
}

func authenticateRFBAppleARD(conn net.Conn, username, password string, genVal uint16, primeBytes, serverPubBytes []byte) (uint16, uint16, error) {
	keyLen := len(primeBytes)
	g := big.NewInt(int64(genVal))
	p := new(big.Int).SetBytes(primeBytes)
	serverPub := new(big.Int).SetBytes(serverPubBytes)
	privBytes := make([]byte, keyLen)
	if _, err := rand.Read(privBytes); err != nil {
		return 0, 0, fmt.Errorf("generate ARD DH private key: %w", err)
	}
	priv := new(big.Int).SetBytes(privBytes)
	if p.Sign() <= 0 {
		return 0, 0, errors.New("invalid ARD DH prime")
	}
	clientPub := new(big.Int).Exp(g, priv, p)
	shared := new(big.Int).Exp(serverPub, priv, p)

	clientPubPadded := padBigEndian(clientPub, keyLen)
	sharedPadded := padBigEndian(shared, keyLen)
	aesKey := md5.Sum(sharedPadded)

	// 4. Encrypt 128-byte credential payload (64B user + 64B pass, null-terminated + random pad) with AES-128-ECB.
	plain := make([]byte, 128)
	_, _ = rand.Read(plain)
	writeNullTermField(plain[0:64], username)
	writeNullTermField(plain[64:128], password)

	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return 0, 0, fmt.Errorf("init ARD AES cipher: %w", err)
	}
	encrypted := make([]byte, 128)
	for off := 0; off < 128; off += aes.BlockSize {
		block.Encrypt(encrypted[off:off+aes.BlockSize], plain[off:off+aes.BlockSize])
	}
	// Scrub plaintext credential buffer immediately.
	for i := range plain {
		plain[i] = 0
	}

	reply := make([]byte, 0, 128+keyLen)
	reply = append(reply, encrypted...)
	reply = append(reply, clientPubPadded...)
	if _, err := conn.Write(reply); err != nil {
		return 0, 0, fmt.Errorf("send ARD auth response: %w", err)
	}

	// 5. Read SecurityResult (uint32, 0 == OK).
	var secRes [4]byte
	if _, err := io.ReadFull(conn, secRes[:]); err != nil {
		return 0, 0, fmt.Errorf("read RFB security result: %w", err)
	}
	if code := binary.BigEndian.Uint32(secRes[:]); code != 0 {
		var reasonLenBuf [4]byte
		if _, rErr := io.ReadFull(conn, reasonLenBuf[:]); rErr == nil {
			rLen := binary.BigEndian.Uint32(reasonLenBuf[:])
			if rLen > 0 && rLen <= 1024 {
				reason := make([]byte, rLen)
				if _, rErr2 := io.ReadFull(conn, reason); rErr2 == nil {
					return 0, 0, fmt.Errorf("%w: %s", errRFBRejected, strings.TrimSpace(string(reason)))
				}
			}
		}
		return 0, 0, fmt.Errorf("%w (status=%d)", errRFBRejected, code)
	}

	// 6. ClientInit (shared=1) + ServerInit.
	if _, err := conn.Write([]byte{1}); err != nil {
		return 0, 0, fmt.Errorf("send RFB ClientInit: %w", err)
	}
	var initHdr [24]byte
	if _, err := io.ReadFull(conn, initHdr[:]); err != nil {
		return 0, 0, fmt.Errorf("read RFB ServerInit: %w", err)
	}
	nameLen := binary.BigEndian.Uint32(initHdr[20:24])
	if nameLen > 0 && nameLen <= 4096 {
		if _, err := io.CopyN(io.Discard, conn, int64(nameLen)); err != nil {
			return 0, 0, fmt.Errorf("drain RFB ServerInit name: %w", err)
		}
	}
	return binary.BigEndian.Uint16(initHdr[0:2]), binary.BigEndian.Uint16(initHdr[2:4]), nil
}

func typePasswordViaRFB(ctx context.Context, conn net.Conn, password string, width, height uint16) error {
	cx, cy := width/2, height/2
	if cx == 0 {
		cx = 320
	}
	if cy == 0 {
		cy = 240
	}
	_ = writeRFBPointerEvent(conn, 0, cx, cy)
	_ = writeRFBPointerEvent(conn, 0, cx+2, cy)
	if !sleepCtx(ctx, 200*time.Millisecond) {
		return ctx.Err()
	}

	for _, r := range password {
		sym := runeToX11KeySym(r)
		if sym == 0 {
			continue
		}
		if err := writeRFBKeyEvent(conn, true, sym); err != nil {
			return fmt.Errorf("write RFB key down: %w", err)
		}
		if err := writeRFBKeyEvent(conn, false, sym); err != nil {
			return fmt.Errorf("write RFB key up: %w", err)
		}
		if !sleepCtx(ctx, 15*time.Millisecond) {
			return ctx.Err()
		}
	}
	if err := writeRFBKeyEvent(conn, true, rfbKeySymReturn); err != nil {
		return fmt.Errorf("write RFB return down: %w", err)
	}
	if err := writeRFBKeyEvent(conn, false, rfbKeySymReturn); err != nil {
		return fmt.Errorf("write RFB return up: %w", err)
	}
	return nil
}

func padBigEndian(v *big.Int, size int) []byte {
	b := v.Bytes()
	if len(b) >= size {
		return b[len(b)-size:]
	}
	out := make([]byte, size)
	copy(out[size-len(b):], b)
	return out
}

func writeNullTermField(dst []byte, s string) {
	if len(dst) == 0 {
		return
	}
	b := []byte(s)
	if len(b) >= len(dst) {
		b = b[:len(dst)-1]
	}
	copy(dst, b)
	dst[len(b)] = 0
}

func writeRFBPointerEvent(w io.Writer, mask byte, x, y uint16) error {
	var msg [6]byte
	msg[0] = 5 // PointerEvent
	msg[1] = mask
	binary.BigEndian.PutUint16(msg[2:4], x)
	binary.BigEndian.PutUint16(msg[4:6], y)
	_, err := w.Write(msg[:])
	return err
}

func writeRFBKeyEvent(w io.Writer, down bool, keysym uint32) error {
	var msg [8]byte
	msg[0] = 4 // KeyEvent
	if down {
		msg[1] = 1
	}
	binary.BigEndian.PutUint32(msg[4:8], keysym)
	_, err := w.Write(msg[:])
	return err
}

func runeToX11KeySym(r rune) uint32 {
	if r >= 0x20 && r <= 0x7E {
		return uint32(r)
	}
	if r >= 0xA0 && r <= 0xFF {
		return uint32(r)
	}
	if r > 0xFF {
		return 0x01000000 | uint32(r)
	}
	return 0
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
