package terminal

import (
	"math"
	"unicode/utf8"

	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	terminalMobileMinCols = 80
	// The room around the grid on a phone, the height of the keys under it, and
	// the least the grid keeps beside them.
	gridPadX, gridPadY = 10, 6
	touchKeysHeight    = 52
	gridLeastHeight    = 115
)

// TouchState tracks sticky modifier keys and viewport wrapping mode for
// the shared mobile terminal accessory bar.
type TouchState struct {
	Control       bool
	Alt           bool
	FitScreenCols bool
	inited        bool
	scroll        ui.ScrollState
}

// NewTouchState returns an initialized mobile touch state defaulting to
// screen-fit column wrapping so shell prompts stay readable on narrow screens.
func NewTouchState() TouchState {
	return TouchState{inited: true, FitScreenCols: true}
}

func (s *TouchState) ensureDefaults() {
	if s != nil && !s.inited {
		s.inited = true
		s.FitScreenCols = true
	}
}

// mobileRowMetrics returns a generous line height factor and row box height
// that accommodate emoji and powerline symbols without clipping descenders.
func mobileRowMetrics(family string, fontSize, lineHeight float32) (effLineHeight, rowH float32) {
	if fontSize <= 0 {
		fontSize = kit.FontBody
	}
	effLineHeight = max(lineHeight, 1.35)
	font := style.Of(style.Font(family), style.FontSize(fontSize))
	h := max(ui.ShapeText("Mg", font, 0).Height, ui.ShapeText("Mg🐹", font, 0).Height) + 4
	h = max(h, fontSize*effLineHeight, fontSize+6)
	return effLineHeight, float32(math.Ceil(float64(h)))
}

// mobileCols chooses either the screen-fit column count or at least 80
// columns so TUI tables and structured CLI output do not wrap awkwardly on
// narrow phone viewports.
func mobileCols(availW, cellW float32, fitScreenCols bool) int {
	screenCols := max(1, int(availW/max(cellW, 1)))
	if fitScreenCols {
		return screenCols
	}
	return max(terminalMobileMinCols, screenCols)
}

func (s *TouchState) consumeModifiers() vt.KeyMod {
	var mods vt.KeyMod
	if s.Control {
		mods |= vt.ModCtrl
		s.Control = false
	}
	if s.Alt {
		mods |= vt.ModAlt
		s.Alt = false
	}
	return mods
}

// dispatchTextInput sends typed characters while applying active sticky Ctrl/Alt
// modifiers when a single rune is entered.
func (s *TouchState) dispatchTextInput(text string, sendKey func(rune, vt.KeyMod), sendText func(string)) {
	if text == "" {
		return
	}
	if (s.Control || s.Alt) && utf8.RuneCountInString(text) == 1 {
		r, _ := utf8.DecodeRuneInString(text)
		mods := s.consumeModifiers()
		sendKey(r, mods)
		return
	}
	s.Control = false
	s.Alt = false
	sendText(text)
}

type touchBarActions struct {
	// Focused tells whether the terminal has the keyboard, nil for never.
	Focused  func() bool
	SendKey  func(code rune, mods vt.KeyMod)
	SendText func(text string)
	Paste    func(text string)
	Focus    func()
	Dismiss  func()
}

// accessoryKey is a key of the bar over the keyboard. on tells whether it is
// held down, nil for a key that is not.
type accessoryKey struct {
	id      string
	label   func() string
	on      func() bool
	onClick func()
}

func (ctrl *Controller) renderTouchAccessoryBar(p kit.Palette, st *TouchState, act touchBarActions) {
	c, tx := ui.Current(), ctrl.host.Tx()
	st.ensureDefaults()
	kbOpen := live.Of(func() bool {
		return act.Focused != nil && act.Focused() && c.SafeArea().Get().Bottom >= kit.KeyboardIMEThreshold
	})
	sendSpecial := func(code rune, extra vt.KeyMod) {
		act.SendKey(code, st.consumeModifiers()|extra)
		act.Focus()
	}
	special := func(id, label string, code rune, extra vt.KeyMod) accessoryKey {
		return accessoryKey{id: id, label: live.Just(label), onClick: func() { sendSpecial(code, extra) }}
	}
	literal := func(id, text string) accessoryKey {
		return accessoryKey{id: id, label: live.Just(text), onClick: func() {
			if st.Control || st.Alt {
				r, _ := utf8.DecodeRuneInString(text)
				act.SendKey(r, st.consumeModifiers())
			} else {
				act.SendText(text)
			}
			act.Focus()
		}}
	}
	held := func(id, label string, on *bool) accessoryKey {
		return accessoryKey{id: id, label: live.Just(label), on: func() bool { return *on }, onClick: func() {
			*on = !*on
			act.Focus()
		}}
	}
	keys := []accessoryKey{
		special("term-key-esc", tx.TerminalKeyEscape(), vt.KeyEscape, 0),
		special("term-key-tab", tx.TerminalKeyTab(), vt.KeyTab, 0),
		held("term-key-ctrl", tx.TerminalKeyControl(), &st.Control),
		held("term-key-alt", tx.TerminalKeyAlt(), &st.Alt),
		special("term-key-ctrl-c", tx.TerminalKeyCtrlC(), 'c', vt.ModCtrl),
		special("term-key-ctrl-d", tx.TerminalKeyCtrlD(), 'd', vt.ModCtrl),
		special("term-key-up", "↑", vt.KeyUp, 0),
		special("term-key-down", "↓", vt.KeyDown, 0),
		special("term-key-left", "←", vt.KeyLeft, 0),
		special("term-key-right", "→", vt.KeyRight, 0),
		literal("term-key-slash", "/"),
		literal("term-key-dash", "-"),
		literal("term-key-pipe", "|"),
		literal("term-key-tilde", "~"),
		{id: "term-key-paste", label: live.Just(tx.TerminalKeyPaste()), onClick: func() {
			if clip := c.Clipboard().Text(); clip != "" {
				act.Paste(clip)
			}
			act.Focus()
		}},
		{id: "term-key-cols", label: func() string {
			if st.FitScreenCols {
				return tx.TerminalKeyCols80()
			}
			return tx.TerminalKeyColsFit()
		}, on: func() bool { return !st.FitScreenCols }, onClick: func() { st.FitScreenCols = !st.FitScreenCols }},
	}

	still := kit.MotionContextDisabled()
	ui.Row().Key("term-touch-bar-wrap").Style(style.Width(style.Fill), style.Height(touchKeysHeight), style.Padding(0, 0, 2, 0), style.NoShrink(true), style.Align(style.Center), style.Background(p.SurfaceSubtle), style.BorderColor(p.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Key("term-touch-accessory").
			TrackScroll(&st.scroll).Children(func() {
			ui.Row().Style(style.Padding(5, 18, 5, 8), style.Gap(5), style.Align(style.Center)).Children(func() {
				for _, key := range keys {
					ctrl.renderTouchAccessoryKey(p, key, still)
				}
				live.Show(func() bool { return !kbOpen() }, func() {
					ctrl.renderTouchAccessoryKey(p, accessoryKey{id: "term-key-dismiss-kb", label: live.Just(tx.TerminalKeyDismissKB()), onClick: act.Dismiss}, still)
				})
			})
		})

		ui.Box().Key("term-key-kb-sep").Style(style.Width(0.5), style.Height(26), style.NoShrink(true), style.Background(p.Border))
		label := live.Of(func() string {
			if kbOpen() {
				return tx.TerminalKeyDismissKB()
			}
			return tx.TerminalInput()
		})
		kb := ui.ButtonBase().Key("term-key-kb").Style(style.Width(44), style.Height(40), style.Margin(0, 8, 0, 6), style.NoShrink(true)).
			Tooltip(label).Label(label)
		fg := styleTouchKey(p, kb, kbOpen, still)
		kb.Children(func() {
			ui.Show(kbOpen, func() { kit.MobileKeyboardDismissIcon.StandardView(fg) }, func() { kit.MobileKeyboardIcon.StandardView(fg) })
		})
		kb.OnClick(func() {
			if kbOpen() {
				kit.PlayTouchHapticLight()
				act.Dismiss()
				return
			}
			kit.PlayTouchHapticSelection()
			act.Focus()
		})
	})
}

// styleTouchKey gives btn the look of a key, which on tells to be held down,
// and tells the color of what is on it.
func styleTouchKey(p kit.Palette, btn ui.Element, on func() bool, still bool) func() style.Color {
	btn.KeepFocus().Role(ui.RoleButton).AccessSelected(on)
	btn.Style(style.Radius(9), style.Align(style.Center), style.Justify(style.Center),
		style.Background(p.SurfaceRaised), style.BorderWidth(0.5), style.BorderColor(p.Border), style.Pressed(style.Background(p.Pressed)),
		style.When(on, style.Background(p.AccentContainer), style.BorderWidth(1), style.BorderColor(p.Accent.Alpha(0.55)), style.Pressed(style.Background(p.AccentContainer))))
	kit.ApplyTouchPressScale(btn, 0.93, still)
	return func() style.Color {
		if on() {
			return p.AccentOnContainer
		}
		return p.Text
	}
}

func (ctrl *Controller) renderTouchAccessoryKey(p kit.Palette, key accessoryKey, still bool) {
	on, label := live.Of(func() bool { return key.on != nil && key.on() }), live.Of(key.label)
	btn := ui.ButtonBase().Key(key.id).Style(style.MinWidth(38), style.Height(40), style.Padding(0, 9), style.NoShrink(true),
		style.When(on, style.Shadow(style.BoxShadow{Y: 1, Blur: 4, Color: p.Accent.Alpha(0.18)}))).Label(label)
	fg := styleTouchKey(p, btn, on, still)
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(fg), style.SingleLine(true))
	})
	btn.OnClick(func() {
		if key.id == "term-key-dismiss-kb" {
			kit.PlayTouchHapticLight()
		} else {
			kit.PlayTouchHapticSelection()
		}
		key.onClick()
	})
}

// renderSimulatedMobileTouchBar shows the phone's keys under a desktop terminal,
// where the app runs as on a phone.
func (ctrl *Controller) renderSimulatedMobileTouchBar(p kit.Palette, v *BlockView) {
	ctrl.renderTouchAccessoryBar(p, &v.chrome.touchBarState, touchBarActions{
		SendKey: func(code rune, mods vt.KeyMod) {
			if mods&vt.ModCtrl != 0 && code >= 'a' && code <= 'z' {
				v.Term.Send([]byte{byte(code - 'a' + 1)})
				return
			}
			switch code {
			case vt.KeyEscape:
				v.Term.Send([]byte{0x1b})
			case vt.KeyTab:
				v.Term.Send([]byte{'\t'})
			case vt.KeyUp:
				v.Term.Send([]byte("\x1b[A"))
			case vt.KeyDown:
				v.Term.Send([]byte("\x1b[B"))
			case vt.KeyRight:
				v.Term.Send([]byte("\x1b[C"))
			case vt.KeyLeft:
				v.Term.Send([]byte("\x1b[D"))
			case vt.KeyEnter:
				v.Term.Send([]byte("\r"))
			}
		},
		SendText: func(text string) { v.Term.Send([]byte(text)) },
		Paste:    func(text string) { v.Term.Paste(text) },
		Focus:    v.RequestKeyboardFocus,
		Dismiss:  ctrl.host.BlurFocusedInputs,
	})
}
