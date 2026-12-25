package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// RenderPhoneBotsTab renders the phone Bots tab: its top bar and the list of
// bots, which the bots UI draws. New Bot is the orb of the dock.
func (w *Controller) RenderPhoneBotsTab(c *ui.Context, t *ui.Theme, p kit.Palette, barHeight float32) {
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)
	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	totalTopH := topInset + rowH
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)

	ui.Box(c.Key("phone-bots-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		scroll := ui.Scroll(c.Key("phone-bots-scroll")).Absolute().Top(totalTopH).Right(0).Bottom(0).Left(0).
			TrackScroll(&w.PhoneShell.BotsScroll).ScrollbarAxes(false, true)
		w.pullToRefresh(c, scroll, &w.PhoneShell.BotsScroll)
		scroll.Children(func() {
			ui.Column(c.Key("phone-bots-content")).FillWidth().MinWidth(0).
				Padding(4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(10).Children(func() {
				w.host.MobileRenderBots(c, p)
			})
		})
		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-bots-bottom-edge", kit.PhonePageCanvas(t.Dark, p), dockFadeH, w.IsDesktopPlatform(), w.host.Material() == 0)
		}
		tx := w.host.Tx(c)
		w.renderPhoneTabTopBar(c, "phone-bots", tx.MobileTabBots(), &w.PhoneShell.BotsScroll, phoneTabTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: rowH, disableMotion: kit.MotionDisabled(w.host.Motion(), c),
		})
	})
}
