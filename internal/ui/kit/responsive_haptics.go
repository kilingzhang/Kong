package kit

import (
	"flag"
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

const (
	PhoneWorkspaceWidth        = 600
	CompactWorkspaceWidth      = 760
	CompactTouchWorkspaceWidth = 960
	ShortViewportHeight        = 480
	KeyboardIMEThreshold       = 120
	CompactSidebarEdge         = 28
	CompactSidebarTravel       = 64
	MinTouchTarget             = 44
)

type ViewportWidthClass uint8

const (
	ViewportWidthCompact ViewportWidthClass = iota
	ViewportWidthMedium
	ViewportWidthExpanded
)

type ViewportHeightClass uint8

const (
	ViewportHeightRegular ViewportHeightClass = iota
	ViewportHeightShort
)

// ViewportProfile captures window dimensions, hardware vs IME bottom insets,
// and responsive navigation flags for the current frame.
type ViewportProfile struct {
	WindowW, WindowH               float32
	SafeTop, SafeRight, SafeBottom float32
	SafeLeft                       float32
	HWBottom                       float32
	IMEHeight                      float32
	KeyboardOpen                   bool
	UsableW, UsableH               float32
	WidthClass                     ViewportWidthClass
	HeightClass                    ViewportHeightClass
	CompactShell                   bool
	SinglePane                     bool
	SlideOverInspector             bool
	PhoneLayout                    bool
	DockedComposer                 bool
}

func (p ViewportProfile) IsCompact() bool { return p.WidthClass == ViewportWidthCompact }

func (p ViewportProfile) IsMedium() bool { return p.WidthClass == ViewportWidthMedium }

func (p ViewportProfile) IsShort() bool { return p.HeightClass == ViewportHeightShort }

func (p ViewportProfile) IsCompactOrShort() bool {
	return p.SinglePane
}

func WindowsHasHoverMouse(prefs ui.Preferences) bool {
	return runtime.GOOS == "windows" &&
		flag.Lookup("test.timeout") == nil &&
		prefs.AnyPointer == ui.PointerFine &&
		!prefs.NoAnyHover
}

func PlatformCmdKeyText(macText, nonDarwinText string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return macText
	}
	return nonDarwinText
}

func WorkspaceControlSize(standard float32) float32 {
	if UsesTouchControls() {
		return TouchTarget(standard)
	}
	return standard
}

// TouchTarget is the size of a button for fingers that a pointer needs standard
// for. On a ScaledUpPhone the scale makes it as large under the finger as
// MinTouchTarget is elsewhere.
func TouchTarget(standard float32) float32 {
	const scaledUp = 34
	if ScaledUpPhone() {
		return max(standard, scaledUp)
	}
	return max(standard, MinTouchTarget)
}

// ScaledUpPhone tells of a phone whose interface is scaled up so far that little
// fits side by side.
func ScaledUpPhone() bool { return look().ScaledUp }

// TraceRowTouchHeight is the minimum height of a row in the work timeline
// (steps, thoughts, compaction) on touch screens. These rows stack in a dense
// list, so the full MinTouchTarget would leave gaps wider than the text.
const TraceRowTouchHeight = 32

// TraceRowSize is WorkspaceControlSize for timeline rows: touch screens get
// TraceRowTouchHeight instead of MinTouchTarget.
func TraceRowSize(standard float32) float32 {
	if UsesTouchControls() {
		return max(standard, TraceRowTouchHeight)
	}
	return standard
}

const (
	GestureSheetDismissDist     = float32(110)
	GestureSheetExpandThreshold = float32(44)
	GestureHeaderSwipeStep      = float32(44)
	// GestureMouseEdgeWidth is the mouse edge-back handle at phone width. A
	// mouse press belongs to the element under the pointer, so unlike a touch
	// pan this handle takes every press it covers; it stays inside the page's
	// side margin, clear of the composer and the first characters of a line.
	GestureMouseEdgeWidth = float32(20)
)

func PlayTouchHapticSelection() {
	if !PlatformDesktop && HasTouchPointer() {
		mygo.Haptics.Selection()
	}
}

func PlayTouchHapticLight() {
	if !PlatformDesktop && HasTouchPointer() {
		mygo.Haptics.Light()
	}
}

func PlayTouchHapticMedium() {
	if !PlatformDesktop && HasTouchPointer() {
		mygo.Haptics.Medium()
	}
}

func PlayTouchHapticSuccess() {
	if !PlatformDesktop && HasTouchPointer() {
		mygo.Haptics.Success()
	}
}

func PlayTouchHapticWarning() {
	if !PlatformDesktop && HasTouchPointer() {
		mygo.Haptics.Warning()
	}
}

func MobileSheetAnim() ui.Animation {
	if MotionContextDisabled() {
		return MotionInstantDrag
	}
	return MotionSheetAnimForMode(MotionContextMode())
}

// Hovered is what an element shows while a mouse or a trackpad is over it. It
// follows the pointing device, not the layout: a mouse over a window as narrow
// as a phone still lights what it is over, while a finger hovers nothing, and a
// tap leaves no highlight behind.
func Hovered(attrs ...s.Attr) s.Attr {
	if HasTouchPointer() {
		return s.Of()
	}
	return s.Hover(attrs...)
}

// Over tells whether a mouse or a trackpad is over el, for what is no look of el
// itself (Hovered) nor of what is in it (style.GroupHover). A finger is over
// nothing.
func Over(el ui.Element) func() bool {
	if HasTouchPointer() {
		return live.Just(false)
	}
	return el.Hovering().Get
}

// Down tells whether el is pressed, for what is no look of el itself
// (style.Pressed) nor of what is in it (style.GroupPressed).
func Down(el ui.Element) func() bool {
	return el.Pressing().Get
}

// ApplyTouchPressScale gives pressable controls tactile spring compression on
// pointer-down and a crisp damped recovery on release on desktop viewports. On
// touch viewports prefer ApplyTouchPressScaleTarget with a separate visual child
// so hit-test bounds never shrink on rim taps.
func ApplyTouchPressScale(el ui.Element, pressedScale float32, disableMotion bool) {
	ApplyInteractivePressScale(el, DesktopPressScaleFromTouch(pressedScale), pressedScale, disableMotion)
}

// ApplyTouchPressScaleTarget drives tactile press-scale compression from
// pressEl's pressed state while scaling visualEl across both iOS touch and
// desktop pointers without shrinking pressEl's hit-test bounds. The visual lets
// the pointer through to pressEl: the engine helps a finger that lands on
// something that takes no press to the nearest thing that does, and a visual
// that fills its button would send the finger to what lies around the button.
func ApplyTouchPressScaleTarget(pressEl, visualEl ui.Element, pressedScale float32, disableMotion bool) {
	if visualEl != pressEl {
		visualEl.PassThrough(true)
	}
	ApplyInteractivePressScaleTarget(pressEl, visualEl, DesktopPressScaleFromTouch(pressedScale), pressedScale, disableMotion)
}

// drawSheetCrystalRim paints a corner-following rounded top border plus a subtle
// top-edge specular hairline along a mobile bottom sheet's 20pt rounded crown,
// avoiding the straight-edge corner bleed produced by single-side BorderWidth.
func DrawSheetCrystalRim(panel ui.Element, dark bool, highContrast bool, borderCol s.Color) {
	panel.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if r.W < 40 {
			return
		}
		if borderCol.A > 0 {
			pt.Clip(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 24}, 0, func() {
				pt.Border(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H + 24}, borderCol, 1, 20)
			})
		}
		if highContrast {
			return
		}
		rimA := float32(0.75)
		if dark {
			rimA = 0.14
		}
		pt.Fill(ui.Rect{X: r.X + 20, Y: r.Y + 1.0, W: max(0, r.W-40), H: 0.85}, s.RGBA(255, 255, 255, rimA), 0.425)
	})
}
