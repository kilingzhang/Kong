// Package remoteview decodes H.264/HEVC video and AAC audio, and hosts the
// native macOS/iOS interactive remote desktop surface for Kong.
package remoteview

import "github.com/egoist/mygo/native"

var (
	ErrInvalidConfiguration = native.NewError("invalid_configuration")
	ErrKeyframeRequired     = native.NewError("keyframe_required")
)

// FrameStats reports decoder counters, frame pacing, bitrate, and stutter
// timeline metrics (matching open-screen-sharing's DebugInfoMonitor).
type FrameStats struct {
	Decoded    int64
	Dropped    int64
	ShownFPS   float64
	DecodeMs   float64
	BitrateBps float64
	Stutters   int64
	Timeline   []float64
}

// InputAction is one native input, viewport, or lifecycle event emitted by
// RemoteSurface (macOS AppKit / iOS UIKit) to Go on the main thread.
type InputAction struct {
	// Kind identifies the event:
	//   Host input:  "mouse_move", "mouse_down", "mouse_up", "scroll",
	//                "key_down", "key_up", "text", "release_keys",
	//                "slide" (on the phone's space bar, see Slide)
	//   State/UI:    "viewport", "pointer_lock", "keyboard", "occlusion",
	//                "aspect_size", "drop_hover", "drop_files",
	//                "focus_request", "clipboard_paste", "clipboard_copy",
	//                "dismiss_chrome", "hover", "mini_restore"
	Kind        string
	X           float64
	Y           float64
	Button      string
	Clicks      int
	DeltaX      float64
	DeltaY      float64
	Key         string
	Modifiers   []string
	Text        string
	HasKeyCode  bool
	KeyCode     int
	Precise     bool
	ScrollPhase string

	Zoom        float64
	ScaleActual bool
	LetterLeft  float64
	LetterTop   float64
	ViewWidth   float64
	ViewHeight  float64
	Active      bool
	ZoomMode    bool
}

// InteractionState configures how the native RemoteSurface handles mouse,
// touch, keyboard, IME, zoom, pointer lock, and cursor sync.
//
//archlint:allow ARCH-STATE cross-platform remote view interaction descriptor
type InteractionState struct {
	Controlling       bool
	ObserveOnly       bool
	ZoomMode          bool
	PointerLock       bool
	TrackpadMode      bool
	AppMode           bool
	CursorShape       string
	ChromeBlocking    bool
	NaturalScrolling  bool
	LocalIME          bool
	ShowCursorOverlay bool
	CursorScale       float64
	// MiniMonitor makes the read-only picture the handle of its small window:
	// dragging moves it, and a double click asks for the full window back.
	MiniMonitor bool
	// LookMode draws the picture twice on an upright phone: whole on top, and
	// below it the part that LookAt chose.
	LookMode bool
	// CoveredBottom is how much of the lower end of the view Kong's own panels
	// cover.
	CoveredBottom float64
	// KeysHeight is the height of Kong's own keys on top of the phone's
	// keyboard.
	KeysHeight float64
	// TypingKnown is set while TypingX and TypingY tell where the next letter
	// goes, as a part of the picture. That place stays clear of the keyboard.
	TypingKnown bool
	TypingX     float64
	TypingY     float64
}

// Surface is the display owned by a Service. Pass it to ui.NativeView to
// place it in the MyGo layout. MyGo owns placement and clipping.
type Surface interface {
	native.View
}

// Service owns one remote desktop stream and starts hidden.
//
//mygo:native
type Service interface {
	// Surface returns the display. Obtain it once after the app is ready.
	//mygo:mainthread
	Surface() (Surface, error)
	// OnInput registers the main-thread callback receiving native pointer,
	// touch, scroll, keyboard, zoom, pointer-lock, drop, and IME events.
	//mygo:mainthread
	OnInput(fn func(InputAction)) error
	// SetInteraction updates native input/zoom/pointer-lock/IME/cursor behavior.
	//mygo:mainthread
	SetInteraction(state InteractionState) error
	// SetRemoteCursor updates the 120Hz native cursor overlay layer position and shape.
	//mygo:mainthread
	SetRemoteCursor(x, y float64, shape string, visible bool) error
	// SetScaleMode switches between Fit-to-Window (false) and 1:1 Actual Size (true).
	//mygo:mainthread
	SetScaleMode(actualSize bool) error
	// StepZoom multiplies the current zoom by factor (>1 zooms in, <1 zooms out, <=0 resets to Fit).
	//mygo:mainthread
	StepZoom(factor float64) error
	// SetKeyboardVisible opens or dismisses the native iOS soft keyboard proxy.
	//mygo:mainthread
	SetKeyboardVisible(visible bool) error
	// SetAudioEnabled starts or stops real-time remote audio playback.
	//mygo:mainthread
	SetAudioEnabled(enabled bool) error
	// SetPiPEnabled arms or disarms iOS Picture-in-Picture floating window mode.
	//mygo:mainthread
	SetPiPEnabled(enabled bool) error
	// StartPiP starts iOS Picture-in-Picture immediately if supported and streaming.
	//mygo:mainthread
	StartPiP() error
	// DecodeAudio feeds one 48kHz stereo AAC-LC packet into the audio player.
	DecodeAudio(data []byte, ptsMicros int64) error
	// DecodeAudioFormat feeds one 48kHz stereo compressed audio packet ("aac_lc" or "aac_eld").
	DecodeAudioFormat(codec string, data []byte, ptsMicros int64) error
	// ReadClipboardImage reads PNG image bytes from the local system pasteboard, if any.
	//mygo:mainthread
	ReadClipboardImage() ([]byte, error)
	// WriteClipboardImage writes PNG image bytes to the local system pasteboard.
	//mygo:mainthread
	WriteClipboardImage(png []byte) error
	// Focus makes the native surface first responder on macOS.
	//mygo:mainthread
	Focus() error
	// Configure sets the H.264 SPS/PPS from an AVCDecoderConfigurationRecord.
	//mygo:mainthread
	Configure(width, height int, avcc []byte) error
	// ConfigureCodec sets either H.264 (avcC) or HEVC (hvcC) decoder configuration.
	//mygo:mainthread
	ConfigureCodec(codec string, width, height int, config []byte) error
	// Decode takes one access unit with four-byte NAL lengths. Call it in
	// stream order from the media reader. ErrKeyframeRequired asks the caller
	// to request fresh configuration and an IDR from the host.
	Decode(data []byte, keyframe bool, ptsMicros int64) error
	// DecodeReference decodes one superseded frame to keep reference chains
	// intact without converting or presenting it on the display layer.
	DecodeReference(data []byte, keyframe bool, ptsMicros int64) error
	// DecodeStriped decodes an Annex-B HEVC/H.264 horizontal stripe picture
	// through a shared decoder and composites all stripes into the display canvas.
	DecodeStriped(frame StripedFrame) error
	// PresentRGBA uploads a packed 32-bit RGBA framebuffer (width*height*4
	// bytes) directly to the native display layer for pixel transports such as
	// Apple Screen Sharing while preserving native input, zoom, and cursor.
	PresentRGBA(width, height int, rgba []byte, ptsMicros int64) error
	// SetVisible(false) synchronously blanks the display and resets the stream.
	//mygo:mainthread
	SetVisible(visible bool) error
	// SetViewport applies GPU zoom (>=1) and normalized pan offsets (panX, panY)
	// directly to the display layer so pinch-zoom and panning run at 60fps.
	//mygo:mainthread
	SetViewport(zoom, panX, panY float64) error
	// LookAt brings a point of the picture, given as parts of its width and
	// height, to the middle of the view. zoom is how much larger than the whole
	// picture it is drawn.
	//mygo:mainthread
	LookAt(x, y, zoom float64) error
	// Reset synchronously clears all configuration and frames.
	//mygo:mainthread
	Reset() error
	Stats() FrameStats
	Close() error
}

// ReferenceDecoder is optionally implemented by Surfaces that can decode a
// reference access unit without presenting it, allowing high-FPS catch-up
// batches to preserve H.264/HEVC reference chains while displaying only the
// newest frame.
type ReferenceDecoder interface {
	DecodeReference(data []byte, keyframe bool, ptsMicros int64) error
}

// StripedFrame carries one Annex-B video picture for a horizontal screen stripe
// decoded through a single shared hardware decoder and composited vertically.
type StripedFrame struct {
	Codec        string
	CanvasWidth  int
	CanvasHeight int
	Stripes      int
	Stripe       int
	Data         []byte
	Keyframe     bool
	Present      bool
	PTSMicros    int64
}
