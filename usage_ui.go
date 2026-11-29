package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"time"
)

type usageShareSegment struct {
	key        string
	label      string
	value      float64
	valueLabel string
	color      ui.Color
}

func (a *app) usageOverlay(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	if !a.usage.open {
		return
	}
	tx := a.tx(c)

	// Modal shortcuts register inside panel.Children so MyGo's modal stack gates them
	// when any sub-dialog or higher overlay opens.
	canUsePageShortcuts := !a.usage.dialogs.modelDialogOpen &&
		!a.usage.dialogs.priceDialogOpen &&
		!a.usage.dialogs.hubsDialogOpen &&
		!a.usage.hostData.redeemDialogOpen &&
		!a.agent.paletteNav.paletteOpen

	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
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
	a.syncUsageSegments()

	bg := p.Canvas
	if a.material == 0 {
		bg = a.agentSurfaces(t, p).PopoverBg
	}
	if phone {
		bg.A = 255
	}

	ui.DialogBase(c.Key("usage-modal"), &a.usage.open, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		if phone {
			backdrop.Background(ui.RGBA(0, 0, 0, 0)).Padding(0)
			panel.Fill().MaxHeight(vp.WindowH).Radius(0).Clip().Background(bg)
			if a.useTouchUI(c) {
				dragOpts := ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{W: availW},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: availW}),
					Animation: a.gestureNavAnim(c),
				}
				panel.Draggable(&a.compactNavB.usageDismissOffset, dragOpts)
				dragX := panel.DragOffset().X
				if !panel.Dragging() && a.compactNavB.usageDismissOffset.X >= availW*0.5 &&
					(!panel.Transitioning() || dragX >= availW*0.92) {
					a.compactNavB.usageDismissOffset = ui.Point{}
					backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
					panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
					a.touchHapticLight(c)
					a.closeUsage()
					return
				}
				if dragX > 0.5 {
					fade := max(float32(0), 1-dragX/max(1, availW))
					backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha*fade))
					panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
				}
			}
		} else {
			a.compactNavB.usageDismissOffset = ui.Point{}
			backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha)).Padding(vp.SafeTop, vp.SafeRight, vp.SafeBottom, vp.SafeLeft)
			panel.Width(panelW).Height(panelH).MaxHeight(max(240, vp.WindowH-vp.SafeTop-vp.SafeBottom-32)).Radius(16).Clip().Background(bg).
				Border(1, p.BorderStrong).Shadow(0, 22, 56, 0, ui.RGBA(0, 0, 0, 0.36))
			kit.ApplyAdaptiveDialogMotion(c, backdrop, panel, false, false)
		}
		panel.Children(func() {
			if canUsePageShortcuts {
				c.OnWindowShortcut(0, ui.KeyEscape, a.closeUsage)
				c.OnWindowShortcut(ui.Cmd, ui.KeyU, a.closeUsage)
				c.OnWindowShortcut(0, ui.KeyC, func() { a.selectUsageMetric("cost") })
				c.OnWindowShortcut(0, ui.KeyT, func() { a.selectUsageMetric("tokens") })
				c.OnWindowShortcut(0, ui.KeyL, func() { a.selectUsageMetric("limits") })
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key1, func() {
					if a.prefs.Usage.Metric != "limits" {
						a.selectUsageWindowDays(1)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key2, func() {
					if a.prefs.Usage.Metric != "limits" {
						a.selectUsageWindowDays(7)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key3, func() {
					if a.prefs.Usage.Metric != "limits" {
						a.selectUsageWindowDays(30)
					}
				})
				c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.Key4, func() {
					if a.prefs.Usage.Metric != "limits" {
						a.selectUsageWindowDays(90)
					}
				})
				c.OnWindowShortcut(ui.Cmd, ui.KeyR, a.refreshUsageActive)
			}
			win, merged, summaryLoading := a.currentMergedUsage()
			rootCol := ui.Column(c).Fill()
			if phone {
				rootCol.Padding(vp.SafeTop, vp.SafeRight, 0, vp.SafeLeft)
			}
			rootCol.Children(func() {
				a.renderUsageTopbar(c, t, p, tx, win, compact, phone)
				uScroll := ui.Scroll(c.Key("usage-body-scroll")).TrackScroll(&a.usage.scroll).Grow(1).MinHeight(0).FillWidth()
				if a.useTouchUI(c) {
					if !a.usage.refreshing {
						a.compactNavB.usageRefresh.Refreshing = false
					}
					if uScroll.PullToRefresh(&a.compactNavB.usageRefresh) {
						a.refreshUsageActive()
						if !a.usage.refreshing {
							a.compactNavB.usageRefresh.Refreshing = false
						}
					}
				}
				uScroll.Children(func() {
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
					ui.Column(c).FillWidth().Padding(padY, padX, botPad, padX).Gap(20).Children(func() {
						if a.prefs.Usage.Metric == "limits" {
							a.renderUsageLimitsSection(c, t, p, tx, compact)
						} else {
							a.renderUsageOverview(c, usageViewCtx{t: t, p: p, tx: tx, win: win, merged: merged}, summaryLoading, compact)
						}
					})
				})
			})
			a.renderUsageModelDialog(c, t, p, tx, win, merged)
			a.renderUsagePriceOverridesDialog(c, t, p, tx)
			a.renderUsageLimitSourcesDialog(c, t, p, tx)
			a.renderUsageRedeemDialog(c, t, p, tx)
		})
	})
}

func (a *app) renderUsageTopbar(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	win kongproto.Window,
	compact bool,
	phone bool,
) {
	showingLimits := a.prefs.Usage.Metric == "limits"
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
		showingLimits: showingLimits, compact: compact, phone: phone,
	}
	bar := ui.Column(c.Key("usage-topbar")).FillWidth().Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border)
	renderBreadcrumb := func() { a.renderUsageTopbarBreadcrumb(c, uc) }
	renderPickers := func() { a.renderUsageTopbarPickers(c, uc) }
	renderIconActions := func() { a.renderUsageTopbarIconActions(c, uc) }
	bar.Children(func() {
		if phone {
			metrics := []string{"cost", "tokens", "limits"}
			metricLabels := []string{tx.UsageMetricCost(), tx.UsageMetricTokens(), tx.UsageMetricLimits()}
			ui.Column(c).FillWidth().Padding(6, 16, 10, 16).Gap(8).Children(func() {
				ui.Row(c).FillWidth().MinHeight(44).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, tx.UsageTitle()).FontSize(17).FontWeight(600).TextColor(p.Text).SingleLine()
					ui.Row(c).Gap(2).Margin(0, -6, 0, 0).AlignItems(ui.Center).Children(renderIconActions)
				})
				// 1-tap full-width mobile metric switcher (Cost / Tokens / Limits).
				usageSegmented(c, "usage-metric-seg-phone", a.usageSegmentedAnim(), &a.usage.metricSeg, metricLabels...).
					FillWidth().OnChange(func() {
					if a.usage.metricSeg >= 0 && a.usage.metricSeg < len(metrics) {
						a.selectUsageMetric(metrics[a.usage.metricSeg])
					}
				})
				ui.Row(c).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					renderBreadcrumb()
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(renderPickers)
				})
			})
			return
		}

		ui.Row(c).FillWidth().MinHeight(48).Padding(8, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			renderBreadcrumb()

			if !showingLimits && !compact {
				rangeText := tx.UsageDateRange(usageFormatDayLabel(win.SinceDay, tx), usageFormatDayLabel(win.UntilDay, tx))
				if win.Resolution == kongproto.ResolutionHour {
					rangeText = tx.UsageDateRange(usageFormatDateTimeShort(win.SinceTime.Format(time.RFC3339), tx), usageFormatDateTimeShort(win.UntilTime.Format(time.RFC3339), tx))
				}
				ui.Text(c, rangeText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
			}

			ui.Box(c).Grow(1)

			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderPickers()
				renderIconActions()
			})
		})
	})
}
