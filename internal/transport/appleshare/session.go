package appleshare

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Session is one Apple Screen Sharing connection.
type Session struct {
	w       *wire
	opts    Options
	info    ServerInfo
	version int

	fbMu sync.RWMutex
	fb   *image.RGBA
	zr   zlibStream

	onFrame       func()
	onClipboard   func(string)
	onVideoStripe func(HPStripeFrame)
	onAudio       func(HPAudioPacket)
	onHPStatus    func(HPStatus)

	hp    *hpController
	relay *relayConn // set when Kong on the Mac carries the session

	display  lastDisplay   // the virtual display last asked for
	pictures atomic.Uint64 // framebuffer updates drawn

	closeOnce sync.Once
	done      chan struct{}
	errMu     sync.Mutex
	err       error
}

// Dial connects, authenticates, negotiates the Apple prelude, and returns a
// session ready for Run. ctx bounds the whole exchange.
func Dial(ctx context.Context, opts Options) (*Session, error) {
	var conn net.Conn
	var err error
	if opts.Relay != nil {
		conn, err = opts.Relay(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRelayUnavailable, err)
		}
	} else if conn, err = connect(ctx, opts.Addr); err != nil {
		return nil, err
	}
	// Reads do not watch ctx, so closing the connection is what ends them.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	s, err := openOn(conn, opts)
	if !stop() {
		if s != nil {
			_ = s.Close()
		}
		if errors.Is(err, ErrNoAnswer) {
			return nil, fmt.Errorf("%w: %w", ErrNoAnswer, ctx.Err())
		}
		return nil, fmt.Errorf("appleshare: connect: %w", ctx.Err())
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

// openOn waits for a relay to be ready when the session goes through one,
// then opens the session on conn.
func openOn(conn net.Conn, opts Options) (*Session, error) {
	if opts.Relay == nil {
		return open(newWire(conn), opts)
	}
	rc, err := openRelay(conn)
	if err != nil {
		return nil, err
	}
	return open(newWire(rc), opts)
}

// open signs in on a fresh connection and starts the screen session. The caller
// closes the connection if it fails.
func open(w *wire, opts Options) (*Session, error) {
	info, wrapKey, version, err := handshake(w, opts)
	if err != nil {
		return nil, err
	}
	if len(wrapKey) == 16 {
		if err := w.setKey(wrapKey); err != nil {
			return nil, err
		}
	}
	s := &Session{w: w, opts: opts, info: info, version: version, done: make(chan struct{})}
	s.relay, _ = w.conn.(*relayConn)
	s.fb = newFrame(info.Width, info.Height)
	s.zr.src = w
	if opts.HighPerformance && version >= 889 {
		s.hp = newHPController(s)
	}
	if err := s.start(wrapKey); err != nil {
		if s.hp != nil {
			s.hp.close()
		}
		return nil, err
	}
	return s, nil
}

func (s *Session) start(wrapKey []byte) error {
	if s.version >= 889 && len(wrapKey) == 16 {
		if err := s.w.writeMessage(viewerInfo()); err != nil {
			return fmt.Errorf("appleshare: write ViewerInfo: %w", err)
		}
		if err := s.w.writeMessage(setEncryptionStart()); err != nil {
			return fmt.Errorf("appleshare: start encryption: %w", err)
		}
		key, iv, err := s.waitForRekey(wrapKey)
		if err != nil {
			return err
		}
		if err := s.w.writeMessage(setEncryptionStop()); err != nil {
			return fmt.Errorf("appleshare: confirm encryption: %w", err)
		}
		if err := s.w.activateSecure(key, iv); err != nil {
			return err
		}
		s.opts.log("screen sharing record layer active")
	}
	if err := s.w.writeMessage(setPixelFormatMessage()); err != nil {
		return fmt.Errorf("appleshare: SetPixelFormat: %w", err)
	}
	if s.opts.ViewWidth > 0 && s.opts.ViewHeight > 0 {
		msg := setDisplayConfiguration("Kong", s.opts.ViewWidth, s.opts.ViewHeight, s.opts.Scale)
		if err := s.w.writeMessage(msg); err != nil {
			return fmt.Errorf("appleshare: SetDisplayConfiguration: %w", err)
		}
		s.rememberDisplay("Kong", s.opts.ViewWidth, s.opts.ViewHeight, s.opts.Scale)
	}
	encodings := s.opts.Encodings
	if len(encodings) == 0 {
		if s.hp != nil {
			encodings = []Encoding{
				EncodingAppleMediaAnnounce,
				EncodingZRLE, EncodingZLIB, EncodingHextile, EncodingCopyRect, EncodingRaw, EncodingDesktopSize,
				EncodingAppleCursor, EncodingAppleDisplayLayout, EncodingAppleVendorKeysyms, EncodingAppleKeyboardSource, EncodingAppleDeviceInfo,
			}
		} else {
			encodings = []Encoding{EncodingZRLE, EncodingZLIB, EncodingHextile, EncodingCopyRect, EncodingRaw, EncodingDesktopSize, EncodingAppleDisplayLayout}
		}
	}
	if err := s.w.writeMessage(setEncodingsMessage(encodings)); err != nil {
		return fmt.Errorf("appleshare: SetEncodings: %w", err)
	}
	width, height := s.size()
	if s.version >= 889 && s.hp != nil {
		if err := s.w.writeMessage(autoFramebufferUpdateMessage(0, 0, width, height)); err != nil {
			return fmt.Errorf("appleshare: AutoFramebufferUpdate: %w", err)
		}
	}
	return s.w.writeMessage(framebufferUpdateRequest(false, 0, 0, width, height))
}

func (s *Session) waitForRekey(wrapKey []byte) ([]byte, []byte, error) {
	deadline := time.Now().Add(12 * time.Second)
	_ = s.w.conn.SetReadDeadline(deadline)
	defer func() { _ = s.w.conn.SetReadDeadline(time.Time{}) }()
	for {
		msgType, err := s.w.readU8()
		if err != nil {
			return nil, nil, fmtShortRead("rekey", err)
		}
		switch msgType {
		case serverMsgBell:
		case serverMsgColourMap:
			if err := skipColourMap(s.w); err != nil {
				return nil, nil, err
			}
		case serverMsgCutText:
			text, err := readCutText(s.w)
			if err != nil {
				return nil, nil, err
			}
			s.deliverClipboard(text)
		case serverMsgAppleStatus:
			cmd, err := readAppleMiscStatus(s.w)
			if err != nil {
				return nil, nil, err
			}
			if cmd == 1 {
				return nil, nil, ErrEndedByHost
			}
			s.opts.log(fmt.Sprintf("status %d before rekey", cmd))
		case serverMsgFramebufferUpdate:
			payload, rekey, err := readRekeyUpdate(s.w)
			if err != nil {
				return nil, nil, err
			}
			if rekey {
				return unwrapRekey(wrapKey, payload)
			}
		default:
			return nil, nil, fmt.Errorf("appleshare: unexpected message 0x%02x before rekey", msgType)
		}
	}
}

// readRekeyUpdate parses a cleartext FramebufferUpdate looking for the 0x44f
// rekey rectangle. Other rectangles are rejected because the session has not
// negotiated encodings yet.
func readRekeyUpdate(w *wire) (payload []byte, rekey bool, err error) {
	if err := skip(w, 1); err != nil {
		return nil, false, err
	}
	count, err := w.readU16()
	if err != nil {
		return nil, false, err
	}
	for i := 0; i < int(count); i++ {
		if err := skip(w, 8); err != nil {
			return nil, false, err
		}
		enc, err := w.readU32()
		if err != nil {
			return nil, false, err
		}
		if Encoding(int32(enc)) != EncodingAppleRekey {
			return nil, false, fmt.Errorf("appleshare: unexpected prelude encoding %d", int32(enc))
		}
		body, err := w.readBytes(36)
		if err != nil {
			return nil, false, err
		}
		return body, true, nil
	}
	return nil, false, nil
}

// Run reads server messages until the connection closes. It blocks.
func (s *Session) Run(ctx context.Context) error {
	defer s.Close()
	// The zlib reader is only touched by the goroutine reading frames, so it
	// is closed here instead of in Close, which may run concurrently from the
	// UI and would race with an in-flight compressed rectangle.
	defer s.zr.close()
	if s.opts.ViewWidth > 0 && s.opts.ViewHeight > 0 && s.version >= 889 {
		go s.reviveBlackDisplay()
	}
	for {
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}
		if err := s.readMessage(); err != nil {
			if s.isClosed() {
				return nil
			}
			if cause := s.Err(); cause != nil {
				return cause // why the connection was closed
			}
			s.setErr(err)
			return err
		}
	}
}

func (s *Session) readMessage() error {
	msgType, err := s.w.readU8()
	if err != nil {
		return err
	}
	switch msgType {
	case serverMsgFramebufferUpdate:
		return s.readFramebufferUpdate()
	case serverMsgBell:
		return nil
	case serverMsgColourMap:
		return skipColourMap(s.w)
	case serverMsgCutText:
		text, err := readCutText(s.w)
		if err != nil {
			return err
		}
		s.deliverClipboard(text)
		return nil
	case serverMsgAppleStatus:
		cmd, err := readAppleMiscStatus(s.w)
		if err != nil {
			return err
		}
		switch cmd {
		case 1:
			return ErrEndedByHost
		case 2:
			_ = s.RequestClipboard()
		case 6:
			if s.hp != nil && s.hp.isActive() {
				s.hp.requestKeyframe()
			}
		}
		return nil
	case serverMsgAppleClipboard:
		text, err := readAppleClipboardArchive(s.w)
		if err != nil {
			return err
		}
		s.deliverClipboard(text)
		return nil
	default:
		return fmt.Errorf("appleshare: unsupported server message 0x%02x", msgType)
	}
}

func (s *Session) readFramebufferUpdate() error {
	if err := skip(s.w, 1); err != nil {
		return err
	}
	count, err := s.w.readU16()
	if err != nil {
		return err
	}
	// Ask for the next update before decoding this one, so the Mac captures
	// and encodes it meanwhile. macOS serves one request at a time and pushes
	// nothing by itself without High Performance, so this is the overlap left.
	fw, fh := s.size()
	streaming := s.hp == nil || !s.hp.isActive()
	if streaming {
		if err := s.w.writeMessage(framebufferUpdateRequest(true, 0, 0, fw, fh)); err != nil {
			return err
		}
	}
	painted := false
	needFullRefresh := false
	needReArmAuto := false
	for i := 0; i < int(count); i++ {
		x, y, w, h, enc, err := readRectHeader(s.w)
		if err != nil {
			return err
		}
		switch Encoding(enc) {
		case EncodingDesktopSize:
			s.resize(w, h)
			needFullRefresh = true
			continue
		case EncodingCursor:
			if err := skipCursor(s.w, w, h); err != nil {
				return err
			}
			continue
		case EncodingAppleRekey:
			body, err := s.w.readBytes(36)
			if err != nil {
				return err
			}
			if err := s.w.rekey(body); err != nil {
				return err
			}
			continue
		case EncodingAppleCursor:
			if err := skipAppleCursorUpdate(s.w); err != nil {
				return err
			}
			continue
		case EncodingAppleDisplayLayout:
			payload, err := skipU16LenPayload(s.w, 65535)
			if err != nil {
				return err
			}
			prevW, prevH := s.size()
			bw, bh := w, h
			if len(payload) >= 10 {
				if pw := int(binary.BigEndian.Uint16(payload[6:8])); pw > 0 {
					bw = pw
				}
				if ph := int(binary.BigEndian.Uint16(payload[8:10])); ph > 0 {
					bh = ph
				}
			}
			if bw > 0 && bh > 0 {
				s.resize(bw, bh)
			}
			if (bw != prevW || bh != prevH) && s.hp != nil {
				s.hp.markDisplayLayoutChanged()
			}
			needFullRefresh = true
			needReArmAuto = true
			continue
		case EncodingAppleMediaAnnounce:
			payload, err := skipU16LenPayload(s.w, 65535)
			if err != nil {
				return err
			}
			if s.hp != nil {
				s.hp.handleMediaMessage(payload)
			}
			continue
		case EncodingAppleDeviceInfo:
			if _, err := skipU16LenPayload(s.w, 65535); err != nil {
				return err
			}
			if s.hp != nil {
				s.hp.onServerOffersHP()
			}
			continue
		case EncodingAppleVendorKeysyms, EncodingAppleKeyboardSource:
			if _, err := skipU16LenPayload(s.w, 65535); err != nil {
				return err
			}
			continue
		}
		s.fbMu.Lock()
		err = s.readRect(x, y, w, h, Encoding(enc))
		s.fbMu.Unlock()
		if err != nil {
			return err
		}
		painted = true
	}
	if painted {
		s.notifyFrame()
	}
	fw, fh = s.size()
	if needReArmAuto && s.version >= 889 {
		_ = s.w.writeMessage(autoFramebufferUpdateMessage(0, 0, fw, fh))
	}
	if !streaming || !needFullRefresh {
		return nil
	}
	// The screen changed size, so the request sent above names the old area.
	return s.w.writeMessage(framebufferUpdateRequest(false, 0, 0, fw, fh))
}

func (s *Session) readRect(x, y, w, h int, enc Encoding) error {
	switch enc {
	case EncodingRaw:
		return readRawRows(s.w.readFull, s.fb, x, y, w, h)
	case EncodingCopyRect:
		sx, err := s.w.readU16()
		if err != nil {
			return err
		}
		sy, err := s.w.readU16()
		if err != nil {
			return err
		}
		return copyRect(s.fb, x, y, w, h, int(sx), int(sy))
	case EncodingHextile:
		return readHextile(s.w, s.fb, x, y, w, h)
	case EncodingZRLE:
		return readZRLE(&s.zr, s.fb, x, y, w, h)
	case EncodingZLIB:
		return readZlibRaw(&s.zr, s.fb, x, y, w, h)
	default:
		return fmt.Errorf("appleshare: unsupported encoding %d", int32(enc))
	}
}

func (s *Session) resize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	s.fbMu.Lock()
	defer s.fbMu.Unlock()
	if s.fb != nil && s.fb.Rect.Dx() == w && s.fb.Rect.Dy() == h {
		return
	}
	s.fb = newFrame(w, h)
}

func readRectHeader(w *wire) (x, y, width, height int, enc int32, err error) {
	var b [12]byte
	if err := w.readFull(b[:]); err != nil {
		return 0, 0, 0, 0, 0, err
	}
	return int(binary.BigEndian.Uint16(b[0:2])),
		int(binary.BigEndian.Uint16(b[2:4])),
		int(binary.BigEndian.Uint16(b[4:6])),
		int(binary.BigEndian.Uint16(b[6:8])),
		int32(binary.BigEndian.Uint32(b[8:12])),
		nil
}

func skipColourMap(w *wire) error {
	if err := skip(w, 1); err != nil {
		return err
	}
	first, err := w.readU16()
	if err != nil {
		return err
	}
	count, err := w.readU16()
	if err != nil {
		return err
	}
	_ = first
	return skip(w, int(count)*6)
}

func readCutText(w *wire) (string, error) {
	if err := skip(w, 3); err != nil {
		return "", err
	}
	n, err := w.readU32()
	if err != nil {
		return "", err
	}
	if n > 1<<22 {
		return "", errors.New("appleshare: clipboard text too large")
	}
	b, err := w.readBytes(int(n))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// skip discards n bytes through a fixed buffer, so a length taken from the
// wire never turns into an allocation of that size.
func skip(w *wire, n int) error {
	var buf [4096]byte
	for n > 0 {
		chunk := min(n, len(buf))
		if err := w.readFull(buf[:chunk]); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

func (s *Session) notifyFrame() {
	s.pictures.Add(1)
	if s.onFrame != nil {
		s.onFrame()
	}
}

func (s *Session) deliverClipboard(text string) {
	if s.onClipboard != nil && text != "" {
		s.onClipboard(text)
	}
}

// OnFrame registers a callback invoked after each framebuffer update. The
// callback runs on the reader goroutine and must not touch the framebuffer
// directly; use WithFrame on the UI thread.
func (s *Session) OnFrame(fn func()) { s.onFrame = fn }

// OnClipboard registers a callback for server clipboard text.
func (s *Session) OnClipboard(fn func(string)) { s.onClipboard = fn }

// OnVideoStripe registers a callback for decoded-order Adaptive Media stripe pictures.
func (s *Session) OnVideoStripe(fn func(HPStripeFrame)) { s.onVideoStripe = fn }

// OnAudio registers a callback for depayloaded Adaptive Media AAC-ELD packets.
func (s *Session) OnAudio(fn func(HPAudioPacket)) { s.onAudio = fn }

// OnHPStatus registers a callback invoked when Adaptive Media negotiation or fallback state changes.
func (s *Session) OnHPStatus(fn func(HPStatus)) { s.onHPStatus = fn }

// HPStatus returns the current Adaptive Media transport status.
func (s *Session) HPStatus() HPStatus {
	if s.hp == nil {
		return HPStatus{}
	}
	return s.hp.currentStatus()
}

// RequestHPKeyframe requests an immediate IDR refresh across all active stripes.
func (s *Session) RequestHPKeyframe() {
	if s.hp != nil {
		s.hp.requestKeyframe()
	}
}

func (s *Session) deliverVideoStripe(frame HPStripeFrame) {
	if s.onVideoStripe != nil {
		s.onVideoStripe(frame)
	}
}

func (s *Session) deliverAudioPacket(pkt HPAudioPacket) {
	if s.onAudio != nil {
		s.onAudio(pkt)
	}
}

func (s *Session) deliverHPStatus(st HPStatus) {
	if s.onHPStatus != nil {
		s.onHPStatus(st)
	}
}

// WithFrame runs fn with the current framebuffer under a read lock.
func (s *Session) WithFrame(fn func(*image.RGBA)) {
	s.fbMu.RLock()
	defer s.fbMu.RUnlock()
	if s.fb != nil {
		fn(s.fb)
	}
}

// Size returns the current framebuffer size.
func (s *Session) Size() (int, int) { return s.size() }

// Name returns the desktop name announced in ServerInit.
func (s *Session) Name() string { return s.info.Name }

func (s *Session) size() (int, int) {
	s.fbMu.RLock()
	defer s.fbMu.RUnlock()
	if s.fb == nil {
		return 0, 0
	}
	return s.fb.Rect.Dx(), s.fb.Rect.Dy()
}

// CopyFrame copies the current packed RGBA pixels into dst (growing it if
// needed) and returns the framebuffer dimensions and populated slice.
func (s *Session) CopyFrame(dst []byte) (w, h int, out []byte) {
	s.fbMu.RLock()
	defer s.fbMu.RUnlock()
	if s.fb == nil {
		return 0, 0, dst[:0]
	}
	w, h = s.fb.Rect.Dx(), s.fb.Rect.Dy()
	n := w * h * 4
	if cap(dst) < n {
		out = make([]byte, n)
	} else {
		out = dst[:n]
	}
	copy(out, s.fb.Pix[:n])
	return w, h, out
}

// SendPointer sends an absolute pointer position in framebuffer pixels.
func (s *Session) SendPointer(x, y int, mask uint8) error {
	return s.w.writeMessage(pointerEventMessage(mask, x, y))
}

// SendScroll emits RFB scroll wheel pulses for horizontal and vertical deltas.
func (s *Session) SendScroll(x, y int, heldMask uint8, deltaX, deltaY float64) error {
	return s.sendScroll(x, y, heldMask, deltaX, deltaY)
}

// SendKey sends one X11 keysym press or release.
func (s *Session) SendKey(keysym uint32, down bool) error {
	return s.w.writeMessage(keyEventMessage(keysym, down))
}

// SendAppleKey sends an encrypted Apple 0x17 key event (or falls back to RFB
// KeyEvent on non-889 servers).
func (s *Session) SendAppleKey(keysym uint32, keycode uint16, useKeyCode, down bool) error {
	return s.sendAppleKey(keysym, keycode, useKeyCode, down)
}

// SendText types text as keysym press/release pairs.
func (s *Session) SendText(text string) error {
	for _, r := range text {
		keysym := uint32(r)
		if r > 0xFF {
			keysym = 0x01000000 | uint32(r)
		}
		if err := s.SendKey(keysym, true); err != nil {
			return err
		}
		if err := s.SendKey(keysym, false); err != nil {
			return err
		}
	}
	return nil
}

// SendClipboard sends standard RFB clipboard text.
func (s *Session) SendClipboard(text string) error {
	return s.w.writeMessage(clientCutTextMessage([]byte(text)))
}

// RequestClipboard pulls the remote Mac's pasteboard after a 0x14 notification.
func (s *Session) RequestClipboard() error {
	if s.version < 889 {
		return nil
	}
	return s.w.writeMessage(clipboardFetchMessage(1))
}

// SendDisplayConfiguration updates the Screen Sharing virtual display size
// mid-session and requests a fresh full framebuffer.
func (s *Session) SendDisplayConfiguration(name string, widthPoints, heightPoints, scale int) error {
	return s.sendDisplayConfiguration(name, widthPoints, heightPoints, scale)
}

// RequestFullUpdate asks the server for a complete non-incremental framebuffer refresh.
func (s *Session) RequestFullUpdate() error {
	w, h := s.size()
	return s.w.writeMessage(framebufferUpdateRequest(false, 0, 0, w, h))
}

// Close ends the session.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.hp != nil {
			s.hp.close()
		}
		err = s.w.close()
		close(s.done)
	})
	return err
}

func (s *Session) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *Session) setErr(err error) {
	s.errMu.Lock()
	s.err = err
	s.errMu.Unlock()
}

// Err returns the terminal read error, if any.
func (s *Session) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}
