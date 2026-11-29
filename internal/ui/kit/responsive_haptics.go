package kit

import (
	"flag"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	PhoneWorkspaceWidth        = 600
	CompactWorkspaceWidth      = 760
	CompactTouchWorkspaceWidth = 960
	ShortViewportHeight        = 480
	KeyboardIMEThreshold       = 120
	CompactSidebarEdge         = 28
	CompactSidebarTravel       = 64
	CompactSwipeVelocityMin    = 450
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
	UseTouchTargets                bool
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

func EffectiveNoHover(c *ui.Context) bool {
	if c == nil {
		return false
	}
	prefs := c.Preferences()
	if WindowsHasHoverMouse(prefs) {
		return false
	}
	return prefs.NoHover
}

func UsesTouchControls(c *ui.Context) bool {
	prefs := c.Preferences()
	if WindowsHasHoverMouse(prefs) {
		return false
	}
	return prefs.Pointer == ui.PointerCoarse || prefs.NoHover
}

func PlatformCmdKeyText(macText, nonDarwinText string) string {
	if runtime.GOOS == "darwin" {
		return macText
	}
	return nonDarwinText
}

func IsPhoneWorkspace(c *ui.Context) bool {
	windowW, windowH := c.Size()
	top, right, bottom, left := c.SafeArea()
	hwBottom := bottom
	if bottom >= KeyboardIMEThreshold {
		hwBottom = 0
	}
	contentW := windowW - left - right
	contentH := windowH - top - hwBottom
	return (contentW > 0 && contentW < PhoneWorkspaceWidth) || (contentH > 0 && contentH < ShortViewportHeight)
}

func WorkspaceControlSize(c *ui.Context, standard float32) float32 {
	if UsesTouchControls(c) {
		return max(standard, MinTouchTarget)
	}
	return standard
}

func SwipeVelocityX(c *ui.Context, touch ui.Touch, startT time.Time) float32 {
	if c == nil || startT.IsZero() {
		return 0
	}
	dt := c.Now().Sub(startT).Seconds()
	if dt <= 0 || dt > 0.6 {
		return 0
	}
	return (touch.X - touch.StartX) / float32(dt)
}

func CompactSidebarSwipe(touch ui.Touch) bool {
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	return touch.Phase == ui.TouchEnded && touch.StartX >= 0 && touch.StartX <= CompactSidebarEdge &&
		dx >= CompactSidebarTravel && dx > 1.5*max(dy, -dy)
}

const (
	GestureSheetDismissDist     = float32(110)
	GestureSheetExpandThreshold = float32(44)
	GestureHeaderSwipeStep      = float32(44)
	GestureSettingsEdgeWidth    = float32(28)
)

func PlayTouchHapticSelection(c *ui.Context) {
	if !PlatformDesktop && c != nil && UsesTouchControls(c) {
		mygo.Haptics.Selection()
	}
}

func PlayTouchHapticLight(c *ui.Context) {
	if !PlatformDesktop && c != nil && UsesTouchControls(c) {
		mygo.Haptics.Light()
	}
}

func PlayTouchHapticMedium(c *ui.Context) {
	if !PlatformDesktop && c != nil && UsesTouchControls(c) {
		mygo.Haptics.Medium()
	}
}

func PlayTouchHapticSuccess(c *ui.Context) {
	if !PlatformDesktop && c != nil && UsesTouchControls(c) {
		mygo.Haptics.Success()
	}
}

func PlayTouchHapticWarning(c *ui.Context) {
	if !PlatformDesktop && c != nil && UsesTouchControls(c) {
		mygo.Haptics.Warning()
	}
}

func MobileSheetAnim(c *ui.Context) ui.Animation {
	if MotionContextDisabled(c) {
		return MotionInstantDrag
	}
	return MotionSheetAnimForMode(MotionContextMode(c))
}

// touchHover reports hover only on non-touch pointers so mobile taps never
// leave sticky hover highlights behind.
func TouchHover(c *ui.Context, el ui.Element) bool {
	if c != nil && UsesTouchControls(c) {
		return false
	}
	return el.Hovered()
}

type touchPressActiveKey struct{}

// applyTouchPressScale gives pressable controls tactile spring compression on
// pointer-down and a crisp damped recovery on release across both touch and
// desktop viewports, settling to zero transform overhead and zero idle frames
// or animation channel lookups at rest.
func ApplyTouchPressScale(c *ui.Context, el ui.Element, pressedScale float32, disableMotion bool) {
	ApplyInteractivePressScale(c, el, DesktopPressScaleFromTouch(pressedScale), pressedScale, disableMotion)
}

// applyHorizontalScrollFadeMask is intentionally a no-op: MaskLinearGradient
// on scroll containers forces CPU software ClipMask rasterization on every
// nested rounded control across both mobile and desktop frames.
func ApplyHorizontalScrollFadeMask(_ ui.Element, _ *ui.ScrollState) {}

// drawSheetCrystalRim paints a corner-following rounded top border plus a subtle
// top-edge specular hairline along a mobile bottom sheet's 20pt rounded crown,
// avoiding the straight-edge corner bleed produced by single-side BorderWidth.
func DrawSheetCrystalRim(panel ui.Element, dark bool, highContrast bool, borderCol ui.Color) {
	panel.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if r.W < 40 {
			return
		}
		if borderCol.A > 0 {
			pt.Clip(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 24}, 0, func() {
				pt.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H + 24}, borderCol, 20, 1)
			})
		}
		if highContrast {
			return
		}
		rimA := float32(0.75)
		if dark {
			rimA = 0.14
		}
		pt.Fill(ui.Rect{X: r.X + 20, Y: r.Y + 1.0, W: max(0, r.W-40), H: 0.85}, ui.RGBA(255, 255, 255, rimA), 0.425)
	})
}
