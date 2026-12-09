package remotedesktop

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
	"kong/internal/transport/appleshare"
	"kong/internal/ui/kit"
)

const testAppleDHPrimeHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
	"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
	"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
	"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381" +
	"FFFFFFFFFFFFFFFF"

type testAppleRemoteViewSvc struct {
	fakeRemoteViewService
	mu        sync.Mutex
	presentCh chan struct{}
	stripeCh  chan struct{}
	audioCh   chan struct{}
}

func newTestAppleRemoteViewSvc() *testAppleRemoteViewSvc {
	return &testAppleRemoteViewSvc{
		presentCh: make(chan struct{}, 16),
		stripeCh:  make(chan struct{}, 16),
		audioCh:   make(chan struct{}, 16),
	}
}

func (f *testAppleRemoteViewSvc) DecodeStriped(frame remoteview.StripedFrame) error {
	f.mu.Lock()
	f.decodedStripe++
	f.decoded++
	f.lastRGBAW = frame.CanvasWidth
	f.lastRGBAH = frame.CanvasHeight
	f.mu.Unlock()
	select {
	case f.stripeCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *testAppleRemoteViewSvc) DecodeAudioFormat(codec string, _ []byte, _ int64) error {
	f.mu.Lock()
	f.audioPackets++
	f.lastAudioCodec = codec
	f.mu.Unlock()
	select {
	case f.audioCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *testAppleRemoteViewSvc) SetAudioEnabled(on bool) error {
	f.mu.Lock()
	f.audioEnabled = on
	f.mu.Unlock()
	return nil
}

func (f *testAppleRemoteViewSvc) PresentRGBA(w, h int, rgba []byte, _ int64) error {
	f.mu.Lock()
	f.presentedRGBA++
	f.lastRGBAW = w
	f.lastRGBAH = h
	f.lastRGBA = append(f.lastRGBA[:0], rgba...)
	f.mu.Unlock()
	select {
	case f.presentCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *testAppleRemoteViewSvc) SetVisible(v bool) error {
	f.mu.Lock()
	f.visible = v
	f.mu.Unlock()
	return nil
}

func (f *testAppleRemoteViewSvc) snapshotRGBA() (count, w, h int, data []byte, vis bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.presentedRGBA, f.lastRGBAW, f.lastRGBAH, append([]byte(nil), f.lastRGBA...), f.visible
}

type fakeAppleRFBRecordLayer struct {
	enc     cipher.BlockMode
	dec     cipher.BlockMode
	sendSeq uint32
	recvSeq uint32
}

func newFakeAppleRFBRecordLayer(key, iv []byte) *fakeAppleRFBRecordLayer {
	blk, _ := aes.NewCipher(key)
	return &fakeAppleRFBRecordLayer{
		enc: cipher.NewCBCEncrypter(blk, iv),
		dec: cipher.NewCBCDecrypter(blk, iv),
	}
}

func (l *fakeAppleRFBRecordLayer) writeMsg(w io.Writer, msg []byte) error {
	plainLen := 2 + len(msg) + sha1.Size
	filler := (aes.BlockSize - plainLen%aes.BlockSize) % aes.BlockSize
	plain := make([]byte, 2+len(msg)+filler+sha1.Size)
	binary.BigEndian.PutUint16(plain[:2], uint16(len(msg)))
	copy(plain[2:], msg)
	var seq [4]byte
	binary.BigEndian.PutUint32(seq[:], l.sendSeq)
	l.sendSeq++
	h := sha1.New()
	_, _ = h.Write(seq[:])
	_, _ = h.Write(plain[:len(plain)-sha1.Size])
	copy(plain[len(plain)-sha1.Size:], h.Sum(nil))
	ct := make([]byte, len(plain))
	l.enc.CryptBlocks(ct, plain)
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(ct)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(ct)
	return err
}

func (l *fakeAppleRFBRecordLayer) readRecord(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	sz := int(binary.BigEndian.Uint16(hdr[:]))
	ct := make([]byte, sz)
	if _, err := io.ReadFull(r, ct); err != nil {
		return nil, err
	}
	plain := make([]byte, sz)
	l.dec.CryptBlocks(plain, ct)
	l.recvSeq++
	if sz < 2+sha1.Size {
		return nil, errors.New("short record")
	}
	n := int(binary.BigEndian.Uint16(plain[:2]))
	if n > sz-2-sha1.Size {
		return nil, errors.New("bad record len")
	}
	return plain[2 : 2+n], nil
}

func leftPadBig(v *big.Int, size int) []byte {
	b := v.Bytes()
	if len(b) >= size {
		return b[len(b)-size:]
	}
	out := make([]byte, size)
	copy(out[size-len(b):], b)
	return out
}

func buildFakePasteboardMsg(uti, text string) []byte {
	var raw bytes.Buffer
	writeU32 := func(v uint32) {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		raw.Write(b[:])
	}
	writeU32(1)
	writeU32(uint32(len(uti)))
	raw.WriteString(uti)
	writeU32(0)
	writeU32(0)
	writeU32(uint32(len(text)))
	raw.WriteString(text)
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	_, _ = zw.Write(raw.Bytes())
	_ = zw.Close()
	out := make([]byte, 16+comp.Len())
	out[0] = 0x1f
	binary.BigEndian.PutUint32(out[8:12], uint32(raw.Len()))
	binary.BigEndian.PutUint32(out[12:16], uint32(comp.Len()))
	copy(out[16:], comp.Bytes())
	return out
}

func runFakeLoopbackAppleServer(
	t *testing.T,
	ln net.Listener,
	wantUser, wantPass string,
	seenMsgs chan<- byte,
	clipText string,
) {
	t.Helper()
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))

	if _, err := conn.Write([]byte("RFB 003.889\n")); err != nil {
		return
	}
	var ver [12]byte
	if _, err := io.ReadFull(conn, ver[:]); err != nil {
		return
	}
	_, _ = conn.Write([]byte{1, 30})
	var sel [1]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		return
	}
	prime, _ := new(big.Int).SetString(testAppleDHPrimeHex, 16)
	const keyLen = 128
	priv, _ := rand.Int(rand.Reader, new(big.Int).Sub(prime, big.NewInt(3)))
	priv.Add(priv, big.NewInt(2))
	pub := new(big.Int).Exp(big.NewInt(2), priv, prime)
	var dhHdr [4]byte
	binary.BigEndian.PutUint16(dhHdr[0:2], 2)
	binary.BigEndian.PutUint16(dhHdr[2:4], keyLen)
	_, _ = conn.Write(dhHdr[:])
	_, _ = conn.Write(leftPadBig(prime, keyLen))
	_, _ = conn.Write(leftPadBig(pub, keyLen))

	reply := make([]byte, 128+keyLen)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return
	}
	clientPub := new(big.Int).SetBytes(reply[128:])
	shared := new(big.Int).Exp(clientPub, priv, prime)
	wrapKey := md5.Sum(leftPadBig(shared, keyLen))
	blk, _ := aes.NewCipher(wrapKey[:])
	credsPlain := make([]byte, 128)
	for off := 0; off < 128; off += 16 {
		blk.Decrypt(credsPlain[off:off+16], reply[off:off+16])
	}
	readCStr := func(b []byte) string {
		if idx := bytes.IndexByte(b, 0); idx >= 0 {
			return string(b[:idx])
		}
		return string(b)
	}
	gotUser := readCStr(credsPlain[:64])
	gotPass := readCStr(credsPlain[64:128])
	if gotUser != wantUser || gotPass != wantPass {
		_, _ = conn.Write([]byte{0, 0, 0, 1})
		return
	}
	_, _ = conn.Write([]byte{0, 0, 0, 0})

	var clientInit [1]byte
	if _, err := io.ReadFull(conn, clientInit[:]); err != nil {
		return
	}
	// ServerInit: 4x2, 32-bit RGBA
	sInit := make([]byte, 24+8)
	binary.BigEndian.PutUint16(sInit[0:2], 4)
	binary.BigEndian.PutUint16(sInit[2:4], 2)
	sInit[4], sInit[5], sInit[6], sInit[7] = 32, 24, 0, 1
	binary.BigEndian.PutUint16(sInit[8:10], 255)
	binary.BigEndian.PutUint16(sInit[10:12], 255)
	binary.BigEndian.PutUint16(sInit[12:14], 255)
	sInit[14], sInit[15], sInit[16] = 0, 8, 16
	binary.BigEndian.PutUint32(sInit[20:24], 8)
	copy(sInit[24:], "Test-Mac")
	_, _ = conn.Write(sInit)

	var prelude [78]byte
	if _, err := io.ReadFull(conn, prelude[:]); err != nil {
		return
	}
	newKey := make([]byte, 16)
	newIV := make([]byte, 16)
	_, _ = rand.Read(newKey)
	_, _ = rand.Read(newIV)
	rekeyUpdate := make([]byte, 16+36)
	binary.BigEndian.PutUint16(rekeyUpdate[2:4], 1)
	binary.BigEndian.PutUint32(rekeyUpdate[12:16], uint32(0x44f))
	binary.BigEndian.PutUint32(rekeyUpdate[16:20], 1)
	blk.Encrypt(rekeyUpdate[20:36], newKey)
	blk.Encrypt(rekeyUpdate[36:52], newIV)
	_, _ = conn.Write(rekeyUpdate)

	var stop [8]byte
	if _, err := io.ReadFull(conn, stop[:]); err != nil {
		return
	}

	sec := newFakeAppleRFBRecordLayer(newKey, newIV)
	br := bufio.NewReader(conn)

	// Send 0x14 Apple status heartbeat (cmd=0), 0x1f clipboard, and 4x2 Raw blue frame.
	_ = sec.writeMsg(conn, []byte{0x14, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00})
	if clipText != "" {
		_ = sec.writeMsg(conn, buildFakePasteboardMsg("public.utf8-plain-text", clipText))
	}
	frame := make([]byte, 16+4*2*4)
	frame[0] = 0
	binary.BigEndian.PutUint16(frame[2:4], 1)
	binary.BigEndian.PutUint16(frame[8:10], 4)
	binary.BigEndian.PutUint16(frame[10:12], 2)
	for i := 16; i < len(frame); i += 4 {
		frame[i], frame[i+1], frame[i+2], frame[i+3] = 0x11, 0x22, 0xee, 0xff
	}
	_ = sec.writeMsg(conn, frame)

	for {
		rec, err := sec.readRecord(br)
		if err != nil {
			return
		}
		if len(rec) == 0 {
			continue
		}
		op := rec[0]
		if seenMsgs != nil {
			select {
			case seenMsgs <- op:
			default:
			}
			if op == 0x05 && len(rec) >= 2 && rec[1]&0x78 != 0 {
				select {
				case seenMsgs <- 0xfe:
				default:
				}
			}
		}
	}
}

func TestDeriveAppleShareMetadata(t *testing.T) {
	rec := kongproto.HostRecord{
		Endpoints: []string{
			kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32)),
			"ssh://alice@100.64.0.9:22",
		},
		IrohDirectAddrs: []string{"192.168.1.50:8421"},
	}
	if !appleShareViaKong(rec) {
		t.Fatal("a Mac with Kong should carry its own Screen Sharing")
	}
	// Used only when Kong on that Mac is down.
	if got := deriveAppleShareAddr(rec); got != "100.64.0.9:5900" {
		t.Fatalf("deriveAppleShareAddr=%q, want 100.64.0.9:5900", got)
	}
	if got := deriveAppleShareUser(rec); got != "alice" {
		t.Fatalf("deriveAppleShareUser=%q, want alice", got)
	}

	explicit := kongproto.HostRecord{
		AppleShareAddr: "mac.local:5901",
		AppleShareUser: "dev",
	}
	if appleShareViaKong(explicit) {
		t.Fatal("a Mac without Kong has nothing to carry its session")
	}
	if got := deriveAppleShareAddr(explicit); got != "mac.local:5901" {
		t.Fatalf("explicit addr=%q, want mac.local:5901", got)
	}
	if got := deriveAppleShareUser(explicit); got != "dev" {
		t.Fatalf("explicit user=%q, want dev", got)
	}

	p2pOnly := kongproto.HostRecord{
		Endpoints:       []string{"p2p://deadbeef"},
		IrohDirectAddrs: []string{"[fe80::1]:8421", "10.0.0.12:8421"},
	}
	if got := deriveAppleShareAddr(p2pOnly); got != "10.0.0.12:5900" {
		t.Fatalf("p2p+direct fallback=%q, want 10.0.0.12:5900", got)
	}
}

// A Mac with Kong is reached through its Kong, which works over any route:
// the sign-in asks no address, and the session runs over the relay.
func TestAppleShareGoesThroughKongOnTheMac(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")

	r, h := newTestController(t)
	rec := kongproto.HostRecord{
		ID:        "rec-kong-mac",
		HostID:    "host-kong-mac",
		Label:     "Kong Mac",
		Endpoints: []string{"p2p://deadbeef"},
	}
	h.hosts = []kongproto.HostRecord{rec}
	var calls atomic.Int32
	r.openRelay = relayTo(t, ln.Addr().String(), &calls)
	svc := newTestAppleRemoteViewSvc()

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	t.Cleanup(func() { st.teardownLocal() })

	r.openAppleShareAuthStage(st, "")
	tx := h.Msg()
	tt := ui.NewTester(func(c *ui.Context) {
		r.renderRDAppleShareAuthStage(c, kit.Colors(false), remoteDesktopChrome(kit.Colors(false)), tx, nil)
	}, 480, 640)
	tt.Frame()
	if tt.HasText(tx.RemoteDesktopAppleShareAddrLabel()) {
		t.Fatal("sign-in asks for an address the relay does not use")
	}

	as := st.ensureApple()
	as.user = "dev"
	as.password = "s3cr3t"
	r.startAppleShareConnect(st, false)
	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatalf("no frame through the relay (phase=%v err=%q)", st.phase, st.errText)
	}
	if calls.Load() != 1 {
		t.Fatalf("relay opened %d times, want 1", calls.Load())
	}
}

func TestAppleShareThroughKongNamesTheMacWhenScreenSharingIsOff(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().String()
	_ = ln.Close()

	r, h := newTestController(t)
	rec := kongproto.HostRecord{ID: "rec-off-kong", HostID: "host-off-kong", Label: "Studio", Endpoints: []string{"p2p://deadbeef"}}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = relayTo(t, dead, nil)
	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.user = "dev"
	as.password = "s3cr3t"
	r.startAppleShareConnect(st, false)
	waitRDPhase(t, st, remoteDesktopError)
	if want := h.Msg().RemoteDesktopAppleShareNoAnswer("Studio"); st.errText != want {
		t.Fatalf("errText = %q, want %q", st.errText, want)
	}
}

// With Kong on the Mac down, the session connects to Screen Sharing directly.
func TestAppleShareConnectsDirectlyWhenKongIsDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")

	r, h := newTestController(t)
	rec := kongproto.HostRecord{ID: "rec-kong-down", HostID: "host-kong-down", Label: "Studio", Endpoints: []string{"p2p://deadbeef"}}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = func(context.Context, kongproto.HostRecord) (net.Conn, error) {
		return nil, errors.New("kong unreachable")
	}
	svc := newTestAppleRemoteViewSvc()
	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.addr = ln.Addr().String()
	as.user = "dev"
	as.password = "s3cr3t"
	r.startAppleShareConnect(st, false)
	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatalf("no frame from the direct connection (phase=%v err=%q)", st.phase, st.errText)
	}
}

func TestAppleShareLoopbackConnectRenderInputAndClipboard(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	seenMsgs := make(chan byte, 64)
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", seenMsgs, "from-mac-clipboard")

	r, h := newTestController(t)
	h.hosts = []kongproto.HostRecord{{
		ID:     "rec-apple-1",
		HostID: "host-apple-1",
		Label:  "Remote Mac",
	}}
	svc := newTestAppleRemoteViewSvc()
	var clipMu sync.Mutex
	var gotClip string

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = "rec-apple-1"
	st.hostID = "host-apple-1"
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	st.cursorClip.writeClipboard = func(text string) {
		clipMu.Lock()
		gotClip = text
		clipMu.Unlock()
	}
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.addr = ln.Addr().String()
	as.user = "dev"
	as.password = "s3cr3t"
	as.saveInKeychain = true
	r.startAppleShareConnect(st, false)

	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for PresentRGBA frame")
	}

	cnt, w, hh, rgba, vis := svc.snapshotRGBA()
	if cnt == 0 || !vis {
		t.Fatalf("expected visible PresentRGBA call, got count=%d visible=%v", cnt, vis)
	}
	if w != 4 || hh != 2 || len(rgba) < 32 {
		t.Fatalf("unexpected RGBA dimensions %dx%d len=%d", w, hh, len(rgba))
	}
	if rgba[0] != 0x11 || rgba[1] != 0x22 || rgba[2] != 0xee || rgba[3] != 0xff {
		t.Fatalf("unexpected pixel RGBA=%x, want 1122eeff", rgba[:4])
	}
	if gotKeychain := h.AppleSharePassword("host-apple-1:dev"); gotKeychain != "s3cr3t" {
		t.Fatalf("expected keychain password persisted, got %q", gotKeychain)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		clipMu.Lock()
		cur := gotClip
		clipMu.Unlock()
		if cur == "from-mac-clipboard" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	clipMu.Lock()
	if gotClip != "from-mac-clipboard" {
		clipMu.Unlock()
		t.Fatalf("clipboard callback=%q, want from-mac-clipboard", gotClip)
	}
	clipMu.Unlock()

	r.sendRemoteDesktopInput([]kongproto.RemoteHostInputEvent{
		{Kind: "mouse_move", X: 0.5, Y: 0.5},
		{Kind: "mouse_down", X: 0.5, Y: 0.5, Button: "left"},
		{Kind: "mouse_up", X: 0.5, Y: 0.5, Button: "left"},
		{Kind: "key_down", Key: "a", Modifiers: []string{"cmd"}},
		{Kind: "key_up", Key: "a", Modifiers: []string{"cmd"}},
		{Kind: "scroll", X: 0.5, Y: 0.5, DeltaX: 0, DeltaY: 20},
	})
	r.remoteDesktopPullClipboardFromHost()

	wantOps := map[byte]bool{0x05: true, 0x17: true, 0xfe: true, 0x0b: true}
	waitEnd := time.Now().Add(2 * time.Second)
	for len(wantOps) > 0 && time.Now().Before(waitEnd) {
		select {
		case op := <-seenMsgs:
			delete(wantOps, op)
		case <-time.After(50 * time.Millisecond):
		}
	}
	if len(wantOps) > 0 {
		t.Fatalf("missing expected wire opcodes at fake RFB server: %v", wantOps)
	}
	if st.phase != remoteDesktopStreaming {
		t.Fatalf("expected remoteDesktopStreaming, got %v", st.phase)
	}
}

// In the app, UI updates run later on the UI loop. The frames must still go to
// the view that is on screen, not to the nil a too-early read returns.
func TestAppleShareFramesReachTheVisibleViewWithAsyncUI(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")

	r, h := newAsyncTestController(t)
	h.hosts = []kongproto.HostRecord{{ID: "rec-async", HostID: "host-async", Label: "Remote Mac"}}
	svc := newTestAppleRemoteViewSvc()
	var st *remoteDesktopState
	h.syncUI(t, func() {
		st = r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.recordID = "rec-async"
		st.hostID = "host-async"
		st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
		as := st.ensureApple()
		as.addr = ln.Addr().String()
		as.user = "dev"
		as.password = "s3cr3t"
		r.startAppleShareConnect(st, false)
	})
	t.Cleanup(func() { h.syncUI(t, func() { st.teardownLocal() }) })

	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatal("no frame reached the view on screen")
	}
}

func TestAppleShareAuthFailureReturnsToPrompt(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "right-pass", nil, "")

	r, h := newTestController(t)
	h.hosts = []kongproto.HostRecord{{
		ID:     "rec-auth-fail",
		HostID: "host-auth-fail",
		Label:  "Auth Fail Mac",
	}}
	_ = h.SaveAppleSharePassword("host-auth-fail:dev", "wrong-pass")

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = "rec-auth-fail"
	st.hostID = "host-auth-fail"
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.addr = ln.Addr().String()
	as.user = "dev"
	as.password = ""
	r.startAppleShareConnect(st, false)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st.phase == remoteDesktopAppleShareAuth && as.authErr != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.phase != remoteDesktopAppleShareAuth {
		t.Fatalf("expected remoteDesktopAppleShareAuth on wrong password, got %v (err=%q)", st.phase, st.errText)
	}
	if as.authErr == "" {
		t.Fatal("expected inline authErr after rejected credentials")
	}
	if got := h.AppleSharePassword("host-auth-fail:dev"); got != "" {
		t.Fatalf("expected stale keychain password deleted, still got %q", got)
	}
}

func TestAppleShareNoAnswerExplainsItselfAndRetries(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			// Screen Sharing is off, seen through a proxy: accepted, then reset.
			// Once it is turned on, the same address signs the viewer in.
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.(*net.TCPConn).SetLinger(0)
				_ = conn.Close()
				runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")
			}()

			r, h := newTestController(t)
			h.lang = lang
			h.hosts = []kongproto.HostRecord{{
				ID:        "rec-off",
				HostID:    "host-off",
				Label:     "Studio",
				Endpoints: []string{"https://10.0.0.5:8421"},
			}}
			// Kong on that Mac is down too, so the address is tried directly.
			r.openRelay = func(context.Context, kongproto.HostRecord) (net.Conn, error) {
				return nil, errors.New("kong unreachable")
			}
			st := r.remoteDesktopState()
			st.open = true
			st.gen = r.allocateGen()
			st.recordID = "rec-off"
			st.hostID = "host-off"
			svc := newTestAppleRemoteViewSvc()
			st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
			t.Cleanup(func() { st.teardownLocal() })

			as := st.ensureApple()
			as.addr = ln.Addr().String()
			as.user = "dev"
			as.password = "s3cr3t"
			r.startAppleShareConnect(st, false)
			waitForPhase := func(want remoteDesktopPhase) {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for st.phase != want && time.Now().Before(deadline) {
					time.Sleep(15 * time.Millisecond)
				}
				if st.phase != want {
					t.Fatalf("phase = %v, want %v (err=%q)", st.phase, want, st.errText)
				}
			}
			waitForPhase(remoteDesktopError)
			if want := h.Msg().RemoteDesktopAppleShareNoAnswer(ln.Addr().String()); st.errText != want {
				t.Fatalf("errText = %q, want %q", st.errText, want)
			}

			tt := ui.NewTester(func(c *ui.Context) {
				r.remoteDesktopDialog(c, kit.Colors(true))
			}, 720, 460)
			tt.Frame()
			saveRemoteHostSnapshot(t, tt, "rd-appleshare-no-answer-"+lang)

			if err := tt.Click(h.Msg().RemoteDesktopRetry()); err != nil {
				t.Fatalf("Click Retry: %v", err)
			}
			waitForPhase(remoteDesktopStreaming)
		})
	}
}

func TestAppleShareReconnectsWithoutHighPerformance(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")

	r, h := newTestController(t)
	h.hosts = []kongproto.HostRecord{{ID: "rec-hp", HostID: "host-hp", Label: "Studio", Endpoints: []string{"https://10.0.0.5:8421"}}}
	r.openRelay = relayTo(t, ln.Addr().String(), nil)
	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = "rec-hp"
	st.hostID = "host-hp"
	svc := newTestAppleRemoteViewSvc()
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.addr = ln.Addr().String()
	as.user = "dev"
	as.password = "s3cr3t"
	waitForStream := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for (st.phase != remoteDesktopStreaming || as.session == nil) && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
		}
		if st.phase != remoteDesktopStreaming || as.session == nil {
			t.Fatalf("phase = %v, want streaming (err=%q)", st.phase, st.errText)
		}
	}
	r.startAppleShareConnect(st, false)
	waitForStream()
	first := as.session
	// The size asked for at sign-in counts as sent, or the first layout asks
	// again and the Mac rebuilds the screen it just made.
	if w, h := remoteDesktopVirtualDisplayLogicalSize(1440, 900); as.lastSentW != w || as.lastSentH != h {
		t.Fatalf("sent size = %dx%d, want %dx%d", as.lastSentW, as.lastSentH, w, h)
	}

	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")
	r.handleAppleShareRunEnded(st.gen, first, fmt.Errorf("%w: no UDP video", appleshare.ErrNoHighPerformance))
	if !as.highPerfDisabled {
		t.Fatal("High-Performance still on")
	}
	if want := h.Msg().RemoteDesktopToastAppleShareStandard(); st.softKB.toastText != want {
		t.Fatalf("toast = %q, want %q", st.softKB.toastText, want)
	}
	waitForStream()
	if as.session == first {
		t.Fatal("kept the old connection")
	}
}

func TestAppleShareModeSwitchFallbackUI(t *testing.T) {
	r, h := newTestController(t)
	h.hosts = []kongproto.HostRecord{{
		ID:              "rec-fallback",
		HostID:          "host-fallback",
		Label:           "Fallback Mac",
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32))},
		IrohDirectAddrs: []string{"10.0.0.5:51820"},
	}}

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = "rec-fallback"
	st.hostID = "host-fallback"
	st.label = "Fallback Mac"
	st.phase = remoteDesktopError
	st.errText = "kong server unreachable"
	t.Cleanup(func() { st.teardownLocal() })

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopDialog(c, kit.Colors(false))
	}, 1000, 760)
	tt.Frame()
	if !tt.HasText("Try Apple Screen Sharing") {
		t.Fatal("expected Try Apple Screen Sharing fallback button on error stage")
	}

	if err := tt.Click(h.Msg().RemoteDesktopTryAppleShare()); err != nil {
		t.Fatalf("Click Try Apple Screen Sharing: %v", err)
	}
	tt.Frame()
	if st.phase != remoteDesktopAppleShareAuth {
		t.Fatalf("expected switch to auth prompt when password absent, got phase %v", st.phase)
	}
	if !tt.HasText("Connect via Apple Screen Sharing") {
		t.Fatal("expected Apple Screen Sharing auth stage headline")
	}
	if st.apple.addr != "10.0.0.5:5900" {
		t.Fatalf("expected derived address 10.0.0.5:5900, got %q", st.apple.addr)
	}

	if err := tt.Click(h.Msg().RemoteDesktopSwitchToKong()); err != nil {
		t.Fatalf("Click Switch to Kong Server: %v", err)
	}
	tt.Frame()
	if st.isAppleShare() {
		t.Fatal("expected mode switched back to Kong Server")
	}
}

func TestAppleShareHighPerformanceUIAndFallback(t *testing.T) {
	r, h := newTestController(t)
	h.hosts = []kongproto.HostRecord{{
		ID:     "rec-hp",
		HostID: "host-hp",
		Label:  "Studio HP",
	}}
	svc := newTestAppleRemoteViewSvc()

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = "rec-hp"
	st.hostID = "host-hp"
	st.label = "Studio HP"
	st.phase = remoteDesktopStreaming
	st.svc = svc
	st.surface = fakeRemoteSurface{h: 99}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	t.Cleanup(func() { st.teardownLocal() })

	as := st.ensureApple()
	as.mode = kongproto.RemoteDesktopModeAppleShare
	as.hpStatus = appleshare.HPStatus{
		Active:  true,
		Codec:   appleshare.HPCodecHEVC,
		Width:   3840,
		Height:  2160,
		Stripes: 4,
	}
	st.codec = kongproto.RemoteHostCodec(as.hpStatus.Codec)
	st.decoder.transportName = "appleshare_hp"
	st.decoder.frameW = 3840
	st.decoder.frameH = 2160
	st.decoder.measuredFPS = 60

	if got := r.remoteDesktopRouteSummary(h.Msg()); got != h.Msg().RemoteDesktopRouteAppleShareHP() {
		t.Fatalf("route summary=%q, want %q", got, h.Msg().RemoteDesktopRouteAppleShareHP())
	}
	if got := r.remoteDesktopHUDTransportLabel(); got != "Apple HP" {
		t.Fatalf("HUD label=%q, want Apple HP", got)
	}
	if !st.appleShareSupportsAudio() {
		t.Fatal("expected appleShareSupportsAudio true when HP active")
	}

	_ = svc.DecodeStriped(remoteview.StripedFrame{
		Codec:        "hevc",
		CanvasWidth:  3840,
		CanvasHeight: 2160,
		Stripes:      4,
		Stripe:       0,
		Data:         []byte{0, 0, 0, 1, 0x26, 0x01},
		Keyframe:     true,
		Present:      true,
	})
	_ = svc.DecodeAudioFormat("aac_eld", []byte{1, 2, 3, 4, 5, 6, 7, 8}, 1000)

	svc.mu.Lock()
	if svc.decodedStripe != 1 || svc.audioPackets != 1 || svc.lastAudioCodec != "aac_eld" {
		svc.mu.Unlock()
		t.Fatalf("unexpected svc HP stats: stripe=%d audio=%d codec=%q", svc.decodedStripe, svc.audioPackets, svc.lastAudioCodec)
	}
	svc.mu.Unlock()

	r.remoteDesktopToggleAudio()
	svc.mu.Lock()
	audioOn := svc.audioEnabled
	svc.mu.Unlock()
	if !audioOn {
		t.Fatal("expected SetAudioEnabled(true) after toggling audio on in Apple HP")
	}

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopDialog(c, kit.Colors(false))
	}, 1100, 760)
	tt.Frame()
	if !tt.HasText("HEVC 60fps") {
		t.Fatal("expected top pill to show HEVC 60fps in Apple HP")
	}
}

// relayTo stands in for Kong on the Mac: each call runs the real relay
// toward target and counts itself in calls.
func relayTo(t *testing.T, target string, calls *atomic.Int32) func(context.Context, kongproto.HostRecord) (net.Conn, error) {
	t.Helper()
	return func(context.Context, kongproto.HostRecord) (net.Conn, error) {
		if calls != nil {
			calls.Add(1)
		}
		viewer, mac := net.Pipe()
		go func() {
			_ = appleshare.ServeRelay(mac, appleshare.RelayPorts{Target: target, AudioPort: freeLoopbackUDPPort(t), VideoPort: freeLoopbackUDPPort(t)})
		}()
		return viewer, nil
	}
}

func freeLoopbackUDPPort(t *testing.T) int {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Error(err)
		return 0
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func waitRDPhase(t *testing.T, st *remoteDesktopState, want remoteDesktopPhase) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st.phase == want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for phase %v, got %v (err=%q)", want, st.phase, st.errText)
}

func TestAppleShareAutoSelectPrefersSavedSignIn(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "s3cr3t", nil, "")

	r, h := newTestController(t)
	rec := kongproto.HostRecord{
		ID:                "rec-auto-1",
		HostID:            "host-auto-1",
		Label:             "Auto Mac",
		Endpoints:         []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32))},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
		AppleShareUser:    "dev",
	}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = relayTo(t, ln.Addr().String(), nil)
	_ = h.SaveAppleSharePassword("host-auto-1:dev", "s3cr3t")

	svc := newTestAppleRemoteViewSvc()
	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }
	t.Cleanup(func() { st.teardownLocal() })

	r.startRemoteDesktopAutoConnect(st, rec)
	select {
	case <-svc.presentCh:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for auto-selected Apple Screen Sharing frame")
	}
	if !st.isAppleShare() {
		t.Fatal("expected Auto mode to activate Apple Screen Sharing")
	}
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("preferredMode=%q, want auto", got)
	}
	if got := h.hosts[0].RemoteDesktopMode; got != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("persisted RemoteDesktopMode=%q, want auto", got)
	}
}

func TestAppleShareAutoSelectFallsBackToKongWhenScreenSharingIsOff(t *testing.T) {
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	r, h := newTestController(t)
	// On a phone the Kong path, lacking a token, stops at once at pairing,
	// which marks the fallback.
	h.desktop = false
	rec := kongproto.HostRecord{
		ID:                "rec-auto-unreach",
		HostID:            "host-auto-unreach",
		Label:             "Unreachable Mac",
		Endpoints:         []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32))},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
		AppleShareUser:    "dev",
	}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = relayTo(t, deadAddr, nil)
	_ = h.SaveAppleSharePassword("host-auto-unreach:dev", "s3cr3t")

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.phase = remoteDesktopConnecting
	t.Cleanup(func() { st.teardownLocal() })

	r.startRemoteDesktopAutoConnect(st, rec)
	waitRDPhase(t, st, remoteDesktopNeedsPairing)
	if st.isAppleShare() {
		t.Fatal("expected Auto mode to fall back to Kong when Screen Sharing is off")
	}
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("preferredMode=%q, want auto", got)
	}
	if got := h.AppleSharePassword("host-auto-unreach:dev"); got != "s3cr3t" {
		t.Fatalf("Screen Sharing being off must keep the keychain password, got %q", got)
	}
}

func TestAppleShareAutoSelectFallsBackToKongOnAuthFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go runFakeLoopbackAppleServer(t, ln, "dev", "right-pass", nil, "")

	r, h := newTestController(t)
	// On a phone the Kong path, lacking a token, stops at once at pairing,
	// which marks the fallback.
	h.desktop = false
	rec := kongproto.HostRecord{
		ID:                "rec-auto-auth",
		HostID:            "host-auto-auth",
		Label:             "Auth Fallback Mac",
		Endpoints:         []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32))},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
		AppleShareUser:    "dev",
	}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = relayTo(t, ln.Addr().String(), nil)
	_ = h.SaveAppleSharePassword("host-auto-auth:dev", "wrong-pass")

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.phase = remoteDesktopConnecting
	t.Cleanup(func() { st.teardownLocal() })

	r.startRemoteDesktopAutoConnect(st, rec)
	waitRDPhase(t, st, remoteDesktopNeedsPairing)
	if st.isAppleShare() {
		t.Fatal("expected Auto mode to fall back to Kong after Apple auth failure")
	}
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("preferredMode=%q, want auto", got)
	}
	if got := h.AppleSharePassword("host-auto-auth:dev"); got != "" {
		t.Fatalf("expected stale keychain password removed on fallback, got %q", got)
	}
}

func TestAppleShareAutoSelectZeroOverheadWithoutCredsAndUISwitch(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var probeHits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			probeHits.Add(1)
			_ = c.Close()
		}
	}()

	r, h := newTestController(t)
	// On a phone the Kong path, lacking a token, stops at once at pairing,
	// which marks the fallback.
	h.desktop = false
	rec := kongproto.HostRecord{
		ID:                "rec-auto-nocred",
		HostID:            "host-auto-nocred",
		Label:             "No Cred Mac",
		Endpoints:         []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("4e", 32))},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
		AppleShareUser:    "dev",
	}
	h.hosts = []kongproto.HostRecord{rec}
	r.openRelay = relayTo(t, ln.Addr().String(), &probeHits)

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.recordID = rec.ID
	st.hostID = rec.HostID
	st.phase = remoteDesktopConnecting
	t.Cleanup(func() { st.teardownLocal() })

	r.startRemoteDesktopAutoConnect(st, rec)
	if st.isAppleShare() || st.apple.connecting || st.apple.cancel != nil {
		t.Fatalf("expected immediate 0ms Kong path without saved password, got mode=%q connecting=%v", st.apple.mode, st.apple.connecting)
	}
	waitRDPhase(t, st, remoteDesktopNeedsPairing)
	if probeHits.Load() != 0 {
		t.Fatalf("expected no Apple Screen Sharing attempt without saved creds, got %d", probeHits.Load())
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			r.renderRDConnectionModeSwitch(c, remoteDesktopChrome(kit.Colors(false)), h.Msg(), st, false)
		})
	}, 420, 120)
	tt.Frame()
	tx := h.Msg()
	for _, want := range []string{tx.RemoteDesktopConnModeAuto(), tx.RemoteDesktopConnModeKong(), tx.RemoteDesktopConnModeAppleShare()} {
		if !tt.HasText(want) {
			t.Fatalf("missing mode switch segment %q", want)
		}
	}
	if err := tt.Click(tx.RemoteDesktopConnModeAppleShare()); err != nil {
		t.Fatalf("Click Apple Share: %v", err)
	}
	tt.Frame()
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeAppleShare || st.phase != remoteDesktopAppleShareAuth {
		t.Fatalf("after clicking Apple: pref=%q phase=%v", got, st.phase)
	}
	if err := tt.Click(tx.RemoteDesktopConnModeKong()); err != nil {
		t.Fatalf("Click Kong: %v", err)
	}
	tt.Frame()
	waitRDPhase(t, st, remoteDesktopNeedsPairing)
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeKong || st.isAppleShare() {
		t.Fatalf("after clicking Kong: pref=%q apple=%v", got, st.isAppleShare())
	}
	if err := tt.Click(tx.RemoteDesktopConnModeAuto()); err != nil {
		t.Fatalf("Click Auto: %v", err)
	}
	tt.Frame()
	waitRDPhase(t, st, remoteDesktopNeedsPairing)
	if got := st.applePreferredMode(); got != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("after clicking Auto: pref=%q, want auto", got)
	}
}
