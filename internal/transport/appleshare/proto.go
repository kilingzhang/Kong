package appleshare

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"net"
	"time"
)

var (
	// ErrNoAnswer indicates nothing answered as Screen Sharing: the Mac is asleep
	// or offline, or Screen Sharing is off. A proxy or VPN on the way can turn a
	// refused connection into a reset, so these cases cannot be told apart.
	ErrNoAnswer = errors.New("appleshare: no answer from Screen Sharing")
	// ErrNoHighPerformance ends a session whose High-Performance media never
	// started. macOS keeps the picture back on that connection, so dial again
	// with HighPerformance off.
	ErrNoHighPerformance = errors.New("appleshare: high performance unavailable")
	// ErrRelayUnavailable means the relay could not be opened: Kong on the
	// Mac is not reachable, so its Screen Sharing may still answer directly.
	ErrRelayUnavailable = errors.New("appleshare: relay unavailable")
	// ErrAuthFailed indicates the Screen Sharing server rejected the supplied credentials.
	ErrAuthFailed = errors.New("appleshare: authentication failed")
	// ErrEndedByHost indicates the remote user closed the Screen Sharing session on the Mac.
	ErrEndedByHost = errors.New("appleshare: remote user ended the Screen Sharing session")
)

const (
	protocolVersion889 = "RFB 003.889\n"
	protocolVersion8   = "RFB 003.008\n"
	protocolVersion3   = "RFB 003.003\n"

	// ClientInitShared marks the session shared and advertises the Apple
	// viewer capability bits the native client sends.
	clientInitFlag = 0xC1
)

// SecurityType is one RFB security type offered by the server.
type SecurityType uint8

const (
	SecurityNone    SecurityType = 1
	SecurityVNCAuth SecurityType = 2
	SecurityAppleDH SecurityType = 30
)

// Encoding is one RFB framebuffer encoding identifier.
type Encoding int32

const (
	EncodingRaw                 Encoding = 0
	EncodingCopyRect            Encoding = 1
	EncodingHextile             Encoding = 5
	EncodingZLIB                Encoding = 6
	EncodingZRLE                Encoding = 16
	EncodingDesktopSize         Encoding = -223
	EncodingCursor              Encoding = -239
	EncodingAppleMediaAnnounce  Encoding = 0x3f2
	EncodingAppleRekey          Encoding = 0x44f
	EncodingAppleCursor         Encoding = 0x450
	EncodingAppleDisplayLayout  Encoding = 0x451
	EncodingAppleVendorKeysyms  Encoding = 0x453
	EncodingAppleKeyboardSource Encoding = 0x455
	EncodingAppleDeviceInfo     Encoding = 0x456
	encodingAppleHiDpi          Encoding = 1105
	encodingAppleLayout2        Encoding = 1110
)

// Client message types.
const (
	msgSetPixelFormat        = 0
	msgSetEncodings          = 2
	msgFramebufferUpdate     = 3
	msgKeyEvent              = 4
	msgPointerEvent          = 5
	msgClientCutText         = 6
	msgAutoFramebufferUpdate = 9
	msgAppleClipboardFetch   = 0x0b
	msgSetEncryption         = 18
	msgAppleKeyEvent         = 0x17
	msgMediaStreamOptions    = 0x1c
	msgSetDisplayConfig      = 29
	msgViewerInfo            = 33
)

// Server message types.
const (
	serverMsgFramebufferUpdate = 0
	serverMsgColourMap         = 1
	serverMsgBell              = 2
	serverMsgCutText           = 3
	serverMsgAppleStatus       = 0x14
	serverMsgAppleClipboard    = 0x1f
)

// PixelFormat is the RFB wire pixel layout.
type PixelFormat struct {
	BitsPerPixel uint8
	Depth        uint8
	BigEndian    bool
	TrueColor    bool
	RedMax       uint16
	GreenMax     uint16
	BlueMax      uint16
	RedShift     uint8
	GreenShift   uint8
	BlueShift    uint8
}

// rgbaPixelFormat requests 32-bit true color in which the little-endian wire
// bytes are R, G, B, 0, matching image.RGBA byte order.
var rgbaPixelFormat = PixelFormat{
	BitsPerPixel: 32,
	Depth:        24,
	TrueColor:    true,
	RedMax:       255,
	GreenMax:     255,
	BlueMax:      255,
	RedShift:     0,
	GreenShift:   8,
	BlueShift:    16,
}

func (p PixelFormat) Marshal() []byte {
	b := make([]byte, 16)
	b[0] = p.BitsPerPixel
	b[1] = p.Depth
	if p.BigEndian {
		b[2] = 1
	}
	if p.TrueColor {
		b[3] = 1
	}
	binary.BigEndian.PutUint16(b[4:6], p.RedMax)
	binary.BigEndian.PutUint16(b[6:8], p.GreenMax)
	binary.BigEndian.PutUint16(b[8:10], p.BlueMax)
	b[10] = p.RedShift
	b[11] = p.GreenShift
	b[12] = p.BlueShift
	return b
}

func parsePixelFormat(b []byte) (PixelFormat, error) {
	if len(b) < 16 {
		return PixelFormat{}, fmt.Errorf("appleshare: short pixel format")
	}
	return PixelFormat{
		BitsPerPixel: b[0],
		Depth:        b[1],
		BigEndian:    b[2] != 0,
		TrueColor:    b[3] != 0,
		RedMax:       binary.BigEndian.Uint16(b[4:6]),
		GreenMax:     binary.BigEndian.Uint16(b[6:8]),
		BlueMax:      binary.BigEndian.Uint16(b[8:10]),
		RedShift:     b[10],
		GreenShift:   b[11],
		BlueShift:    b[12],
	}, nil
}

// ServerInfo is the RFB ServerInit payload.
type ServerInfo struct {
	Width, Height int
	Format        PixelFormat
	Name          string
}

// Options configures a Screen Sharing connection.
//
// Username and Password are the macOS account credentials. ViewWidth and
// ViewHeight are the client's logical (point) size used for the dedicated
// virtual display; when either is zero the session mirrors the Mac's current
// main display instead.
type Options struct {
	// Addr is the Screen Sharing address. A relayed session ignores it.
	Addr string
	// Relay, when set, opens a stream to Kong on the shared Mac, which
	// connects to its own Screen Sharing and carries the session and its
	// High-Performance media (see ServeRelay). Media then works through any
	// route Kong has, where the Mac's UDP could not reach this device.
	Relay      func(ctx context.Context) (net.Conn, error)
	Username   string
	Password   string
	ViewWidth  int
	ViewHeight int
	// Scale is the backing scale for the virtual display (1 or 2).
	Scale int
	// Encodings overrides the framebuffer encodings requested. Nil asks for
	// ZRLE, zlib, Hextile, CopyRect, and Raw (plus High-Performance encodings
	// when HighPerformance is true).
	Encodings []Encoding
	// HighPerformance enables Adaptive Media negotiation (HEVC/H.264 + AAC-ELD over SRTP/UDP).
	HighPerformance bool
	// PreferH264 omits HEVC from the video offer so servers select H.264.
	PreferH264 bool
	// Stripes selects how many horizontal video stripes to request (1-4; 0 defaults to 4).
	Stripes int
	// HPTimeout bounds how long to wait for the 0x1c answer before falling back to RFB (0 defaults to 5s).
	HPTimeout time.Duration
	// Logger receives protocol diagnostics. Optional.
	Logger func(string)
}

// HPCodec identifies the negotiated Adaptive Media video codec.
type HPCodec string

const (
	HPCodecHEVC HPCodec = "hevc"
	HPCodecH264 HPCodec = "h264"
)

// HPStripeFrame carries one completed Annex-B picture for a single horizontal stripe.
type HPStripeFrame struct {
	Codec        HPCodec
	CanvasWidth  int
	CanvasHeight int
	Stripes      int
	Stripe       int
	Keyframe     bool
	DON          uint16
	PTSMicros    int64
	AnnexB       []byte
}

// HPAudioPacket carries one depayloaded AAC-ELD audio access unit from UDP PT 101.
type HPAudioPacket struct {
	Codec      string
	SampleRate int
	Channels   int
	PTSMicros  int64
	Data       []byte
}

// HPStatus describes the current state of the Adaptive Media path.
type HPStatus struct {
	Active         bool
	Negotiating    bool
	Codec          HPCodec
	Width          int
	Height         int
	Stripes        int
	FallbackReason string
}

func (o Options) log(msg string) {
	if o.Logger != nil {
		o.Logger(msg)
	}
}

// Frame is one decoded framebuffer revision. Pixels are RGBA with opaque
// alpha and must not be mutated by the caller.
type Frame struct {
	Image *image.RGBA
}

func newFrame(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xFF
	}
	return img
}
