package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// selectionBar is the bar with what can be done with selected text, which
// stands beside it.
type selectionBar struct {
	look
	Blk *kit.UIBlock
	// Pv is the pane of the chat the text is in, nil for other text.
	Pv *PaneView
	// Key names the pane.
	Key string
	// Now is what is selected, without Text for nothing.
	Now func() ChatSelectionContext
	// Rects is where it shows in the window.
	Rects func() []ui.Rect
	// Popup is the translation asked for, Shut puts it away and Again asks for
	// it again.
	Popup       func() *translationui.SelectionPopup
	Shut, Again func()
}

const (
	selectionBarInset = float32(8)
	selectionBarGap   = float32(5)
)

// selectionBarSize is how large the bar and its buttons are.
type selectionBarSize struct {
	// away is how far from the text it stands.
	away, high, padX, radius, font float32
	touch                          bool
}

func (b selectionBar) size() selectionBarSize {
	if kit.UsesTouchControls() || !b.Host.IsDesktopPlatform() {
		// Clear of the knob of the system's selection handle, which the bar must
		// not cover, and as high as the other floating pills.
		return selectionBarSize{18, mobileFloatingPillH, 12, mobileFloatingPillH / 2, kit.FontBody, true}
	}
	return selectionBarSize{selectionBarGap, 24, selectionBarInset, 8, kit.FontLabel, false}
}

// render has the bar over host while there is something selected.
func (b selectionBar) render(host ui.Element) {
	tones := b.Tones
	b.Host.Translation().RenderSelectionPopup(host, translationui.SelectionPopupOpts{
		P: b.P, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBg: tones.CardBg, CardBorder: tones.CardBorder,
		PopoverBorder: b.surf().PopoverBorder, Tx: b.Tx, Key: b.Key, Popup: b.Popup, Dismiss: b.Shut, Retry: b.Again,
	})
	live.From(func() []ChatSelectionAction {
		now := b.Now()
		if now.Text == "" && now.Citation == nil {
			return nil
		}
		return b.collectChatSelectionActions(b.Tx, b.Blk, b.Pv, now)
	}, func(actions []ChatSelectionAction) {
		if len(actions) > 0 {
			b.bar(host, actions)
		}
	})
}

// do runs an action on what is selected by then.
func (b selectionBar) do(id string) {
	now := b.Now()
	now.Bounds = around(b.Rects())
	now.Bounds.W, now.Bounds.H = max(1, now.Bounds.W), max(1, now.Bounds.H)
	for _, act := range b.collectChatSelectionActions(b.Tx, b.Blk, b.Pv, now) {
		if act.ID == id && !act.Disabled && act.OnInvoke != nil {
			act.OnInvoke(b.Blk, b.Pv, now)
			return
		}
	}
}

// selectionBarPlace is where the bar is in its pane.
type selectionBarPlace struct {
	x, y  float32
	shown bool
}

func (b selectionBar) bar(host ui.Element, actions []ChatSelectionAction) {
	z := b.size()
	full, small := float32(len(actions)-1), float32(len(actions)-1)
	for _, act := range actions {
		words := ui.ShapeText(act.Label, s.Of(s.FontSize(z.font), s.FontWeight(kit.WeightMedium)), 0).Width + 2*z.padX
		if act.Icon == nil {
			full, small = full+words, small+words
			continue
		}
		full += words + kit.UIIconSize + selectionBarGap
		small += kit.UIIconSize + 2*z.padX
	}
	iconsOnly := func() bool { return full > host.Size().Get().Width-2*selectionBarInset }
	place := func() selectionBarPlace {
		if iconsOnly() {
			return b.place(host, z, small)
		}
		return b.place(host, z, full)
	}
	// The text moves as it is scrolled, grows or is selected further, without
	// this hearing of it.
	at := ui.NewSignal(ui.Untrack(place))
	ui.AfterFrame(func() {
		live.Quiet()
		at.Set(place())
	})
	ui.Show(func() bool { return at.Get().shown }, func() {
		ui.Row().KeepFocus().Style(
			s.Position(s.Absolute), s.Left(func() float32 { return at.Get().x }), s.Top(func() float32 { return at.Get().y }), s.ZIndex(30),
			s.Height(z.high), s.Radius(z.radius), s.Overflow(s.Clip), s.Background(b.P.SurfaceRaised), s.BorderWidth(1), s.BorderColor(b.P.Text.Alpha(0.14)),
			s.Shadow(s.BoxShadow{Y: 3, Blur: 8, Color: s.RGBA(0, 0, 0, 0.18)}),
		).Children(func() {
			for i, act := range actions {
				if i > 0 {
					ui.Box().Style(s.Width(0.5), s.Height(max(10, z.high-10)), s.Background(b.P.Text.Alpha(0.14)), s.NoShrink(true))
				}
				b.button(act, z, iconsOnly)
			}
		})
	})
}

func (b selectionBar) button(act ChatSelectionAction, z selectionBarSize, iconsOnly func() bool) {
	p, ink := b.P, b.P.Text
	if act.Accent && !act.Disabled {
		ink = p.AccentOnContainer
	}
	over := func(c s.Color) s.Attr { return s.Background(c.Over(p.SurfaceRaised)) }
	btn := ui.ButtonBase().KeepFocus().Label(act.Label).Tooltip(kit.FirstNonEmptyString(act.Tooltip, act.Label)).Disabled(act.Disabled).OnClick(func() { b.do(act.ID) })
	btn.Style(s.Height(z.high-2), s.PaddingX(z.padX), s.Gap(selectionBarGap), s.NoShrink(true), s.Background(p.SurfaceRaised), s.Hover(over(p.Hover)), s.Pressed(over(p.Pressed)))
	btn.Children(func() {
		words := func() {
			ui.Text(act.Label).Style(s.FontSize(z.font), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
		}
		if act.Icon == nil {
			words()
			return
		}
		act.Icon.StandardView(ink)
		ui.Show(iconsOnly, func() {}, words)
	})
}

// place is where a bar of that width goes: under the end of the text, or over
// it where there is no room.
func (b selectionBar) place(host ui.Element, z selectionBarSize, width float32) selectionBarPlace {
	pane := host.LayoutBounds()
	if pane.W <= 0 || pane.H <= 0 {
		return selectionBarPlace{}
	}
	var rects []ui.Rect
	for _, r := range b.Rects() {
		if r.Y+r.H >= pane.Y && r.Y <= pane.Y+pane.H {
			rects = append(rects, r)
		}
	}
	if len(rects) == 0 {
		return selectionBarPlace{}
	}
	const inset = selectionBarInset
	last, all := rects[len(rects)-1], around(rects)
	x := last.X + last.W - pane.X
	y := last.Y + last.H + z.away - pane.Y
	if z.touch {
		x = all.X + all.W/2 - pane.X - width/2
		y = all.Y + all.H + z.away - pane.Y
	}
	if y+z.high+inset > pane.H {
		y = last.Y - z.high - z.away - pane.Y
		if z.touch {
			// Over the system's own bar above the selection, else as low as it goes.
			if y = all.Y - z.high - 56 - pane.Y; y < inset {
				y = pane.H - z.high - inset
			}
		}
	}
	return selectionBarPlace{
		x:     max(inset, min(x, pane.W-width-inset)),
		y:     max(inset, min(y, max(inset, pane.H-z.high-inset))),
		shown: true,
	}
}
