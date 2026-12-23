package usage

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type usageShareSegment struct {
	key        string
	label      string
	value      float64
	valueLabel string
	color      ui.Color
}

func usageCardSurface(dark bool, p kit.Palette, compact bool) (bg, border ui.Color) {
	if compact {
		return kit.PhoneCardSurface(dark, p)
	}
	return p.SurfaceRaised, p.Border
}

func usageCardBorderWidth(compact bool) float32 {
	if compact {
		return 0.5
	}
	return 1
}

type usageTopbarRenderArgs struct {
	t         *ui.Theme
	p         kit.Palette
	tx        locales.Messages
	win       kongproto.Window
	compact   bool
	phone     bool
	embedded  bool
	topInset  float32
	rowH      float32
	safeLeft  float32
	safeRight float32
}

type usageBodyRenderArgs struct {
	t              *ui.Theme
	p              kit.Palette
	tx             locales.Messages
	win            kongproto.Window
	merged         kongproto.MergedUsage
	summaryLoading bool
	compact        bool
	padTop         float32
	padRight       float32
	padBottom      float32
	padLeft        float32
}

type embeddedUsageFetchState struct {
	entered      bool
	connectedSig uint64
}

func (u *Controller) canUsePageShortcuts() bool {
	return !u.Dialogs.ModelDialogOpen &&
		!u.Dialogs.PriceDialogOpen &&
		!u.Dialogs.HubsDialogOpen &&
		!u.HostData.RedeemDialogOpen &&
		!u.host.PaletteOpen()
}

func (u *Controller) embeddedConnectedHostsSig() uint64 {
	var sig uint64 = 14695981039346656037
	hasConnected := false
	for _, sid := range u.usageSelectedHostIDs() {
		conn, _, _ := u.host.HostReady(sid)
		if !conn {
			continue
		}
		hasConnected = true
		for i := 0; i < len(sid); i++ {
			sig ^= uint64(sid[i])
			sig *= 1099511628211
		}
		sig ^= 0xff
		sig *= 1099511628211
	}
	if !hasConnected {
		return 0
	}
	return sig
}

func (u *Controller) ensureEmbeddedUsageFetched(host ui.Element) {
	st := ui.Local(host, "usage-tab-fetch-state", func() embeddedUsageFetchState {
		return embeddedUsageFetchState{}
	})
	connSig := u.embeddedConnectedHostsSig()
	if !st.entered || (connSig != 0 && connSig != st.connectedSig) {
		st.entered = true
		st.connectedSig = connSig
		u.HostData.LimitsNow = time.Now()
		u.loadShownUsage()
	}
}

func (u *Controller) renderUsageSubDialogs(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	win kongproto.Window,
	merged kongproto.MergedUsage,
) {
	u.renderUsageModelDialog(c, t, p, tx, win, merged)
	u.renderUsagePriceOverridesDialog(c, t, p, tx)
	u.renderUsageLimitSourcesDialog(c, t, p, tx)
	u.renderUsageRedeemDialog(c, t, p, tx)
}

func (u *Controller) renderUsageScrollBody(c *ui.Context, args usageBodyRenderArgs) {
	t, p, tx, win, merged := args.t, args.p, args.tx, args.win, args.merged
	up := u.host.UsagePrefs()
	uScroll := ui.Scroll(c.Key("usage-body-scroll")).TrackScroll(&u.Scroll).Grow(1).MinHeight(0).FillWidth()
	if u.host.UsesTouchUI(c) {
		rc := u.host.RefreshControl()
		if !u.Refreshing {
			rc.Refreshing = false
		}
		if uScroll.PullToRefresh(rc) {
			u.refreshUsageActive()
			if !u.Refreshing {
				rc.Refreshing = false
			}
		}
	}
	uScroll.Children(func() {
		bodyGap := float32(20)
		if args.compact {
			bodyGap = 14
		}
		ui.Column(c).FillWidth().Padding(args.padTop, args.padRight, args.padBottom, args.padLeft).Gap(bodyGap).Children(func() {
			if up.Metric == "limits" {
				u.renderUsageLimitsSection(c, t, p, tx, args.compact)
			} else {
				u.renderUsageOverview(c, usageViewCtx{t: t, p: p, tx: tx, win: win, merged: merged}, args.summaryLoading, args.compact)
			}
		})
	})
}

// RenderPhoneTab renders Usage & Limits embedded inside the phone bottom dock shell.
func (u *Controller) RenderPhoneTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	tx := u.host.Tx(c)
	_ = m
	vp := u.host.EnsureViewport(c)
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)

	topInset := kit.PhoneTopSafeInset(vp, u.host.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if u.host.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)

	u.syncUsageSegments()
	tabRoot := ui.Column(c.Key("phone-usage-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0)
	tabRoot.Children(func() {
		u.ensureEmbeddedUsageFetched(tabRoot)
		if u.canUsePageShortcuts() {
			c.OnWindowShortcut(ui.Cmd, ui.KeyR, u.refreshUsageActive)
		}
		win, merged, summaryLoading := u.currentMergedUsage()
		u.renderUsageTopbar(c, usageTopbarRenderArgs{
			t: t, p: p, tx: tx, win: win,
			compact: true, phone: true, embedded: true,
			topInset: topInset, rowH: rowH, safeLeft: vp.SafeLeft, safeRight: vp.SafeRight,
		})
		u.renderUsageScrollBody(c, usageBodyRenderArgs{
			t: t, p: p, tx: tx, win: win, merged: merged, summaryLoading: summaryLoading,
			compact: true, padTop: 6, padRight: 14 + vp.SafeRight, padBottom: padBottom, padLeft: 14 + vp.SafeLeft,
		})
		u.renderUsageSubDialogs(c, t, p, tx, win, merged)
	})
}

// RenderOverlay renders the modal Usage & Limits overlay when Open is true.
func (u *Controller) RenderOverlay(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	if !u.Open {
		return
	}
	tx := u.host.Tx(c)
	_ = m

	canUsePageShortcuts := u.canUsePageShortcuts()

	vp := u.host.EnsureViewport(c)
	availW := max(float32(280), vp.UsableW)
	availH := max(float32(240), vp.UsableH)
	phone := vp.IsCompactOrShort()

	panelW := min(float32(1140), max(320, availW-48))
	panelH := min(float32(780), max(240, availH-48))
	if phone {
		panelW = availW
		panelH = availH
	}
	compact := panelW < 820
	u.syncUsageSegments()

	bg := p.Canvas
	if u.host.Material() == 0 {
		bg, _ = u.host.PopoverSurface(t, p)
	}
	if phone {
		bg.A = 255
	}

	ui.DialogBase(c.Key("usage-modal"), &u.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		if phone {
			backdrop.Background(ui.RGBA(0, 0, 0, 0)).Padding(0)
			panel.Fill().MaxHeight(vp.WindowH).Radius(0).Clip().Background(bg)
			if u.host.UsesTouchUI(c) {
				off := u.host.DismissOffset()
				dragOpts := ui.DraggableOptions{
					Axis:        ui.Horizontal,
					StartBounds: &ui.Rect{X: 0, Y: 0, W: 44, H: availH},
					Bounds:      &ui.Rect{W: availW},
					Rigid:       true,
					Snap:        ui.Nearest(ui.Point{}, ui.Point{X: availW}),
					Animation:   u.host.GestureNavAnim(c),
				}
				panel.Draggable(off, dragOpts)
				dragX := panel.DragOffset().X
				if !panel.Dragging() && off.X >= availW*0.5 &&
					(!panel.Transitioning() || dragX >= availW*0.92) {
					*off = ui.Point{}
					backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
					panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
					u.host.TouchHapticLight(c)
					u.Close()
					return
				}
				if dragX > 0.5 {
					fade := max(float32(0), 1-dragX/max(1, availW))
					backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha*fade))
					panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
				}
			}
		} else {
			if off := u.host.DismissOffset(); off != nil {
				*off = ui.Point{}
			}
			backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha)).Padding(vp.SafeTop, vp.SafeRight, vp.SafeBottom, vp.SafeLeft)
			panel.Width(panelW).Height(panelH).MaxHeight(max(240, vp.WindowH-vp.SafeTop-vp.SafeBottom-32)).Radius(16).Clip().Background(bg).
				Border(1, p.BorderStrong).Shadow(0, 22, 56, 0, ui.RGBA(0, 0, 0, 0.36))
			kit.ApplyAdaptiveDialogMotion(c, backdrop, panel, false, false)
		}
		panel.Children(func() {
			up := u.host.UsagePrefs()
			if canUsePageShortcuts {
				c.OnWindowShortcut(0, ui.KeyEscape, u.Close)
				c.OnWindowShortcut(ui.Cmd, ui.KeyU, u.Close)
				c.OnWindowShortcut(0, ui.KeyC, func() { u.selectUsageMetric("cost") })
				c.OnWindowShortcut(0, ui.KeyT, func() { u.selectUsageMetric("tokens") })
				c.OnWindowShortcut(0, ui.KeyL, func() { u.selectUsageMetric("limits") })
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key1, func() {
					if up.Metric != "limits" {
						u.selectUsageWindowDays(1)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key2, func() {
					if up.Metric != "limits" {
						u.selectUsageWindowDays(7)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key3, func() {
					if up.Metric != "limits" {
						u.selectUsageWindowDays(30)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key4, func() {
					if up.Metric != "limits" {
						u.selectUsageWindowDays(90)
					}
				})
				c.OnWindowShortcut(ui.Cmd, ui.KeyR, u.refreshUsageActive)
			}
			win, merged, summaryLoading := u.currentMergedUsage()
			rootCol := ui.Column(c).Fill()
			if phone {
				rootCol.Padding(vp.SafeTop, vp.SafeRight, 0, vp.SafeLeft)
			}
			rootCol.Children(func() {
				u.renderUsageTopbar(c, usageTopbarRenderArgs{
					t: t, p: p, tx: tx, win: win, compact: compact, phone: phone,
				})
				padX := float32(24)
				padY := float32(20)
				botPad := padY + 12
				if compact {
					padX, padY = 16, 14
					botPad = padY + 12
				}
				if phone {
					botPad = max(botPad, vp.SafeBottom+16)
				}
				u.renderUsageScrollBody(c, usageBodyRenderArgs{
					t: t, p: p, tx: tx, win: win, merged: merged, summaryLoading: summaryLoading,
					compact: compact, padTop: padY, padRight: padX, padBottom: botPad, padLeft: padX,
				})
			})
			u.renderUsageSubDialogs(c, t, p, tx, win, merged)
		})
	})
}

func (u *Controller) renderUsageTopbar(c *ui.Context, args usageTopbarRenderArgs) {
	t, p, tx, win, compact, phone, embedded := args.t, args.p, args.tx, args.win, args.compact, args.phone, args.embedded
	up := u.host.UsagePrefs()
	showingLimits := up.Metric == "limits"
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	menuOpts := ui.PopoverMenuButtonOptions{
		At:   ui.AnchorBottomStart,
		Self: ui.AnchorTopStart,
		Panel: func(panel ui.Element) {
			panel.Background(popupColor).Border(1, p.BorderStrong).Radius(10).
				NoShadow().Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.28))
		},
	}
	uc := usageTopbarCtx{
		t: t, p: p, tx: tx, popupColor: popupColor, menuOpts: menuOpts,
		showingLimits: showingLimits, compact: compact, phone: phone, embedded: embedded,
	}
	bar := ui.Column(c.Key("usage-topbar")).FillWidth().Shrink(0)
	if !embedded {
		bar.BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border)
	}
	renderBreadcrumb := func() { u.renderUsageTopbarBreadcrumb(c, uc) }
	renderPickers := func() { u.renderUsageTopbarPickers(c, uc) }
	renderIconActions := func() { u.renderUsageTopbarIconActions(c, uc) }
	bar.Children(func() {
		if phone {
			metrics := []string{"cost", "tokens", "limits"}
			metricLabels := []string{tx.UsageMetricCost(), tx.UsageMetricTokens(), tx.UsageMetricLimits()}
			padTop, padRight, padBot, padLeft := float32(6), float32(16), float32(10), float32(16)
			titleRowMinH := float32(44)
			titleFontSize := kit.FontTitle
			if embedded {
				padTop = args.topInset
				padRight = 14 + args.safeRight
				padLeft = 14 + args.safeLeft
				padBot = 8
				titleRowMinH = args.rowH
				titleFontSize = kit.FontDisplay
			}
			ui.Column(c).FillWidth().Padding(padTop, padRight, padBot, padLeft).Gap(8).Children(func() {
				ui.Row(c).FillWidth().MinHeight(titleRowMinH).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					if embedded {
						disableMotion := u.host.MotionDisabled(c)
						kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
							Key:           "phone-usage-title",
							Title:         tx.MobileTabUsage(),
							Theme:         t,
							Palette:       p,
							Running:       u.host.AnySessionRunning(),
							DisableMotion: disableMotion,
							Height:        u.host.TouchControlSize(c, 28),
							OnClick: func() {
								if u.Scroll.Y > 1 {
									u.host.TouchHapticLight(c)
									u.ScrollToTop(kit.ScrollGlideAnim(int(u.host.MotionMode())), disableMotion)
									c.Invalidate()
								}
							},
						})
					} else {
						ui.Text(c, tx.UsageTitle()).FontSize(titleFontSize).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
					}
					actionGap := float32(2)
					actionRightBleed := float32(-6)
					if embedded {
						actionGap = kit.PhoneTopBarActionGap
						actionRightBleed = kit.PhoneTopBarActionRightBleed
					}
					ui.Row(c.Key("phone-usage-top-actions")).Gap(actionGap).
						Margin(0, actionRightBleed, 0, 0).AlignItems(ui.Center).Children(renderIconActions)
				})
				usageSegmented(c, "usage-metric-seg-phone", u.usageSegmentedAnim(), &u.MetricSeg, metricLabels...).
					FillWidth().OnChange(func() {
					if u.MetricSeg >= 0 && u.MetricSeg < len(metrics) {
						u.selectUsageMetric(metrics[u.MetricSeg])
					}
				})
				ui.Row(c).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					renderBreadcrumb()
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(renderPickers)
				})
			})
			if embedded && u.Scroll.Y > 2 {
				kit.ApplyMobileTopBarFrostedGlass(c, bar, kit.PhonePageCanvas(t.Dark, p), kit.PlatformDesktop, kit.MobileGlassContextActive(c))
				kit.PhoneHomeTopBarScrollHairline(c, "phone-usage-topbar-hairline", p)
			}
			return
		}

		ui.Row(c).FillWidth().MinHeight(48).Padding(8, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			renderBreadcrumb()

			if !showingLimits && !compact {
				rangeText := tx.UsageDateRange(usageFormatDayLabel(win.SinceDay, tx), usageFormatDayLabel(win.UntilDay, tx))
				if win.Resolution == kongproto.ResolutionHour {
					rangeText = tx.UsageDateRange(usageFormatDateTimeShort(win.SinceTime.Format(time.RFC3339), tx), usageFormatDateTimeShort(win.UntilTime.Format(time.RFC3339), tx))
				}
				ui.Text(c, rangeText).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(1)
			}

			ui.Box(c).Grow(1)

			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderPickers()
				renderIconActions()
			})
		})
	})
}
