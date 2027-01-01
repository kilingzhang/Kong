package kit

import (
	"flag"
	"runtime"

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

// Presentation follows the workspace viewport, not the OS or the last pointer
// event. Keep it on this window's root: a small tray or a separate settings
// window must not inherit the main window's phone controls.
type workspacePresentation struct{ phone, mobileGlass bool }
type workspacePresentationKey struct{}

func presentation(c *ui.Context) *workspacePresentation {
	return ui.Local(c.Root(), workspacePresentationKey{}, func() workspacePresentation { return workspacePresentation{} })
}

func phoneControls(c *ui.Context) bool {
	// Root-local values are available while building, not in later input callbacks.
	st := presentation(c)
	return st != nil && st.phone
}

func SetWorkspacePresentation(c *ui.Context, phone, desktop, glass bool) {
	*presentation(c) = workspacePresentation{phone: phone, mobileGlass: (!desktop || phone) && glass}
	BeginPhoneModalUnderlayFrame(c)
}

func MobileGlassContextActive(c *ui.Context) bool {
	if c == nil || !presentation(c).mobileGlass {
		return false
	}
	prefs := c.Preferences()
	return !prefs.ReduceTransparency && !prefs.HighContrast
}

func EffectiveNoHover(c *ui.Context) bool {
	if c == nil {
		return false
	}
	if phoneControls(c) {
		return true
	}
	prefs := c.Preferences()
	return !WindowsHasHoverMouse(prefs) && prefs.NoHover
}

func UsesTouchControls(c *ui.Context) bool {
	return c != nil && (HasTouchPointer(c) || phoneControls(c))
}

// HasTouchPointer identifies the actual input device for gestures and haptics.
func HasTouchPointer(c *ui.Context) bool {
	if c == nil {
		return false
	}
	prefs := c.Preferences()
	if WindowsHasHoverMouse(prefs) {
		return false
	}
	return prefs.Pointer == ui.PointerCoarse || prefs.NoHover
}

func PlatformCmdKeyText(macText, nonDarwinText string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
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
		return TouchTarget(c, standard)
	}
	return standard
}

// TouchTarget is the size of a button for fingers that a pointer needs standard
// for. On a ScaledUpPhone the scale makes it as large under the finger as
// MinTouchTarget is elsewhere.
func TouchTarget(c *ui.Context, standard float32) float32 {
	const scaledUp = 34
	if c != nil && ScaledUpPhone(c) {
		return max(standard, scaledUp)
	}
	return max(standard, MinTouchTarget)
}

// ScaledUpPhone reports a phone whose interface is scaled up so far that little
// fits side by side. Every phone is wider than this without a scale.
func ScaledUpPhone(c *ui.Context) bool {
	w, _ := c.Size()
	return w < 300 && IsPhoneWorkspace(c)
}

// TraceRowTouchHeight is the minimum height of a row in the work timeline
// (steps, thoughts, compaction) on touch screens. These rows stack in a dense
// list, so the full MinTouchTarget would leave gaps wider than the text.
const TraceRowTouchHeight = 32

// TraceRowSize is WorkspaceControlSize for timeline rows: touch screens get
// TraceRowTouchHeight instead of MinTouchTarget.
func TraceRowSize(c *ui.Context, standard float32) float32 {
	if UsesTouchControls(c) {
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

// KeepSidewaysDrag has a control that a finger drags sideways, as a slider,
// keep those drags on a page that a sideways swipe goes back from. The
// control itself stays where it is. A strip that scrolls sideways keeps its
// own without this.
func KeepSidewaysDrag(control ui.Element) ui.Element {
	return control.Draggable(nil, ui.DraggableOptions{Axis: ui.Horizontal, Bounds: &ui.Rect{}, Rigid: true})
}

func PlayTouchHapticSelection(c *ui.Context) {
	if !PlatformDesktop && HasTouchPointer(c) {
		mygo.Haptics.Selection()
	}
}

func PlayTouchHapticLight(c *ui.Context) {
	if !PlatformDesktop && HasTouchPointer(c) {
		mygo.Haptics.Light()
	}
}

func PlayTouchHapticMedium(c *ui.Context) {
	if !PlatformDesktop && HasTouchPointer(c) {
		mygo.Haptics.Medium()
	}
}

func PlayTouchHapticSuccess(c *ui.Context) {
	if !PlatformDesktop && HasTouchPointer(c) {
		mygo.Haptics.Success()
	}
}

func PlayTouchHapticWarning(c *ui.Context) {
	if !PlatformDesktop && HasTouchPointer(c) {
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
// TouchHover reports hover feedback for an element. It follows the pointing
// device, not the layout: a mouse or trackpad hovering a phone-width window
// still gets hover highlights, while a touch screen has no hover at all.
func TouchHover(c *ui.Context, el ui.Element) bool {
	if HasTouchPointer(c) {
		return false
	}
	return el.Hovered()
}

type touchPressActiveKey struct{}

// ApplyTouchPressScale gives pressable controls tactile spring compression on
// pointer-down and a crisp damped recovery on release on desktop viewports. On
// touch viewports prefer ApplyTouchPressScaleTarget with a separate visual child
// so hit-test bounds never shrink on rim taps.
func ApplyTouchPressScale(c *ui.Context, el ui.Element, pressedScale float32, disableMotion bool) {
	if c == nil || disableMotion || UsesTouchControls(c) {
		return
	}
	ApplyInteractivePressScale(c, el, DesktopPressScaleFromTouch(pressedScale), pressedScale, disableMotion)
}

// ApplyTouchPressScaleTarget drives tactile press-scale compression from
// pressEl's pressed state while scaling visualEl across both iOS touch and
// desktop pointers without shrinking pressEl's hit-test bounds. The visual lets
// the pointer through to pressEl: the engine helps a finger that lands on
// something that takes no press to the nearest thing that does, and a visual
// that fills its button would send the finger to what lies around the button.
func ApplyTouchPressScaleTarget(c *ui.Context, pressEl, visualEl ui.Element, pressedScale float32, disableMotion bool) {
	if visualEl.Valid() && visualEl != pressEl {
		visualEl.PassThrough()
	}
	if c == nil || disableMotion || !pressEl.Valid() || !visualEl.Valid() {
		return
	}
	ApplyInteractivePressScaleTarget(c, pressEl, visualEl, DesktopPressScaleFromTouch(pressedScale), pressedScale, disableMotion)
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
