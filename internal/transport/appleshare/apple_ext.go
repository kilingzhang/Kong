package appleshare

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const appleANSIGeometryKeyboardType = 198

func readAppleMiscStatus(w *wire) (cmd uint16, err error) {
	if err := skip(w, 1); err != nil {
		return 0, fmtShortRead("Apple MiscStatus pad", err)
	}
	bodyLen, err := w.readU16()
	if err != nil {
		return 0, fmtShortRead("Apple MiscStatus length", err)
	}
	if bodyLen == 0 {
		return 0, nil
	}
	body, err := w.readBytes(int(bodyLen))
	if err != nil {
		return 0, fmtShortRead("Apple MiscStatus body", err)
	}
	if len(body) >= 4 {
		cmd = binary.BigEndian.Uint16(body[2:4])
	}
	return cmd, nil
}

func readAppleClipboardArchive(w *wire) (string, error) {
	hdr, err := w.readBytes(15)
	if err != nil {
		return "", fmtShortRead("Apple ClipboardSend header", err)
	}
	uncompressed := binary.BigEndian.Uint32(hdr[7:11])
	compressed := binary.BigEndian.Uint32(hdr[11:15])
	if compressed > 8<<20 {
		return "", fmt.Errorf("appleshare: compressed clipboard too large (%d)", compressed)
	}
	payload, err := w.readBytes(int(compressed))
	if err != nil {
		return "", fmtShortRead("Apple ClipboardSend payload", err)
	}
	if uncompressed == 0 || compressed == 0 {
		return "", nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(payload))
	if err != nil {
		return "", nil
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, 8<<20))
	if err != nil || len(raw) == 0 {
		return "", nil
	}
	return extractPlainTextFromPasteboard(raw), nil
}

func extractPlainTextFromPasteboard(raw []byte) string {
	r := bytes.NewReader(raw)
	itemCount, err := readArchiveU32(r)
	if err != nil || itemCount == 0 || itemCount > 1024 {
		return ""
	}
	var utf16Fallback string
	for i := uint32(0); i < itemCount; i++ {
		utiLen, err := readArchiveU32(r)
		if err != nil || utiLen > 4096 {
			break
		}
		utiBytes := make([]byte, utiLen)
		if _, err := io.ReadFull(r, utiBytes); err != nil {
			break
		}
		if _, err := readArchiveU32(r); err != nil {
			break
		}
		aliasCount, err := readArchiveU32(r)
		if err != nil || aliasCount > 256 {
			break
		}
		for a := uint32(0); a < aliasCount; a++ {
			if !skipArchiveBlob(r, 4096) || !skipArchiveBlob(r, 4096) {
				return utf16Fallback
			}
		}
		dataLen, err := readArchiveU32(r)
		if err != nil || dataLen > 8<<20 {
			break
		}
		data := make([]byte, dataLen)
		if _, err := io.ReadFull(r, data); err != nil {
			break
		}
		uti := string(utiBytes)
		switch uti {
		case "public.utf8-plain-text":
			return string(data)
		case "public.utf16-plain-text":
			if utf16Fallback == "" && len(data)%2 == 0 {
				utf16Fallback = decodeUTF16BE(data)
			}
		case "com.apple.traditional-mac-plain-text":
			if utf16Fallback == "" {
				utf16Fallback = string(data)
			}
		}
	}
	return utf16Fallback
}

func readArchiveU32(r io.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]), nil
}

func skipArchiveBlob(r io.Reader, limit uint32) bool {
	n, err := readArchiveU32(r)
	if err != nil || n > limit {
		return false
	}
	_, err = io.CopyN(io.Discard, r, int64(n))
	return err == nil
}

func decodeUTF16BE(data []byte) string {
	runes := make([]rune, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		v := uint16(data[i])<<8 | uint16(data[i+1])
		runes = append(runes, rune(v))
	}
	return string(runes)
}

func skipU16LenPayload(w *wire, limit int) ([]byte, error) {
	n, err := w.readU16()
	if err != nil {
		return nil, err
	}
	if int(n) > limit {
		return nil, fmt.Errorf("appleshare: control rectangle too large (%d)", n)
	}
	if n == 0 {
		return nil, nil
	}
	return w.readBytes(int(n))
}

func skipAppleCursorUpdate(w *wire) error {
	if _, err := w.readU32(); err != nil {
		return err
	}
	compLen, err := w.readU32()
	if err != nil {
		return err
	}
	if compLen > 4<<20 {
		return fmt.Errorf("appleshare: cursor payload too large (%d)", compLen)
	}
	if compLen == 0 {
		return nil
	}
	return skip(w, int(compLen))
}

func autoFramebufferUpdateMessage(x, y, w, h int) []byte {
	msg := make([]byte, 16)
	msg[0] = msgAutoFramebufferUpdate
	be16(msg[2:4], 1)
	be32(msg[4:8], 0xFFFFFFFF)
	be16(msg[8:10], uint16(x))
	be16(msg[10:12], uint16(y))
	be16(msg[12:14], uint16(w))
	be16(msg[14:16], uint16(h))
	return msg
}

func clipboardFetchMessage(id uint32) []byte {
	msg := make([]byte, 8)
	msg[0] = msgAppleClipboardFetch
	be32(msg[4:8], id)
	return msg
}

func appleKeyEventMessage(keysym uint32, keycode uint16, useKeyCode, down bool, encrypt func(dst, src []byte)) []byte {
	var plain [16]byte
	plain[0] = 0xff
	if down {
		plain[1] = 1
	}
	be32(plain[2:6], keysym)
	be16(plain[12:14], appleANSIGeometryKeyboardType)
	be16(plain[14:16], keycode)

	msg := make([]byte, 26)
	msg[0] = msgAppleKeyEvent
	be16(msg[2:4], 22)
	be16(msg[4:6], 1)
	be16(msg[6:8], 12)
	if useKeyCode {
		msg[9] = 1
	}
	encrypt(msg[10:26], plain[:])
	return msg
}

func (s *Session) sendAppleKey(keysym uint32, keycode uint16, useKeyCode, down bool) error {
	if s.version < 889 {
		return s.SendKey(keysym, down)
	}
	s.w.wmu.Lock()
	defer s.w.wmu.Unlock()
	if s.w.keyBlock == nil {
		return s.w.writeMessageLocked(keyEventMessage(keysym, down))
	}
	msg := appleKeyEventMessage(keysym, keycode, useKeyCode, down, s.w.keyBlock.Encrypt)
	return s.w.writeMessageLocked(msg)
}

func (s *Session) sendScroll(x, y int, heldMask uint8, deltaX, deltaY float64) error {
	emitSteps := func(maskBit uint8, mag float64) error {
		steps := int(mag + 0.5)
		if steps < 1 && mag > 0.05 {
			steps = 1
		}
		if steps > 5 {
			steps = 5
		}
		for i := 0; i < steps; i++ {
			if err := s.SendPointer(x, y, heldMask|maskBit); err != nil {
				return err
			}
			if err := s.SendPointer(x, y, heldMask); err != nil {
				return err
			}
		}
		return nil
	}
	if deltaY > 0 {
		if err := emitSteps(1<<3, deltaY); err != nil {
			return err
		}
	} else if deltaY < 0 {
		if err := emitSteps(1<<4, -deltaY); err != nil {
			return err
		}
	}
	if deltaX > 0 {
		if err := emitSteps(1<<5, deltaX); err != nil {
			return err
		}
	} else if deltaX < 0 {
		if err := emitSteps(1<<6, -deltaX); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) sendDisplayConfiguration(name string, widthPoints, heightPoints, scale int) error {
	if s.version < 889 {
		return errors.New("appleshare: virtual display resize requires RFB 3.889")
	}
	if err := s.w.writeMessage(setDisplayConfiguration(name, widthPoints, heightPoints, scale)); err != nil {
		return err
	}
	s.rememberDisplay(name, widthPoints, heightPoints, scale)
	if s.hp != nil && (s.hp.isActive() || s.hp.isNegotiating()) {
		s.hp.reoffer("display resize")
		return nil
	}
	w, h := s.size()
	return s.w.writeMessage(framebufferUpdateRequest(false, 0, 0, w, h))
}
