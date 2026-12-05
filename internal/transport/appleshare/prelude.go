package appleshare

import (
	"encoding/binary"
	"math"
)

const (
	viewerInfoBodyLen = 62
	displayDescriptor = 184
	displayModeEntry  = 28
)

// viewerInfo reproduces the ViewerInfo message sent by the native macOS
// Screen Sharing client: version 1, viewer id 2, and the observed capability
// bitmap.
func viewerInfo() []byte {
	body := make([]byte, viewerInfoBodyLen)
	be16(body[0:2], 1)
	be32(body[2:6], 2)
	be32(body[6:10], 6)
	be32(body[10:14], 1)
	be32(body[14:18], 0)
	be32(body[18:22], 15)
	be32(body[22:26], 3)
	be32(body[26:30], 0)
	caps := body[30:62]
	caps[0] = 0xB0
	caps[2] = 0x0C
	caps[3] = 0x03
	caps[4] = 0x90
	caps[10] = 0x40

	msg := make([]byte, 4+len(body))
	msg[0] = msgViewerInfo
	be16(msg[2:4], viewerInfoBodyLen)
	copy(msg[4:], body)
	return msg
}

func setEncryptionStart() []byte {
	return []byte{msgSetEncryption, 0, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1}
}

func setEncryptionStop() []byte {
	return []byte{msgSetEncryption, 0, 0, 2, 0, 1, 0, 0}
}

// setDisplayConfiguration builds Apple message 0x1d with one dynamic virtual
// display descriptor and one 60 Hz mode.
func setDisplayConfiguration(name string, widthPoints, heightPoints, scale int) []byte {
	if scale != 2 {
		scale = 1
	}
	widthPoints, heightPoints = clampVirtualDisplay(widthPoints, heightPoints, scale)
	desc := make([]byte, displayDescriptor)
	be16(desc[0:2], displayDescriptor)
	copyCString(desc[2:102], name, 100)
	be32(desc[0x7a:], 1)
	be32(desc[0x7e:], 4)
	putFloat32(desc[0x82:], float32(float64(widthPoints)*0.19242424242424241))
	putFloat32(desc[0x86:], float32(float64(heightPoints)*0.19242424242424241))
	be32(desc[0x8a:], 7680)
	be32(desc[0x8e:], 4320)
	be16(desc[0x92:], 0)
	be16(desc[0x94:], 0)
	be32(desc[0x96:], 7)
	be16(desc[0x9a:], 1)
	mode := desc[0x9c:]
	be32(mode[0:], uint32(widthPoints*scale))
	be32(mode[4:], uint32(heightPoints*scale))
	be32(mode[8:], uint32(widthPoints))
	be32(mode[12:], uint32(heightPoints))
	binary.BigEndian.PutUint64(mode[16:], math.Float64bits(60))
	be32(mode[24:], 0)

	msg := make([]byte, 12+len(desc))
	msg[0] = msgSetDisplayConfig
	be16(msg[2:4], uint16(8+len(desc)))
	be16(msg[4:6], 1)
	be16(msg[6:8], 1)
	be32(msg[8:12], 0)
	copy(msg[12:], desc)
	return msg
}

// clampVirtualDisplay keeps a requested mode acceptable to WindowServer:
// 800 points on the long side and 526 on the short side for 2x, and a backing
// size within 7680x4320.
func clampVirtualDisplay(w, h, scale int) (int, int) {
	if w <= 0 || h <= 0 {
		w, h = 1440, 900
	}
	long, short := w, h
	if h > w {
		long, short = h, w
	}
	minLong := 800 * scale
	minShort := 526 * scale
	if long < minLong || short < minShort {
		grow := math.Max(float64(minLong)/float64(long), float64(minShort)/float64(short))
		w = int(float64(w) * grow)
		h = int(float64(h) * grow)
	}
	w &^= 1
	h &^= 1
	if w > 7680 {
		h = h * 7680 / w
		w = 7680
	}
	if h > 4320 {
		w = w * 4320 / h
		h = 4320
	}
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}

func setPixelFormatMessage() []byte {
	msg := make([]byte, 20)
	msg[0] = msgSetPixelFormat
	copy(msg[4:], rgbaPixelFormat.Marshal())
	return msg
}

func setEncodingsMessage(encodings []Encoding) []byte {
	msg := make([]byte, 4+4*len(encodings))
	msg[0] = msgSetEncodings
	be16(msg[2:4], uint16(len(encodings)))
	for i, enc := range encodings {
		be32(msg[4+i*4:], uint32(enc))
	}
	return msg
}

func framebufferUpdateRequest(incremental bool, x, y, w, h int) []byte {
	msg := make([]byte, 10)
	msg[0] = msgFramebufferUpdate
	if incremental {
		msg[1] = 1
	}
	be16(msg[2:4], uint16(x))
	be16(msg[4:6], uint16(y))
	be16(msg[6:8], uint16(w))
	be16(msg[8:10], uint16(h))
	return msg
}

func keyEventMessage(keysym uint32, down bool) []byte {
	msg := make([]byte, 8)
	msg[0] = msgKeyEvent
	if down {
		msg[1] = 1
	}
	be32(msg[4:8], keysym)
	return msg
}

func pointerEventMessage(mask uint8, x, y int) []byte {
	msg := make([]byte, 6)
	msg[0] = msgPointerEvent
	msg[1] = mask
	be16(msg[2:4], uint16(clampInt(x, 0, 65535)))
	be16(msg[4:6], uint16(clampInt(y, 0, 65535)))
	return msg
}

func clientCutTextMessage(text []byte) []byte {
	msg := make([]byte, 8+len(text))
	msg[0] = msgClientCutText
	be32(msg[4:8], uint32(len(text)))
	copy(msg[8:], text)
	return msg
}

func putFloat32(b []byte, v float32) {
	be32(b, math.Float32bits(v))
}

func copyCString(dst []byte, value string, limit int) {
	b := []byte(value)
	if len(b) > limit {
		b = b[:limit]
	}
	copy(dst, b)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
