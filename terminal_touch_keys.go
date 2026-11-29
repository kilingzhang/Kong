package main

import (
	"unicode/utf8"

	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const terminalMobileMinCols = 80

// terminalTouchState tracks sticky modifier keys and viewport wrapping mode for
// the shared mobile terminal accessory bar.
type terminalTouchState struct {
	Control       bool
	Alt           bool
	FitScreenCols bool
	scroll        ui.ScrollState
}

// terminalMobileCols chooses either the screen-fit column count or at least 80
// columns so TUI tables and structured CLI output do not wrap awkwardly on
// narrow phone viewports.
func terminalMobileCols(availW, cellW float32, fitScreenCols bool) int {
	screenCols := max(1, int(availW/max(cellW, 1)))
	if fitScreenCols {
		return screenCols
	}
	return max(terminalMobileMinCols, screenCols)
}

func (s *terminalTouchState) consumeModifiers() vt.KeyMod {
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
func (s *terminalTouchState) dispatchTextInput(text string, sendKey func(rune, vt.KeyMod), sendText func(string)) {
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

type terminalTouchBarActions struct {
	SendKey  func(code rune, mods vt.KeyMod)
	SendText func(text string)
	Paste    func(text string)
	Focus    func()
	Dismiss  func()
}

type terminalAccessoryItem struct {
	id      string
	label   string
	active  bool
	onClick func()
}

func (a *app) renderTerminalTouchAccessoryBar(c *ui.Context, p kit.Palette, st *terminalTouchState, act terminalTouchBarActions) {
	if st == nil {
		return
	}
	tx := a.tx(c)
	services := c.Services()
	colsLabel := tx.TerminalKeyColsFit()
	if st.FitScreenCols {
		colsLabel = tx.TerminalKeyCols80()
	}
	sendSpecial := func(code rune, extra vt.KeyMod) {
		mods := st.consumeModifiers() | extra
		if act.SendKey != nil {
			act.SendKey(code, mods)
		}
		if act.Focus != nil {
			act.Focus()
		}
	}
	sendLiteral := func(text string) {
		if st.Control || st.Alt {
			r, _ := utf8.DecodeRuneInString(text)
			mods := st.consumeModifiers()
			if act.SendKey != nil {
				act.SendKey(r, mods)
			}
		} else if act.SendText != nil {
			act.SendText(text)
		}
		if act.Focus != nil {
			act.Focus()
		}
	}

	items := []terminalAccessoryItem{
		{id: "term-key-esc", label: tx.TerminalKeyEscape(), onClick: func() { sendSpecial(vt.KeyEscape, 0) }},
		{id: "term-key-tab", label: tx.TerminalKeyTab(), onClick: func() { sendSpecial(vt.KeyTab, 0) }},
		{id: "term-key-ctrl", label: tx.TerminalKeyControl(), active: st.Control, onClick: func() {
			st.Control = !st.Control
			if act.Focus != nil {
				act.Focus()
			}
		}},
		{id: "term-key-alt", label: tx.TerminalKeyAlt(), active: st.Alt, onClick: func() {
			st.Alt = !st.Alt
			if act.Focus != nil {
				act.Focus()
			}
		}},
		{id: "term-key-ctrl-c", label: tx.TerminalKeyCtrlC(), onClick: func() { sendSpecial('c', vt.ModCtrl) }},
		{id: "term-key-ctrl-d", label: tx.TerminalKeyCtrlD(), onClick: func() { sendSpecial('d', vt.ModCtrl) }},
		{id: "term-key-up", label: "↑", onClick: func() { sendSpecial(vt.KeyUp, 0) }},
		{id: "term-key-down", label: "↓", onClick: func() { sendSpecial(vt.KeyDown, 0) }},
		{id: "term-key-left", label: "←", onClick: func() { sendSpecial(vt.KeyLeft, 0) }},
		{id: "term-key-right", label: "→", onClick: func() { sendSpecial(vt.KeyRight, 0) }},
		{id: "term-key-slash", label: "/", onClick: func() { sendLiteral("/") }},
		{id: "term-key-dash", label: "-", onClick: func() { sendLiteral("-") }},
		{id: "term-key-pipe", label: "|", onClick: func() { sendLiteral("|") }},
		{id: "term-key-tilde", label: "~", onClick: func() { sendLiteral("~") }},
		{id: "term-key-paste", label: tx.TerminalKeyPaste(), onClick: func() {
			if clip := services.ReadClipboard(); clip != "" && act.Paste != nil {
				act.Paste(clip)
			}
			if act.Focus != nil {
				act.Focus()
			}
		}},
		{id: "term-key-cols", label: colsLabel, active: st.FitScreenCols, onClick: func() {
			st.FitScreenCols = !st.FitScreenCols
			c.Invalidate()
		}},
		{id: "term-key-dismiss-kb", label: tx.TerminalKeyDismissKB(), onClick: func() {
			if act.Dismiss != nil {
				act.Dismiss()
			}
		}},
	}

	disableMotion := a.agentMotionDisabled(c)
	barScroll := ui.ScrollHorizontal(c.Key("term-touch-accessory")).FillWidth().Height(50).Shrink(0).
		TrackScroll(&st.scroll).
		Background(p.SurfaceSubtle).BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
	kit.ApplyHorizontalScrollFadeMask(barScroll, &st.scroll)
	barScroll.Children(func() {
		ui.Row(c).Padding(4, 6).Gap(5).AlignItems(ui.Center).Children(func() {
			for _, it := range items {
				item := it
				btn := ui.ButtonBase(c.Key(item.id)).MinWidth(42).Height(42).Padding(0, 11).Radius(9).
					Center().Shrink(0).KeepFocus().Label(item.label).AccessSelected(item.active)
				fg := p.Text
				if item.active {
					btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.55)).
						Shadow(0, 1, 4, 0, p.Accent.Alpha(0.18))
					fg = p.AccentOnContainer
				} else if btn.Pressed() {
					btn.Background(p.Pressed).Border(0.5, p.Border)
				} else {
					btn.Background(p.SurfaceRaised).Border(0.5, p.Border)
				}
				kit.ApplyTouchPressScale(c, btn, 0.93, disableMotion)
				btn.Children(func() {
					ui.Text(c, item.label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
				})
				btn.OnClick(func() {
					if item.id == "term-key-dismiss-kb" {
						a.touchHapticLight(c)
					} else {
						a.touchHapticSelection(c)
					}
					if item.onClick != nil {
						item.onClick()
					}
				})
			}
		})
	})
}

func (a *app) renderSimulatedMobileTerminalTouchBar(c *ui.Context, p kit.Palette, v *terminalBlockView) {
	if v == nil || v.term == nil {
		return
	}
	a.renderTerminalTouchAccessoryBar(c, p, &v.chrome.touchBarState, terminalTouchBarActions{
		SendKey: func(code rune, mods vt.KeyMod) {
			if mods&vt.ModCtrl != 0 && code >= 'a' && code <= 'z' {
				v.term.Send([]byte{byte(code - 'a' + 1)})
				return
			}
			switch code {
			case vt.KeyEscape:
				v.term.Send([]byte{0x1b})
			case vt.KeyTab:
				v.term.Send([]byte{'\t'})
			case vt.KeyUp:
				v.term.Send([]byte("\x1b[A"))
			case vt.KeyDown:
				v.term.Send([]byte("\x1b[B"))
			case vt.KeyRight:
				v.term.Send([]byte("\x1b[C"))
			case vt.KeyLeft:
				v.term.Send([]byte("\x1b[D"))
			case vt.KeyEnter:
				v.term.Send([]byte("\r"))
			}
		},
		SendText: func(text string) { v.term.Send([]byte(text)) },
		Paste:    func(text string) { v.term.Paste(text) },
		Focus: func() {
			v.staging.focusBind = true
			v.viewHandle.Focus(c)
		},
		Dismiss: func() { a.blurFocusedInputs(c) },
	})
}
