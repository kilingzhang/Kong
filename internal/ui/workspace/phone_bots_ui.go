package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// RenderPhoneBotsTab renders the phone Bots tab: its top bar with New Bot,
// and the list of bots, which the bots UI draws.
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
		if w.UseTouchUI(c) {
			if rc := w.host.MobileRefreshControl(); rc != nil {
				if rc.Refreshing && w.PhoneShell.BotsScroll.Y > 1 {
					rc.Refreshing = false
				}
				if scroll.PullToRefresh(rc) {
					w.host.MobileTriggerRefresh()
				}
			}
		}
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
		w.renderPhoneBotsTopBar(c, phoneTabTopBarArgs{
			t: t, p: p, tx: w.host.Tx(c), vp: vp, topInset: topInset, rowH: rowH, disableMotion: kit.MotionDisabled(w.host.Motion(), c),
		})
	})
}

func (w *Controller) renderPhoneBotsTopBar(c *ui.Context, args phoneTabTopBarArgs) {
	t, p, tx, vp := args.t, args.p, args.tx, args.vp
	topInset, rowH, disableMotion := args.topInset, args.rowH, args.disableMotion
	bar := ui.Row(c.Key("phone-bots-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(topInset+rowH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := w.PhoneShell.BotsScroll.Y > 4
	if scrolled {
		kit.ApplyMobileTopBarFrostedGlass(c, bar, kit.PhonePageCanvas(t.Dark, p), w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
			Key:           "phone-bots-title",
			Title:         tx.MobileTabBots(),
			Theme:         t,
			Palette:       p,
			Running:       w.host.AnySessionRunning(),
			DisableMotion: disableMotion,
			Height:        w.TouchControlSize(c, 28),
			OnClick: func() {
				if w.PhoneShell.BotsScroll.Y > 1 {
					w.TouchHapticLight(c)
					w.scrollPhoneStateToTop(&w.PhoneShell.BotsScroll, disableMotion)
					c.Invalidate()
				}
			},
		})
		ui.Spacer(c)
		ui.Row(c.Key("phone-bots-top-actions")).Gap(kit.PhoneTopBarActionGap).
			Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-bots", disableMotion, kit.PhoneTopBarUtilityItem{
				Key:   "phone-bots-new",
				Label: tx.BotsNewBot(),
				Icon:  kit.AddIcon,
				OnClick: func() {
					w.TouchHapticSelection(c)
					w.host.MobileMeetBot()
				},
			})
		})
		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, "phone-bots-topbar-hairline", p)
		}
	})
}
