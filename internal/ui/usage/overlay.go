package usage

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// page is what the parts of the Usage page share. How it looks and is laid out
// are plain values: with other ones it is made anew.
type page struct {
	*Controller
	t  *ui.Theme
	p  kit.Palette
	tx locales.Messages
	// compact is a page narrower than two columns, phone one that fills a
	// phone's screen, and embedded the tab at the phone's home.
	compact, phone, embedded bool
}

// card is what one of the page's cards looks like, radius is how round it is on
// a wide page.
func (pg page) card(radius float32) s.Attr {
	bg, border, width := pg.p.SurfaceRaised, pg.p.Border, float32(1)
	if pg.compact {
		radius, width = kit.PhoneCardRadius, .5
		bg, border = kit.PhoneCardSurface(pg.t.Dark, pg.p)
	}
	return s.Of(s.Radius(radius), s.Background(bg), s.BorderWidth(width), s.BorderColor(border))
}

// canUsePageShortcuts tells while nothing covers the page.
func (u *Controller) canUsePageShortcuts() bool {
	return !u.Dialogs.ModelDialogOpen &&
		!u.Dialogs.PriceDialogOpen &&
		!u.HostData.RedeemDialogOpen &&
		!u.Magpie.address.open &&
		!u.host.PaletteOpen()
}

// connectedHosts are the devices of the page that can be asked.
func (u *Controller) connectedHosts() []string {
	return slices.DeleteFunc(slices.Clone(u.usageSelectedHostIDs()), func(sid string) bool {
		conn, _, _ := u.host.HostReady(sid)
		return !conn
	})
}

// tab is the shown metric as its place among usageMetrics, for the controls that
// turn to another.
func (u *Controller) tab() *ui.Signal[int] {
	return live.Via(
		func() int { return max(0, slices.Index(usageMetrics, u.metric())) },
		func(i int) {
			if i >= 0 && i < len(usageMetrics) {
				u.selectUsageMetric(usageMetrics[i])
			}
		})
}

func (pg page) dialogs() {
	pg.modelDialog()
	pg.priceDialog()
	pg.redeemDialog()
	pg.magpieAddressDialog()
}

// body scrolls what the tab shows. With tab, all of them stand beside each
// other, for a finger to turn.
func (pg page) body(tab *ui.Signal[int], pad func() s.Attr) {
	u := pg.Controller
	scroll := ui.ScrollView().Key("usage-body-scroll").TrackScroll(&u.Scroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	if kit.UsesTouchControls() {
		pulled := ui.NewSignal(false).OwnedWrite()
		scroll.PullToRefresh(pulled, u.refreshUsageActive)
		live.Sync(func() {
			if !u.Refreshing {
				pulled.Set(false)
			}
		})
	}
	gap := float32(20)
	if pg.compact {
		gap = 14
	}
	show := func(metric string) {
		switch metric {
		case "limits":
			pg.limits()
		case "magpie":
			pg.magpie()
		default:
			pg.overview(metric)
		}
	}
	scroll.Children(func() {
		if tab == nil {
			ui.Column().Style(s.Width(s.Fill), live.Style(pad), s.Gap(gap)).Children(func() { live.From(u.metric, show) })
			return
		}
		live.From(func() int { return len(u.usageMetricLabels(pg.tx)) }, func(n int) {
			u.pager.Pages(kit.PhonePages{
				Page: tab, Count: n, Scroll: &u.Scroll,
				MinH: func() float32 { return scroll.Size().Get().Height },
			}, func(i int, el ui.Element) {
				el.Style(live.Style(pad), s.Gap(gap))
				show(usageMetrics[i])
			})
		})
	})
}

// RenderPhoneTab renders Usage & Limits embedded inside the phone bottom dock shell.
func (u *Controller) RenderPhoneTab(t *ui.Theme, p kit.Palette, barHeight float32) {
	pg := page{Controller: u, t: t, p: p, tx: u.host.Tx(), compact: true, phone: true, embedded: true}
	var asked []string
	entered := false
	live.Sync(func() {
		u.askNewMagpies()
		if there := u.connectedHosts(); !entered || len(there) > 0 && !slices.Equal(there, asked) {
			entered, asked = true, there
			u.HostData.LimitsNow = time.Now()
			u.loadShownUsage()
		}
	})
	desktop := u.host.IsDesktopPlatform()
	rowH := kit.PhoneTopBarRowHeight
	if desktop {
		rowH = max(barHeight, rowH)
	}
	vp := live.Of(u.host.Viewport)
	ui.Column().Key("phone-usage-tab").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		live.Show(u.canUsePageShortcuts, func() { ui.Shortcut(ui.Cmd, ui.KeyR, u.refreshUsageActive) })
		tab := u.tab()
		pg.phoneBar(tab, rowH, func() s.Attr {
			return s.Padding(kit.PhoneTopSafeInset(vp(), desktop), 14+vp().SafeRight, 8, 14+vp().SafeLeft)
		})
		pg.body(tab, func() s.Attr {
			bottom, keyboard := kit.PhoneBottomInsets(vp())
			return s.Padding(6, 14+vp().SafeRight, kit.PhoneDockScrollPadBottom(vp(), bottom, keyboard), 14+vp().SafeLeft)
		})
		pg.dialogs()
	})
}

// RenderOverlay shows Usage & Limits over the window while it is open: as a
// dialog, or as a page of its own in a window as narrow as a phone.
func (u *Controller) RenderOverlay(t *ui.Theme, p kit.Palette) {
	tx := u.host.Tx()
	open := live.Field(func() *bool { return &u.Open })
	vp := live.Of(u.host.Viewport)
	ground := p.Canvas
	if u.host.Material() == 0 {
		ground, _ = u.host.PopoverSurface(t, p)
	}
	live.From(func() bool { return vp().IsCompactOrShort() }, func(phone bool) {
		pg := page{Controller: u, t: t, p: p, tx: tx, compact: true, phone: phone}
		if phone {
			kit.PageDialog(open, kit.PageOpts{Title: tx.UsageTitle(), Ground: ground.Alpha(1), Shade: kit.AdaptiveDialogScrimAlpha(t.Dark), Shut: u.Close}, func(ui.Element) {
				pg.window(func() s.Attr { return s.Padding(vp().SafeTop, vp().SafeRight, 0, vp().SafeLeft) },
					func() s.Attr { return s.Padding(14, 16, max(26, vp().SafeBottom+16), 16) })
			})
			return
		}
		wide := func() float32 { return min(1140, max(320, max(280, vp().UsableW)-48)) }
		high := func() float32 {
			return min(780, max(240, max(240, vp().UsableH)-48), max(240, vp().WindowH-vp().SafeTop-vp().SafeBottom-32))
		}
		kit.Dialog(open, kit.DialogOpts{
			Key: "usage-modal", Title: tx.UsageTitle(), Radius: 16, Ground: ground, Edge: p.BorderStrong,
			Shadow: s.BoxShadow{Y: 22, Blur: 56, Color: s.RGBA(0, 0, 0, 0.36)}, Shut: u.Close,
		}, func(panel ui.Element, _ kit.DialogRoom) {
			// The room a dialog leaves is wider at the top of the window: a page
			// stands in its middle.
			panel.Style(live.Style(func() s.Attr { return s.Of(s.Width(wide()), s.Height(high())) }), s.Margin(0, 0, 4, 0))
			live.From(func() bool { return wide() < 820 }, func(compact bool) {
				pg.compact = compact
				pad := s.Padding(20, 24, 32, 24)
				if compact {
					pad = s.Padding(14, 16, 26, 16)
				}
				pg.window(func() s.Attr { return s.Of() }, func() s.Attr { return pad })
			})
		})
	})
}

// window is the open page: its bar, what the tab shows and the dialogs over it.
func (pg page) window(edge, pad func() s.Attr) {
	u := pg.Controller
	live.Sync(u.askNewMagpies)
	live.Show(u.canUsePageShortcuts, pg.shortcuts)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), live.Style(edge)).OverlayShortcut(0, ui.KeyEscape, func() {
		// Escape leaves an opened day before it leaves the page.
		if !u.closeMagpieSpan() {
			u.Close()
		}
	}).Children(func() {
		if pg.phone {
			pg.phoneBar(u.tab(), 44, func() s.Attr { return s.Padding(6, 16, 10, 16) })
		} else {
			pg.bar(u.tab())
		}
		pg.body(nil, pad)
	})
	pg.dialogs()
}

func (pg page) shortcuts() {
	u := pg.Controller
	ui.Shortcut(ui.Cmd, ui.KeyU, u.Close)
	ui.Shortcut(ui.Cmd, ui.KeyR, u.refreshUsageActive)
	for i, key := range []ui.Key{ui.KeyC, ui.KeyT, ui.KeyL, ui.KeyM} {
		ui.Shortcut(0, key, func() { u.selectUsageMetric(usageMetrics[i]) })
	}
	for i, key := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4} {
		ui.Shortcut(ui.Cmd|ui.Shift, key, func() {
			if u.metric() != "limits" {
				u.selectUsageWindowDays(usagePeriods[i])
			}
		})
	}
}

// phoneBar is the bar of a phone's page, with the tabs and the filters under its
// title.
func (pg page) phoneBar(tab *ui.Signal[int], rowH float32, pad func() s.Attr) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	bar := ui.Column().Key("usage-topbar").Style(s.Width(s.Fill), s.NoShrink(true))
	if !pg.embedded {
		bar.Style(s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(p.Border))
	}
	bar.Children(func() {
		if pg.embedded {
			live.Show(func() bool { return u.Scroll.Y() > 2 }, func() {
				veil := ui.Box().Style(s.Position(s.Absolute), s.Insets(0)).PassThrough(true).IgnoreInput(true)
				kit.ApplyMobileTopBarFrostedGlass(veil, kit.PhonePageCanvas(pg.t.Dark, p))
				kit.PhoneHomeTopBarScrollHairline(p)
			})
		}
		ui.Column().Style(s.Width(s.Fill), live.Style(pad), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(rowH), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				gap, bleed := float32(2), float32(-6)
				if pg.embedded {
					gap, bleed = kit.PhoneTopBarActionGap, kit.PhoneTopBarActionRightBleed
					kit.PhoneHomeTopBarTitle(kit.PhoneHomeTopBarTitleOpts{
						Key: "phone-usage-title", Title: tx.MobileTabUsage(), Theme: pg.t, Palette: p,
						Running: live.Of(u.host.AnySessionRunning), DisableMotion: kit.MotionContextDisabled(), Height: kit.WorkspaceControlSize(28),
						OnClick: func() {
							if u.Scroll.Y() > 1 {
								kit.PlayTouchHapticLight()
								u.ScrollToTop()
							}
						},
					})
				} else {
					ui.Text(tx.UsageTitle()).Style(s.FontSize(kit.FontTitle), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
				}
				ui.Row().Key("phone-usage-top-actions").Style(s.Gap(gap), s.Margin(0, bleed, 0, 0), s.Align(s.Center)).Children(pg.actions)
			})
			pg.metrics("usage-metric-seg-phone", tab, s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				pg.filters()
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(pg.periods)
			})
		})
	})
}

// bar is the bar of the page in a dialog: one line.
func (pg page) bar(tab *ui.Signal[int]) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	ui.Row().Key("usage-topbar").Style(s.Width(s.Fill), s.NoShrink(true), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(p.Border), s.MinHeight(48.5), s.Padding(8, 16), s.Gap(10), s.Align(s.Center)).Children(func() {
		pg.filters()
		if !pg.compact {
			live.Show(func() bool { return u.metric() != "limits" }, func() {
				ui.Text(live.Of(func() string { return u.shownDays(tx) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Shrink(1))
			})
		}
		ui.Box().Style(s.Grow(1))
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			pg.periods()
			pg.metrics("usage-metric-seg", tab)
			pg.actions()
		})
	})
}

// shownDays says what days the numbers are of.
func (u *Controller) shownDays(tx locales.Messages) string {
	if n := len(u.Magpie.opened); n > 0 && u.metric() == "magpie" {
		return u.Magpie.opened[n-1].title(tx)
	}
	win := u.shownWindow()
	if win.Resolution == kongproto.ResolutionHour {
		return tx.UsageDateRange(usageFormatDateTimeShort(win.SinceTime.Format(time.RFC3339), tx), usageFormatDateTimeShort(win.UntilTime.Format(time.RFC3339), tx))
	}
	return tx.UsageDateRange(usageFormatDayLabel(win.SinceDay, tx), usageFormatDayLabel(win.UntilDay, tx))
}

// metrics are the page's tabs.
func (pg page) metrics(key string, tab *ui.Signal[int], look ...s.Attr) {
	live.View(func() {
		usageSegmented(key, tab, live.Read(func() []string { return pg.usageMetricLabels(pg.tx) })...).Style(look...)
	})
}

func usageSegmented(key string, value *ui.Signal[int], labels ...string) ui.Element {
	return kit.SegmentedControlBase(key, kit.MotionControlAnim(kit.MotionContextMode()), 10, false, value, labels...)
}
