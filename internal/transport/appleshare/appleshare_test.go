package appleshare

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// bufferConn is a net.Conn over in-memory buffers for protocol tests.
type bufferConn struct {
	r bytes.Reader
	w bytes.Buffer
}

func newBufferConn(input []byte) *bufferConn {
	c := &bufferConn{}
	c.r.Reset(input)
	return c
}

func (c *bufferConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *bufferConn) Write(p []byte) (int, error) { return c.w.Write(p) }
func (c *bufferConn) Close() error                { return nil }
func (c *bufferConn) LocalAddr() net.Addr         { return testAddr{} }
func (c *bufferConn) RemoteAddr() net.Addr        { return testAddr{} }
func (c *bufferConn) SetDeadline(time.Time) error { return nil }
func (c *bufferConn) SetReadDeadline(time.Time) error {
	return nil
}
func (c *bufferConn) SetWriteDeadline(time.Time) error { return nil }

type testAddr struct{}

func (testAddr) Network() string { return "test" }
func (testAddr) String() string  { return "test" }

func TestViewerInfoMatchesNativeClient(t *testing.T) {
	msg := viewerInfo()
	if len(msg) != 66 {
		t.Fatalf("viewer info length = %d, want 66", len(msg))
	}
	if msg[0] != 0x21 || msg[1] != 0 {
		t.Fatalf("header = %#x %#x", msg[0], msg[1])
	}
	if got := binary.BigEndian.Uint16(msg[2:4]); got != 62 {
		t.Fatalf("body length = %d, want 62", got)
	}
	wantCaps := map[int]byte{0: 0xB0, 2: 0x0C, 3: 0x03, 4: 0x90, 10: 0x40}
	caps := msg[34:66]
	for i, want := range wantCaps {
		if caps[i] != want {
			t.Fatalf("caps[%d] = %#x, want %#x", i, caps[i], want)
		}
	}
}

func TestSetDisplayConfigurationLayout(t *testing.T) {
	msg := setDisplayConfiguration("Kong", 1600, 1052, 2)
	if len(msg) != 196 {
		t.Fatalf("message length = %d, want 196", len(msg))
	}
	if msg[0] != 29 || msg[1] != 0 {
		t.Fatalf("header = %#x %#x", msg[0], msg[1])
	}
	if got := binary.BigEndian.Uint16(msg[2:4]); got != 192 {
		t.Fatalf("message_size = %d, want 192", got)
	}
	desc := msg[12:]
	if got := binary.BigEndian.Uint16(desc[0:2]); got != 184 {
		t.Fatalf("descriptor size = %d", got)
	}
	if got := binary.BigEndian.Uint32(desc[0x7a:]); got != 1 {
		t.Fatalf("display flags = %d, want 1", got)
	}
	if got := binary.BigEndian.Uint32(desc[0x7e:]); got != 4 {
		t.Fatalf("display type = %d, want 4", got)
	}
	mode := desc[0x9c:]
	if got := binary.BigEndian.Uint32(mode[0:]); got != 3200 {
		t.Fatalf("backing width = %d, want 3200", got)
	}
	if got := binary.BigEndian.Uint32(mode[8:]); got != 1600 {
		t.Fatalf("scaled width = %d, want 1600", got)
	}
	if got := binary.BigEndian.Uint64(mode[16:]); got != 0x404E000000000000 {
		t.Fatalf("refresh bits = %#x", got)
	}
}

func TestSecureLayerRoundTripAndTamper(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 16)
	iv := bytes.Repeat([]byte{9}, 16)
	sender, err := newSecureLayer(key, iv)
	if err != nil {
		t.Fatal(err)
	}
	conn := &bufferConn{}
	w := newWire(conn)
	w.secure = sender
	for _, msg := range [][]byte{{1, 2, 3}, bytes.Repeat([]byte{4}, 300), {5}} {
		if err := w.writeMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	wireBytes := conn.w.Bytes()
	receiverWire := newWire(newBufferConn(wireBytes))
	receiver, err := newSecureLayer(key, iv)
	if err != nil {
		t.Fatal(err)
	}
	receiverWire.secure = receiver
	for _, want := range [][]byte{{1, 2, 3}, bytes.Repeat([]byte{4}, 300), {5}} {
		got := make([]byte, len(want))
		if err := receiverWire.readFull(got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("message = %v, want %v", got, want)
		}
	}

	// Flip one ciphertext byte and expect an integrity failure.
	tampered := append([]byte(nil), wireBytes...)
	tampered[10] ^= 0xFF
	badWire := newWire(newBufferConn(tampered))
	bad, _ := newSecureLayer(key, iv)
	badWire.secure = bad
	buf := make([]byte, 3)
	if err := badWire.readFull(buf); err == nil {
		t.Fatal("tampered record accepted")
	}
}

func TestRekeyRotatesKeyAndIv(t *testing.T) {
	wrap := bytes.Repeat([]byte{3}, 16)
	nextKey := bytes.Repeat([]byte{5}, 16)
	nextIV := bytes.Repeat([]byte{6}, 16)
	block, err := aes.NewCipher(wrap)
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 36)
	binary.BigEndian.PutUint32(payload[0:4], 1)
	block.Encrypt(payload[4:20], nextKey)
	block.Encrypt(payload[20:36], nextIV)

	key, iv, err := unwrapRekey(wrap, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, nextKey) || !bytes.Equal(iv, nextIV) {
		t.Fatal("rekey payload did not unwrap to the expected key and IV")
	}
}

func TestHextileSolidAndSubrect(t *testing.T) {
	// One 16x16 tile: background specified, no subrects.
	img := newFrame(16, 16)
	input := []byte{2, 0x11, 0x22, 0x33, 0x00}
	if err := readHextile(newWire(newBufferConn(input)), img, 0, 0, 16, 16); err != nil {
		t.Fatal(err)
	}
	if got := img.Pix[0:4]; !bytes.Equal(got, []byte{0x11, 0x22, 0x33, 0xFF}) {
		t.Fatalf("pixel = %v", got)
	}
}

func TestCopyRectOverlapping(t *testing.T) {
	img := newFrame(4, 1)
	for x := 0; x < 4; x++ {
		setPixel(img, x, 0, byte(x), 0, 0)
	}
	if err := copyRect(img, 1, 0, 3, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 1, 2}
	for x := 0; x < 4; x++ {
		if img.Pix[x*4] != want[x] {
			t.Fatalf("x=%d value=%d want=%d", x, img.Pix[x*4], want[x])
		}
	}
}

func TestZRLESolidTile(t *testing.T) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	// subencoding 1 (solid) plus one three-byte pixel.
	if _, err := zw.Write([]byte{1, 0xAA, 0xBB, 0xCC}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var frame []byte
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(compressed.Len()))
	frame = append(frame, lenBuf[:]...)
	frame = append(frame, compressed.Bytes()...)

	conn := newBufferConn(frame)
	w := newWire(conn)
	z := &zlibStream{src: w}
	img := newFrame(8, 8)
	if err := readZRLE(z, img, 0, 0, 8, 8); err != nil {
		t.Fatal(err)
	}
	z.close()
	want := []byte{0xAA, 0xBB, 0xCC, 0xFF}
	for i := 0; i < 8*8; i++ {
		if got := img.Pix[i*4 : i*4+4]; !bytes.Equal(got, want) {
			t.Fatalf("pixel %d = %v", i, got)
		}
	}
}

func TestZRLEPaletteRLE(t *testing.T) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	// subencoding 130 = palette RLE with two colours, red and green. 0x80 is a
	// run of index 0, and its length byte 0 means one pixel.
	payload := []byte{130, 0xFF, 0x00, 0x00, 0x00, 0xFF, 0x00, 0x80, 0x00}
	if _, err := zw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var frame []byte
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(compressed.Len()))
	frame = append(frame, lenBuf[:]...)
	frame = append(frame, compressed.Bytes()...)

	w := newWire(newBufferConn(frame))
	z := &zlibStream{src: w}
	img := newFrame(1, 1)
	if err := readZRLE(z, img, 0, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	z.close()
	if got := img.Pix[0:4]; !bytes.Equal(got, []byte{0xFF, 0, 0, 0xFF}) {
		t.Fatalf("pixel = %v", got)
	}
}

func TestReadRawRectangle(t *testing.T) {
	src := bytes.NewReader([]byte{1, 2, 3, 0, 4, 5, 6, 0})
	read := func(b []byte) error { _, err := io.ReadFull(src, b); return err }
	img := newFrame(2, 1)
	if err := readRawRows(read, img, 0, 0, 2, 1); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Pix[0:4], []byte{1, 2, 3, 0xFF}) || !bytes.Equal(img.Pix[4:8], []byte{4, 5, 6, 0xFF}) {
		t.Fatalf("pixels = %v", img.Pix[:8])
	}
}

func buildTestPasteboardArchive(uti, text string) []byte {
	var raw bytes.Buffer
	writeU32 := func(v uint32) {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		raw.Write(b[:])
	}
	writeU32(1) // item_count
	writeU32(uint32(len(uti)))
	raw.WriteString(uti)
	writeU32(0) // reserved
	writeU32(0) // alias_count
	writeU32(uint32(len(text)))
	raw.WriteString(text)

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	_, _ = zw.Write(raw.Bytes())
	_ = zw.Close()

	var msg bytes.Buffer
	msg.Write([]byte{serverMsgAppleClipboard, 0, 0, 0})
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[4:8], uint32(raw.Len()))
	binary.BigEndian.PutUint32(hdr[8:12], uint32(comp.Len()))
	msg.Write(hdr[:])
	msg.Write(comp.Bytes())
	return msg.Bytes()
}

func TestAppleStatusClipboardAndMetadataBurst(t *testing.T) {
	var wireBuf bytes.Buffer
	// 1. Heartbeat 0x14 cmd=12
	wireBuf.Write([]byte{serverMsgAppleStatus, 0, 0, 4, 0, 1, 0, 12})
	// 2. Heartbeat 0x14 cmd=4
	wireBuf.Write([]byte{serverMsgAppleStatus, 0, 0, 4, 0, 1, 0, 4})
	// 3. Apple 0x1f clipboard archive
	wireBuf.Write(buildTestPasteboardArchive("public.utf8-plain-text", "hello apple clipboard"))
	// 4. Metadata burst in FramebufferUpdate: 0x453, 0x455, 0x456, 0x450, 0x451, plus Raw 1x1 pixel
	var fb bytes.Buffer
	fb.Write([]byte{serverMsgFramebufferUpdate, 0})
	var cnt [2]byte
	binary.BigEndian.PutUint16(cnt[:], 6)
	fb.Write(cnt[:])
	writeRectHdr := func(x, y, w, h uint16, enc int32) {
		var r [12]byte
		binary.BigEndian.PutUint16(r[0:2], x)
		binary.BigEndian.PutUint16(r[2:4], y)
		binary.BigEndian.PutUint16(r[4:6], w)
		binary.BigEndian.PutUint16(r[6:8], h)
		binary.BigEndian.PutUint32(r[8:12], uint32(enc))
		fb.Write(r[:])
	}
	writeU16Payload := func(enc Encoding, payload []byte) {
		writeRectHdr(0, 0, 0, 0, int32(enc))
		var ln [2]byte
		binary.BigEndian.PutUint16(ln[:], uint16(len(payload)))
		fb.Write(ln[:])
		fb.Write(payload)
	}
	writeU16Payload(EncodingAppleVendorKeysyms, make([]byte, 20))
	writeU16Payload(EncodingAppleKeyboardSource, []byte("com.apple.keylayout.ABC"))
	writeU16Payload(EncodingAppleDeviceInfo, make([]byte, 12))
	writeRectHdr(0, 0, 16, 16, int32(EncodingAppleCursor))
	fb.Write([]byte{0, 0, 0x03, 0xe8, 0, 0, 0, 3, 1, 2, 3})
	writeRectHdr(0, 0, 2, 2, int32(EncodingAppleDisplayLayout))
	fb.Write([]byte{0, 4, 0, 5, 0, 0})
	writeRectHdr(0, 0, 2, 2, int32(EncodingRaw))
	fb.Write([]byte{1, 2, 3, 0, 4, 5, 6, 0, 7, 8, 9, 0, 10, 11, 12, 0})
	wireBuf.Write(fb.Bytes())
	// 5. Session ended by host: 0x14 cmd=1
	wireBuf.Write([]byte{serverMsgAppleStatus, 0, 0, 4, 0, 1, 0, 1})

	conn := newBufferConn(wireBuf.Bytes())
	s := &Session{w: newWire(conn), version: 889, fb: newFrame(2, 2), done: make(chan struct{})}
	var gotClip string
	s.OnClipboard(func(txt string) { gotClip = txt })
	var gotFrames int
	s.OnFrame(func() { gotFrames++ })

	for i := 0; i < 4; i++ {
		if err := s.readMessage(); err != nil {
			t.Fatalf("readMessage %d: %v", i, err)
		}
	}
	if err := s.readMessage(); !errors.Is(err, ErrEndedByHost) {
		t.Fatalf("final readMessage err = %v, want ErrEndedByHost", err)
	}
	if gotClip != "hello apple clipboard" {
		t.Fatalf("clipboard = %q, want hello apple clipboard", gotClip)
	}
	if gotFrames != 1 {
		t.Fatalf("frames = %d, want 1", gotFrames)
	}
	w, h, pix := s.CopyFrame(nil)
	if w != 2 || h != 2 || !bytes.Equal(pix[:4], []byte{1, 2, 3, 0xFF}) {
		t.Fatalf("CopyFrame = %dx%d px0=%v", w, h, pix[:min(4, len(pix))])
	}
}

func TestAppleEncryptedKeyRekeyAndScroll(t *testing.T) {
	conn := &bufferConn{}
	initKey := bytes.Repeat([]byte{0x11}, 16)
	initIV := bytes.Repeat([]byte{0x22}, 16)
	w := newWire(conn)
	if err := w.activateSecure(initKey, initIV); err != nil {
		t.Fatal(err)
	}
	s := &Session{w: w, version: 889, fb: newFrame(100, 100), done: make(chan struct{})}

	if err := s.SendAppleKey('a', 0, false, true); err != nil {
		t.Fatal(err)
	}
	nextKey := bytes.Repeat([]byte{0x33}, 16)
	nextIV := bytes.Repeat([]byte{0x44}, 16)
	blk, _ := aes.NewCipher(initKey)
	rekeyPayload := make([]byte, 36)
	blk.Encrypt(rekeyPayload[4:20], nextKey)
	blk.Encrypt(rekeyPayload[20:36], nextIV)
	if err := w.rekey(rekeyPayload); err != nil {
		t.Fatal(err)
	}
	if err := s.SendAppleKey('b', 11, true, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SendScroll(10, 20, 1, 0, -1); err != nil {
		t.Fatal(err)
	}

	rw := newWire(newBufferConn(conn.w.Bytes()))
	recvLayer, _ := newSecureLayer(initKey, initIV)
	rw.secure = recvLayer
	dec1, _ := aes.NewCipher(initKey)
	msg1, err := rw.readBytes(26)
	if err != nil {
		t.Fatal(err)
	}
	var p1 [16]byte
	dec1.Decrypt(p1[:], msg1[10:26])
	if msg1[0] != msgAppleKeyEvent || p1[0] != 0xff || p1[1] != 1 || binary.BigEndian.Uint32(p1[2:6]) != 'a' {
		t.Fatalf("msg1 decoded unexpected: type=%#x plain=%x", msg1[0], p1)
	}

	_ = recvLayer.rekey(rekeyPayload)
	dec2, _ := aes.NewCipher(nextKey)
	msg2, err := rw.readBytes(26)
	if err != nil {
		t.Fatal(err)
	}
	var p2 [16]byte
	dec2.Decrypt(p2[:], msg2[10:26])
	if msg2[9] != 1 || binary.BigEndian.Uint16(p2[14:16]) != 11 {
		t.Fatalf("msg2 decoded unexpected: flags=%d keycode=%d", msg2[9], binary.BigEndian.Uint16(p2[14:16]))
	}

	press, _ := rw.readBytes(6)
	release, _ := rw.readBytes(6)
	if press[0] != msgPointerEvent || press[1] != (1|(1<<4)) || release[1] != 1 {
		t.Fatalf("scroll press=%x release=%x", press, release)
	}
}

var _ io.Reader = (*bufferConn)(nil)
