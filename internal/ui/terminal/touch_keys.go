package terminal

import (
	"math"
	"unicode/utf8"

	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

const terminalMobileMinCols = 80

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

type termMobileRowMetricKey struct{}

type termMobileRowMetricCache struct {
	family string
	size   float32
	lineH  float32
	effLH  float32
	rowH   float32
}

// mobileRowMetrics returns a generous line height factor and row box height
// that accommodate emoji and powerline symbols without clipping descenders.
func mobileRowMetrics(c *ui.Context, family string, fontSize, lineHeight float32) (effLineHeight, rowH float32) {
	if fontSize <= 0 {
		fontSize = kit.FontBody
	}
	effLineHeight = max(lineHeight, 1.35)
	if c != nil {
		mc := ui.Local(c.Root(), termMobileRowMetricKey{}, func() termMobileRowMetricCache {
			return termMobileRowMetricCache{}
		})
		if mc.family == family && mc.size == fontSize && mc.lineH == lineHeight && mc.rowH > 0 {
			return mc.effLH, mc.rowH
		}
		h := fontSize * effLineHeight
		_, asciiH := c.MeasureText(0, ui.Span{Text: "Mg", Font: family, Size: fontSize})
		_, emojiH := c.MeasureText(0, ui.Span{Text: "Mg🐹", Font: family, Size: fontSize})
		h = max(h, max(asciiH, emojiH)+4)
		rowH = float32(math.Ceil(float64(max(h, fontSize+6))))
		*mc = termMobileRowMetricCache{
			family: family, size: fontSize, lineH: lineHeight,
			effLH: effLineHeight, rowH: rowH,
		}
		return effLineHeight, rowH
	}
	h := fontSize * effLineHeight
	return effLineHeight, float32(math.Ceil(float64(max(h, fontSize+6))))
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
	Focused  bool
	SendKey  func(code rune, mods vt.KeyMod)
	SendText func(text string)
	Paste    func(text string)
	Focus    func()
	Dismiss  func()
}

type accessoryItem struct {
	id      string
	label   string
	active  bool
	onClick func()
}

func (ctrl *Controller) renderTouchAccessoryBar(c *ui.Context, p kit.Palette, st *TouchState, act touchBarActions) {
	if st == nil {
		return
	}
	st.ensureDefaults()
	tx := ctrl.host.Tx(c)
	services := c.Services()
	_, _, safeBottom, _ := c.SafeArea()
	kbOpen := safeBottom >= kit.KeyboardIMEThreshold && act.Focused

	colsLabel := tx.TerminalKeyCols80()
	colsActive := false
	if !st.FitScreenCols {
		colsLabel = tx.TerminalKeyColsFit()
		colsActive = true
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

	items := []accessoryItem{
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
		{id: "term-key-cols", label: colsLabel, active: colsActive, onClick: func() {
			st.FitScreenCols = !st.FitScreenCols
			c.Invalidate()
		}},
	}
	if !kbOpen {
		items = append(items, accessoryItem{
			id: "term-key-dismiss-kb", label: tx.TerminalKeyDismissKB(), onClick: func() {
				if act.Dismiss != nil {
					act.Dismiss()
				}
			},
		})
	}

	disableMotion := ctrl.host.MotionDisabled(c)
	barWrap := ui.Row(c.Key("term-touch-bar-wrap")).FillWidth().Height(52).Padding(0, 0, 2, 0).Shrink(0).
		AlignItems(ui.Center).Background(p.SurfaceSubtle).BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
	barWrap.Children(func() {
		barScroll := ui.ScrollHorizontal(c.Key("term-touch-accessory")).Grow(1).MinWidth(0).FillHeight().
			TrackScroll(&st.scroll)
		kit.ApplyHorizontalScrollFadeMask(barScroll, &st.scroll)
		barScroll.Children(func() {
			ui.Row(c).Padding(5, 18, 5, 8).Gap(5).AlignItems(ui.Center).Children(func() {
				for _, it := range items {
					ctrl.renderTouchAccessoryButton(c, p, it, disableMotion)
				}
			})
		})

		kbLabel := tx.TerminalInput()
		kbIcon := kit.MobileKeyboardIcon
		if kbOpen {
			kbLabel = tx.TerminalKeyDismissKB()
			kbIcon = kit.MobileKeyboardDismissIcon
		}
		ui.Box(c.Key("term-key-kb-sep")).Width(0.5).Height(26).Shrink(0).Background(p.Border)
		kbBtn := ui.ButtonBase(c.Key("term-key-kb")).Size(44, 40).Margin(0, 8, 0, 6).Radius(9).
			Center().Shrink(0).KeepFocus().Role(ui.RoleButton).Label(kbLabel).Tooltip(kbLabel).AccessSelected(kbOpen)
		kbFg := p.Text
		if kbOpen {
			kbBtn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.55))
			kbFg = p.AccentOnContainer
		} else if kbBtn.Pressed() {
			kbBtn.Background(p.Pressed).Border(0.5, p.Border)
		} else {
			kbBtn.Background(p.SurfaceRaised).Border(0.5, p.Border)
		}
		kit.ApplyTouchPressScale(c, kbBtn, 0.93, disableMotion)
		kbBtn.Children(func() {
			kbIcon.StandardView(c, kbFg)
		})
		kbBtn.OnClick(func() {
			if kbOpen {
				ctrl.host.TouchHapticLight(c)
				if act.Dismiss != nil {
					act.Dismiss()
				}
				return
			}
			ctrl.host.TouchHapticSelection(c)
			if act.Focus != nil {
				act.Focus()
			}
		})
	})
}

func (ctrl *Controller) renderTouchAccessoryButton(c *ui.Context, p kit.Palette, item accessoryItem, disableMotion bool) {
	btn := ui.ButtonBase(c.Key(item.id)).MinWidth(38).Height(40).Padding(0, 9).Radius(9).
		Center().Shrink(0).KeepFocus().Role(ui.RoleButton).Label(item.label).AccessSelected(item.active)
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
		ui.Text(c, item.label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		if item.id == "term-key-dismiss-kb" {
			ctrl.host.TouchHapticLight(c)
		} else {
			ctrl.host.TouchHapticSelection(c)
		}
		if item.onClick != nil {
			item.onClick()
		}
	})
}

func (ctrl *Controller) renderSimulatedMobileTouchBar(c *ui.Context, p kit.Palette, v *BlockView) {
	if v == nil || v.Term == nil {
		return
	}
	ctrl.renderTouchAccessoryBar(c, p, &v.chrome.touchBarState, touchBarActions{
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
		Focus:    func() { v.RequestKeyboardFocus(c) },
		Dismiss:  func() { ctrl.host.BlurFocusedInputs(c) },
	})
}
