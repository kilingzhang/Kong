package remotedesktop

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// On a phone the computer goes on in a small card over the chat, which the user
// can move about.

const (
	rdCardW, rdCardH = float32(184), float32(138)
	rdCardEdge       = float32(12)
)

// rdCardPlace is where the card stands before the user moves it, from the
// window's right and lower edges, and how far it can go from there.
type rdCardPlace struct {
	right, bottom float32
	reach         ui.Rect
}

func rdCardPlaceIn(window ui.Size, safe ui.Insets) rdCardPlace {
	at := rdCardPlace{right: safe.Right + rdCardEdge, bottom: max(116, safe.Bottom+96)}
	x, y := window.Width-at.right-rdCardW, window.Height-at.bottom-rdCardH
	left, top := min(x, safe.Left+rdCardEdge), min(y, max(12, safe.Top+8))
	low := max(top, window.Height-max(16, safe.Bottom+12)-rdCardH)
	at.reach = ui.Rect{X: left - x, Y: top - y, W: x - left, H: low - top}
	return at
}

// hold keeps the card in the window, which may have turned.
func (at rdCardPlace) hold(off ui.Point) ui.Point {
	return ui.Point{X: max(at.reach.X, min(at.reach.X+at.reach.W, off.X)), Y: max(at.reach.Y, min(at.reach.Y+at.reach.H, off.Y))}
}

// renderRDCard shows the computer in the card.
func (r *Controller) renderRDCard(p kit.Palette, st *remoteDesktopState) {
	c, tx, ch := ui.Current(), r.host.Tx(), remoteDesktopChrome(p)
	place := ui.NewMemo(func() rdCardPlace { return rdCardPlaceIn(c.Size().Get(), c.SafeArea().Get()) }).Get
	reach := &ui.Rect{}
	ui.Watch(place, func(now, _ rdCardPlace) {
		*reach = now.reach
		r.cardAt.Set(now.hold(r.cardAt.Peek()))
	})
	settle := kit.MotionInstantDrag
	if !kit.MotionContextDisabled() {
		settle = kit.MotionDragSettleAnimForMode(kit.MotionContextMode())
	}
	name := live.Of(func() string { return kit.FirstDisplayHostLabelOr(tx.RemoteDesktopTitle(), st.label) })
	ui.Overlay(func() {
		card := ui.Column().Key("rd-mobile-inthread-pip").Style(s.Position(s.Absolute), s.Right(func() float32 { return place().right }), s.Bottom(func() float32 { return place().bottom }), s.ZIndex(900),
			rdSize(rdCardW, rdCardH), s.Radius(14), s.Overflow(s.Clip), s.Background(s.RGBA(17, 19, 27, .94)), rdRim(rdWhite.Alpha(.18)), s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, .45)}))
		card.Draggable(r.cardAt, ui.DraggableOptions{Bounds: reach, Animation: settle})
		card.Children(func() {
			ui.Row().Key("rd-mobile-pip-header").Style(s.Height(28), s.NoShrink(true), s.Padding(0, 4, 0, 8), s.Gap(5), s.Background(ch.barBg), s.BorderWidth(0, 0, .5, 0), s.BorderColor(ch.pillBorder)).Children(func() {
				kit.RenderStatusDot(6, live.Of(func() s.Color {
					switch {
					case st.residency.reconnecting || st.phase == remoteDesktopConnecting:
						return ch.amber
					case st.phase == remoteDesktopStreaming:
						return ch.emerald
					}
					return ch.info
				}))
				ui.Text(name).Style(rdWords(kit.FontCaption, kit.WeightStrong, ch.fgPrimary), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
				ui.ButtonBase().Key("rd-mobile-pip-close").Label(tx.MobileRDPiPClose()).Style(rdSize(24, 24), s.NoShrink(true), s.Radius(12), rdCenter(), s.Background(ch.pillBg)).OnClick(func() {
					kit.PlayTouchHapticLight()
					r.ParkActiveToBackground()
				}).Children(func() { kit.CloseIcon.View(12, ch.fgMuted) })
			})
			r.renderRDCardPicture(ch, tx, st, card)
			ui.Row().Key("rd-mobile-pip-actions").Style(s.Height(34), s.NoShrink(true), s.Padding(3, 6), s.Gap(6), s.Background(ch.barBg), s.BorderWidth(.5, 0, 0, 0), s.BorderColor(ch.pillBorder)).Children(func() {
				button := func(key, label string, ground, col s.Color, press func()) {
					ui.ButtonBase().Key(key).Label(label).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(28), s.Padding(0, 6), s.Radius(7), rdCenter(), s.Background(ground), rdInk(kit.FontCaption, kit.WeightStrong, col)).
						OnClick(func() {
							kit.PlayTouchHapticSelection()
							press()
						}).Children(func() { rdLabel(label) })
				}
				button("rd-mobile-pip-snap", tx.MobileRDPiPSendSnap(), ch.accent, rdWhite, func() { r.sendMobilePiPSnapshot(st, name()) })
				button("rd-mobile-pip-expand", tx.MobileRDPiPExpand(), ch.pillBg, ch.fgPrimary, func() { r.exitRDFloatingPiP(st) })
			})
		})
	})
}

func (r *Controller) renderRDCardPicture(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, card ui.Element) {
	box := ui.Box().Key("rd-mobile-pip-preview").Style(s.Grow(1), s.MinHeight(0), s.Background(ch.stageBg), s.Overflow(s.Clip)).Children(func() {
		live.From(st.lastPicture, func(pic rdPicture) {
			switch {
			case pic.surface != nil:
				ui.NativeView(pic.surface).Style(rdFill())
			case pic.bitmap != nil:
				ui.Image(pic.bitmap).Fit(ui.Contain).Style(rdFill())
			default:
				ui.Column().Style(rdFill(), rdCenter(), s.Gap(4), s.Padding(6)).Children(func() {
					kit.WSRemoteDesktopIcon.StandardView(ch.fgMuted)
					live.Show(func() bool { return st.residency.reconnecting }, func() {
						ui.Text(tx.RemoteDesktopStatusReconnecting()).Style(s.FontSize(kit.FontMicro), s.TextColor(ch.amber), s.SingleLine(true), s.Ellipsis("…"))
					})
				})
			}
		})
		// The system's own view would take the fingers that move the card.
		ui.Box().Key("rd-mobile-pip-hit").Style(rdCover())
	})
	// The card itself hears the double tap, or it could not be dragged from here.
	card.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 && box.LayoutBounds().Contains(ev.Window) {
			r.exitRDFloatingPiP(st)
		}
	})
}
