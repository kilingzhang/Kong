package kit

import (
	"kong/internal/ui/live"

	"github.com/egoist/mygo/ui"
)

// Look is what rarely changes about a window and touches all that is in it.
// Views take it as it is while they are made, so a window is made anew when
// its look changes (InLook).
type Look struct {
	// Dark is the dark theme, and HighContrast one with stronger borders,
	// which the system asks for.
	Dark, HighContrast bool
	// Motion is the animation style chosen in Settings, and Still tells that
	// nothing moves: that style is Off, or the system asks for less motion.
	Motion MotionMode
	Still  bool
	LookSize
	LookPointer
	// Glass is the translucent material of phone bars and sheets.
	Glass bool
}

// LookSize is how much room a window has.
type LookSize struct {
	// Phone is the layout of a phone, which a narrow or short window has too,
	// and PhoneControls the controls made for fingers that come with it.
	Phone, PhoneControls bool
	// Narrow is a window without room for all that the top bar of a phone has in
	// full size, and ScaledUp a phone whose interface is scaled up so far that
	// little fits side by side. Every phone is wider without a scale.
	Narrow, ScaledUp bool
}

// LookPointer is what points at a window.
type LookPointer struct {
	// Touch tells that a finger points here, NoHover that nothing hovers, and
	// Fingers that the last press came from a finger, on a screen that a mouse
	// points at too.
	Touch, NoHover, Fingers bool
}

// window is what the widgets keep of a window.
type window struct {
	// What the app decides of its look.
	motion               MotionMode
	phoneControls, glass bool
	material             bool // glass is chosen in Settings
	fingers              bool
	// sheets are those over the page, in the order they came up, and opens
	// whether those are open that a key names (SheetOpen).
	sheets ui.Signal[[]*sheet]
	// gone is the sheet that left last, for one made again in its place.
	gone   *sheet
	opens  map[string]*ui.Signal[bool]
	swipes MobileSwipeListState
	// resizing tells of the panes being resized.
	resizing resizing
}

// windows lets go of a window as it closes (InLook).
//
//archlint:allow ARCH-GLOBAL-MAP one entry for each open window, dropped as it closes
var windows = map[*ui.Context]*window{}

// here is the window whose view is being made, or whose handler runs.
func here() *window {
	c := ui.Current()
	w := windows[c]
	if w == nil {
		w = &window{opens: map[string]*ui.Signal[bool]{}}
		windows[c] = w
	}
	return w
}

// SetMotionContext gives the window the animation style chosen in Settings.
func SetMotionContext(mode MotionMode) { here().motion = mode }

// SetWorkspacePresentation gives the window its presentation. It follows the
// workspace's size, not the system or the last pointer: a small tray or a
// separate settings window has none of the main window's phone controls.
func SetWorkspacePresentation(phone, desktop, glass bool) {
	w := here()
	w.phoneControls, w.material, w.glass = phone, glass, (!desktop || phone) && glass
}

// SetTouchInput tells whether the last press came from a finger.
func SetTouchInput(on bool) { here().fingers = on }

// CurrentLook is the look of the window. A view that reads it in a binding
// follows it.
func CurrentLook() Look {
	c, w := ui.Current(), here()
	prefs := c.Preferences()
	size := c.Size().Get()
	phone := phoneSized(size, c.SafeArea().Get())
	touch := !WindowsHasHoverMouse(prefs) && (prefs.Pointer == ui.PointerCoarse || prefs.NoHover)
	return Look{
		Dark:         c.Theme().Dark,
		HighContrast: prefs.HighContrast,
		Motion:       w.motion,
		Still:        w.motion == MotionOff || prefs.ReduceMotion,
		LookSize:     LookSize{Phone: phone, PhoneControls: w.phoneControls, Narrow: size.Width < 360, ScaledUp: phone && size.Width < 300},
		LookPointer:  LookPointer{Touch: touch, Fingers: w.fingers, NoHover: w.phoneControls || !WindowsHasHoverMouse(prefs) && prefs.NoHover},
		Glass:        w.glass && !prefs.ReduceTransparency && !prefs.HighContrast,
	}
}

// InLook makes view, and makes it anew when the look of the window changes, with
// what the user is in the middle of going on: at nightfall the system turns dark
// under an open menu and a half written line. set gives the window what the app
// chose, from the state it reads.
func InLook(set func(), view func()) {
	c := ui.Current()
	ui.OnCleanup(func() { delete(windows, c) })
	ui.InPlaceOn(live.Of(func() Look {
		if set != nil {
			set()
		}
		return CurrentLook()
	}), func(Look) { view() })
}

// look is CurrentLook for a view being made, which is made anew when it changes
// and so does not follow it.
func look() Look { return ui.Untrack(CurrentLook) }

func phoneSized(size ui.Size, in ui.Insets) bool {
	if in.Bottom >= KeyboardIMEThreshold {
		in.Bottom = 0
	}
	w, h := size.Width-in.Left-in.Right, size.Height-in.Top-in.Bottom
	return w > 0 && w < PhoneWorkspaceWidth || h > 0 && h < ShortViewportHeight
}

// MotionContextMode is the animation style of the window.
func MotionContextMode() MotionMode { return here().motion }

// MotionContextDisabled tells that nothing in the window moves.
func MotionContextDisabled() bool { return look().Still }

// Theme is the theme of the window.
func Theme() *ui.Theme { return ui.Untrack(ui.Current().Theme) }

// IsDark tells that the window has the dark look.
func IsDark() bool { return look().Dark }

// HighContrast tells that the system asks for stronger borders.
func HighContrast() bool { return look().HighContrast }

// IsPhoneWorkspace tells that the window has the layout of a phone.
func IsPhoneWorkspace() bool { return look().Phone }

// MobileGlassContextActive tells that bars and sheets are translucent.
func MobileGlassContextActive() bool { return look().Glass }

// EffectiveNoHover tells that nothing in the window hovers.
func EffectiveNoHover() bool { return look().NoHover }

// UsesTouchControls tells that controls are sized for fingers.
func UsesTouchControls() bool {
	l := look()
	return l.Touch || l.PhoneControls || l.Fingers
}

// HasTouchPointer tells the pointing device itself, for gestures and haptics.
func HasTouchPointer() bool { return look().Touch }
