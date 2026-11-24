package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/usagesvc"
	"kong/locales"
)

type usageShareSegment struct {
	key        string
	label      string
	value      float64
	valueLabel string
	color      ui.Color
}

func (a *app) usageOverlay(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics) {
	if !a.usage.open {
		return
	}
	tx := a.tx(c)

	// Modal shortcuts register inside panel.Children so MyGo's modal stack gates them
	// when any sub-dialog or higher overlay opens.
	canUsePageShortcuts := !a.usage.modelDialogOpen &&
		!a.usage.priceDialogOpen &&
		!a.usage.hubsDialogOpen &&
		!a.usage.redeemDialogOpen &&
		!a.agent.paletteOpen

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
		scrimAlpha := adaptiveDialogScrimAlpha(t.Dark)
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
				panel.Draggable(&a.usageDismissOffset, dragOpts)
				dragX := panel.DragOffset().X
				if !panel.Dragging() && a.usageDismissOffset.X >= availW*0.5 &&
					(!panel.Transitioning() || dragX >= availW*0.92) {
					a.usageDismissOffset = ui.Point{}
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
			a.usageDismissOffset = ui.Point{}
			backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha)).Padding(vp.SafeTop, vp.SafeRight, vp.SafeBottom, vp.SafeLeft)
			panel.Width(panelW).Height(panelH).MaxHeight(max(240, vp.WindowH-vp.SafeTop-vp.SafeBottom-32)).Radius(16).Clip().Background(bg).
				Border(1, p.BorderStrong).Shadow(0, 22, 56, 0, ui.RGBA(0, 0, 0, 0.36))
			applyAdaptiveDialogMotion(c, backdrop, panel, false, false)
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
				a.renderUsageTopbar(c, t, p, tx, win, merged, compact, phone)
				uScroll := ui.Scroll(c.Key("usage-body-scroll")).TrackScroll(&a.usage.scroll).Grow(1).MinHeight(0).FillWidth()
				if a.useTouchUI(c) {
					if !a.usage.refreshing {
						a.usageRefresh.Refreshing = false
					}
					if uScroll.PullToRefresh(&a.usageRefresh) {
						a.refreshUsageActive()
						if !a.usage.refreshing {
							a.usageRefresh.Refreshing = false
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
							a.renderUsageOverview(c, t, p, tx, win, merged, summaryLoading, compact)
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
	p uiPalette,
	tx locales.Messages,
	win usagesvc.Window,
	merged usagesvc.MergedUsage,
	compact bool,
	phone bool,
) {
	showingLimits := a.prefs.Usage.Metric == "limits"
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	menuOpts := ui.PopoverMenuButtonOptions{
		At:   ui.AnchorBottomStart,
		Self: ui.AnchorTopStart,
		Panel: func(panel ui.Element) {
			panel.Background(popupColor).Border(1, p.BorderStrong).Radius(10).
				NoShadow().Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.28))
		},
	}

	bar := ui.Column(c.Key("usage-topbar")).FillWidth().Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border)

	renderBreadcrumb := func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			if !phone {
				ui.Text(c, tx.UsageTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
				ui.Text(c, "/").FontSize(12.5).TextColor(p.Tertiary).SingleLine()
			}

			// Host selector dropdown
			allHosts := a.usageAllHostIDs()
			selectedHosts := a.usageSelectedHostIDs()
			hostLabel := tx.UsageAllHosts()
			if a.usage.selectedHosts != nil {
				if len(selectedHosts) == 1 {
					hostLabel = a.serverLabel(selectedHosts[0])
				} else {
					hostLabel = tx.UsageHostsCount(len(selectedHosts))
				}
			}
			hostBtn := ui.ButtonBase(c.Key("usage-host-filter")).Height(a.touchControlSize(c, 26)).
				AlignItems(ui.Center).Label(hostLabel).Shrink(1)
			applyTouchPressScale(c, hostBtn, 0.95, a.agentMotionDisabled(c))
			if phone {
				hostBtn.Children(func() {
					chip := ui.Row(c).Height(32).Padding(0, 10).Radius(9).Gap(5).AlignItems(ui.Center).Shrink(1)
					if hostBtn.Pressed() {
						chip.Background(p.Pressed).Border(0.75, p.Border)
					} else {
						chip.Background(p.SurfaceSubtle).Border(0.75, p.Border)
					}
					chip.Children(func() {
						ui.Text(c, hostLabel).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
						chevronUpDown.standardView(c, p.Muted)
					})
				})
			} else {
				hostBtn.Padding(0, 10).Radius(8).Gap(5)
				if hostBtn.Pressed() {
					hostBtn.Background(p.Pressed)
				} else if touchHover(c, hostBtn) {
					hostBtn.Background(p.Hover)
				}
				hostBtn.Children(func() {
					ui.Text(c, hostLabel).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
					chevronUpDown.standardView(c, p.Muted)
				})
			}
			if phone {
				hostSheetOpen := ui.Local(c.Root(), "usage-host-sheet-open", func() bool { return false })
				hostBtn.OnClick(func() {
					a.touchHapticSelection(c)
					*hostSheetOpen = !*hostSheetOpen
				})
				phonePopoverOrSheet(c, "usage-host-sheet", hostBtn, hostSheetOpen, tx.UsageAllHosts(), popupColor, p.BorderStrong, nil, func(_ ui.Element, _ bool) {
					ui.Scroll(c.Key("usage-host-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
							allSelected := a.usage.selectedHosts == nil
							allRow := ui.ButtonBase(c.Key("usage-host-all")).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Label(tx.UsageAllHosts())
							if allRow.Pressed() {
								allRow.Background(p.Pressed)
							} else if allSelected {
								allRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
							}
							applyTouchPressScale(c, allRow, 0.985, a.agentMotionDisabled(c))
							allRow.Children(func() {
								ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
									if allSelected {
										checkIcon.standardView(c, p.Accent)
									}
								})
								ui.Text(c, tx.UsageAllHosts()).FontSize(14).FontWeight(500).TextColor(p.Text).Grow(1)
							})
							allRow.OnClick(func() {
								a.touchHapticSelection(c)
								a.usage.selectedHosts = nil
								a.fetchUsageActive(false)
								*hostSheetOpen = false
							})
							ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
							for _, sid := range allHosts {
								sid := sid
								on := a.usage.selectedHosts == nil || a.usage.selectedHosts[sid]
								conn, scanning, _ := a.usageHostReady(sid)
								statusSuffix := tx.UsageHostStatusOffline()
								if conn {
									if a.usage.hostIncompatible[sid] {
										statusSuffix = tx.UsageHostStatusIncompatible()
									} else if scanning || a.usage.summaryLoading[sid] || a.usage.limitsLoading[sid] {
										statusSuffix = tx.UsageHostStatusScanning()
									} else {
										statusSuffix = tx.UsageHostStatusReady()
									}
								}
								itemLabel := a.serverLabel(sid) + " · " + statusSuffix
								hRow := ui.ButtonBase(c.Key("usage-host-row-"+sid)).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
									Gap(10).AlignItems(ui.Center).Label(itemLabel)
								if hRow.Pressed() {
									hRow.Background(p.Pressed)
								} else if on {
									hRow.Background(p.SurfaceSubtle)
								}
								applyTouchPressScale(c, hRow, 0.985, a.agentMotionDisabled(c))
								hRow.Children(func() {
									ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
										if on {
											checkIcon.standardView(c, p.Accent)
										}
									})
									ui.Text(c, itemLabel).FontSize(13.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								})
								hRow.OnClick(func() {
									a.touchHapticSelection(c)
									if a.usage.selectedHosts == nil {
										a.usage.selectedHosts = make(map[string]bool, len(allHosts))
										for _, h := range allHosts {
											a.usage.selectedHosts[h] = true
										}
									}
									a.usage.selectedHosts[sid] = !on
									a.fetchUsageActive(false)
								})
							}
							ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
							for _, act := range []struct {
								key, lbl string
								fn       func()
							}{
								{"usage-host-prices", tx.UsageModelPricesMenu(), func() { a.openUsagePriceOverridesDialog("") }},
								{"usage-host-hubs", tx.UsageHubsMenu(), func() { a.openUsageLimitSourcesDialog("") }},
							} {
								act := act
								aRow := ui.ButtonBase(c.Key(act.key)).FillWidth().MinHeight(44).Padding(8, 12).Radius(10).
									AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(act.lbl)
								if aRow.Pressed() {
									aRow.Background(p.Pressed)
								}
								applyTouchPressScale(c, aRow, 0.985, a.agentMotionDisabled(c))
								aRow.Children(func() {
									ui.Text(c, act.lbl).FontSize(13.5).TextColor(p.Text).SingleLine()
									forwardIcon.standardView(c, p.Muted)
								})
								aRow.OnClick(func() {
									a.touchHapticSelection(c)
									*hostSheetOpen = false
									act.fn()
								})
							}
						})
					})
				})
			} else {
				hostBtn.PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(tx.UsageAllHosts()).Checked(a.usage.selectedHosts == nil).Chosen() {
						a.usage.selectedHosts = nil
						a.fetchUsageActive(false)
					}
					m.Separator()
					for _, sid := range allHosts {
						on := a.usage.selectedHosts == nil || a.usage.selectedHosts[sid]
						conn, scanning, _ := a.usageHostReady(sid)
						statusSuffix := tx.UsageHostStatusOffline()
						if conn {
							if a.usage.hostIncompatible[sid] {
								statusSuffix = tx.UsageHostStatusIncompatible()
							} else if scanning || a.usage.summaryLoading[sid] || a.usage.limitsLoading[sid] {
								statusSuffix = tx.UsageHostStatusScanning()
							} else {
								statusSuffix = tx.UsageHostStatusReady()
							}
						}
						itemLabel := a.serverLabel(sid) + " · " + statusSuffix
						if m.Item(itemLabel).Checked(on).Chosen() {
							if a.usage.selectedHosts == nil {
								a.usage.selectedHosts = make(map[string]bool, len(allHosts))
								for _, h := range allHosts {
									a.usage.selectedHosts[h] = true
								}
							}
							a.usage.selectedHosts[sid] = !on
							a.fetchUsageActive(false)
						}
					}
					m.Separator()
					if m.Item(tx.UsageModelPricesMenu()).Chosen() {
						a.openUsagePriceOverridesDialog("")
					}
					if m.Item(tx.UsageHubsMenu()).Chosen() {
						a.openUsageLimitSourcesDialog("")
					}
				}, menuOpts)
			}

			if !phone {
				ui.Text(c, "/").FontSize(12.5).TextColor(p.Tertiary).SingleLine()
			}

			// Provider filter dropdown / mobile bottom sheet
			hidden := a.usageHiddenProvidersSet()
			visCount := 0
			var singleVis usagesvc.ProviderKind
			for _, prov := range usagesvc.AllProviders {
				if !hidden[prov] {
					visCount++
					singleVis = prov
				}
			}
			provLabel := tx.UsageAllProviders()
			if visCount == 0 {
				provLabel = tx.UsageNoProviders()
			} else if visCount == 1 {
				provLabel = usageProviderDisplayName(singleVis)
			} else if visCount < len(usagesvc.AllProviders) {
				provLabel = tx.UsageProvidersCount(visCount)
			}
			provBtn := ui.ButtonBase(c.Key("usage-provider-filter")).Height(a.touchControlSize(c, 26)).
				AlignItems(ui.Center).Label(provLabel).Shrink(1)
			applyTouchPressScale(c, provBtn, 0.95, a.agentMotionDisabled(c))
			if phone {
				provBtn.Children(func() {
					chip := ui.Row(c).Height(32).Padding(0, 10).Radius(9).Gap(5).AlignItems(ui.Center).Shrink(1)
					if provBtn.Pressed() {
						chip.Background(p.Pressed).Border(0.75, p.Border)
					} else {
						chip.Background(p.SurfaceSubtle).Border(0.75, p.Border)
					}
					chip.Children(func() {
						ui.Text(c, provLabel).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
						chevronUpDown.standardView(c, p.Muted)
					})
				})
			} else {
				provBtn.Padding(0, 10).Radius(8).Gap(5)
				if provBtn.Pressed() {
					provBtn.Background(p.Pressed)
				} else if touchHover(c, provBtn) {
					provBtn.Background(p.Hover)
				}
				provBtn.Children(func() {
					ui.Text(c, provLabel).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
					chevronUpDown.standardView(c, p.Muted)
				})
			}
			if phone {
				provSheetOpen := ui.Local(c.Root(), "usage-prov-sheet-open", func() bool { return false })
				provBtn.OnClick(func() {
					a.touchHapticSelection(c)
					*provSheetOpen = !*provSheetOpen
				})
				phonePopoverOrSheet(c, "usage-prov-sheet", provBtn, provSheetOpen, tx.UsageAllProviders(), popupColor, p.BorderStrong, nil, func(_ ui.Element, _ bool) {
					ui.Scroll(c.Key("usage-prov-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
							allVis := visCount == len(usagesvc.AllProviders)
							allRow := ui.ButtonBase(c.Key("usage-prov-all")).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Label(tx.UsageAllProviders())
							if allRow.Pressed() {
								allRow.Background(p.Pressed)
							} else if allVis {
								allRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
							}
							applyTouchPressScale(c, allRow, 0.985, a.agentMotionDisabled(c))
							allRow.Children(func() {
								ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
									if allVis {
										checkIcon.standardView(c, p.Accent)
									}
								})
								ui.Text(c, tx.UsageAllProviders()).FontSize(14).FontWeight(500).TextColor(p.Text).Grow(1)
							})
							allRow.OnClick(func() {
								a.touchHapticSelection(c)
								a.setUsageAllProvidersVisible()
								*provSheetOpen = false
							})
							ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
							for _, prov := range usagesvc.AllProviders {
								prov := prov
								on := !hidden[prov]
								lbl := usageProviderDisplayName(prov)
								pRow := ui.ButtonBase(c.Key("usage-prov-row-"+string(prov))).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
									Gap(10).AlignItems(ui.Center).Label(lbl)
								if pRow.Pressed() {
									pRow.Background(p.Pressed)
								} else if on {
									pRow.Background(p.SurfaceSubtle)
								}
								applyTouchPressScale(c, pRow, 0.985, a.agentMotionDisabled(c))
								pRow.Children(func() {
									ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
										if on {
											checkIcon.standardView(c, p.Accent)
										}
									})
									ui.Text(c, lbl).FontSize(14).TextColor(p.Text).SingleLine().Grow(1)
								})
								pRow.OnClick(func() {
									a.touchHapticSelection(c)
									a.toggleUsageProviderHidden(prov)
								})
							}
						})
					})
				})
			} else {
				provBtn.PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(tx.UsageAllProviders()).Checked(visCount == len(usagesvc.AllProviders)).Chosen() {
						a.setUsageAllProvidersVisible()
					}
					m.Separator()
					for _, prov := range usagesvc.AllProviders {
						if m.Item(usageProviderDisplayName(prov)).Checked(!hidden[prov]).Chosen() {
							a.toggleUsageProviderHidden(prov)
						}
					}
				}, menuOpts)
			}
		})
	}

	renderPickers := func() {
		if !showingLimits {
			daysOpts := []int{1, 7, 30, 90}
			dayLabels := []string{tx.UsagePeriod24h(), tx.UsagePeriod7d(), tx.UsagePeriod30d(), tx.UsagePeriod90d()}
			if compact {
				curIdx := max(0, slices.Index(daysOpts, a.prefs.Usage.WindowDays))
				pBtn := ui.ButtonBase(c.Key("usage-period-compact")).Height(a.touchControlSize(c, 28)).
					AlignItems(ui.Center).Label(dayLabels[curIdx])
				applyTouchPressScale(c, pBtn, 0.95, a.agentMotionDisabled(c))
				if phone {
					pBtn.Children(func() {
						chip := ui.Row(c).Height(32).Padding(0, 10).Radius(9).Gap(5).AlignItems(ui.Center)
						if pBtn.Pressed() {
							chip.Background(p.Pressed).Border(0.75, p.Border)
						} else {
							chip.Background(p.SurfaceSubtle).Border(0.75, p.Border)
						}
						chip.Children(func() {
							ui.Text(c, dayLabels[curIdx]).FontSize(13).TextColor(p.Text).SingleLine()
							chevronUpDown.standardView(c, p.Muted)
						})
					})
				} else {
					pBtn.Padding(0, 10).Radius(8).Background(p.SurfaceSubtle).Border(1, p.Border).Gap(5)
					if pBtn.Pressed() {
						pBtn.Background(p.Pressed)
					} else if touchHover(c, pBtn) {
						pBtn.Background(p.Hover)
					}
					pBtn.Children(func() {
						ui.Text(c, dayLabels[curIdx]).FontSize(12.5).TextColor(p.Text).SingleLine()
						chevronUpDown.standardView(c, p.Muted)
					})
				}
				if phone {
					periodSheetOpen := ui.Local(c.Root(), "usage-period-sheet-open", func() bool { return false })
					pBtn.OnClick(func() {
						a.touchHapticSelection(c)
						*periodSheetOpen = !*periodSheetOpen
					})
					phonePopoverOrSheet(c, "usage-period-sheet", pBtn, periodSheetOpen, dayLabels[curIdx], popupColor, p.BorderStrong, nil, func(_ ui.Element, _ bool) {
						ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
							for i, d := range daysOpts {
								d, lbl := d, dayLabels[i]
								sel := a.prefs.Usage.WindowDays == d
								dRow := ui.ButtonBase(c.Key("usage-period-opt-"+strconv.Itoa(d))).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
									Gap(10).AlignItems(ui.Center).Label(lbl)
								if dRow.Pressed() {
									dRow.Background(p.Pressed)
								} else if sel {
									dRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
								}
								applyTouchPressScale(c, dRow, 0.985, a.agentMotionDisabled(c))
								dRow.Children(func() {
									ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
										if sel {
											checkIcon.standardView(c, p.Accent)
										}
									})
									txt := ui.Text(c, lbl).FontSize(14).TextColor(p.Text).Grow(1)
									if sel {
										txt.FontWeight(600).TextColor(p.Accent)
									}
								})
								dRow.OnClick(func() {
									a.touchHapticSelection(c)
									a.selectUsageWindowDays(d)
									*periodSheetOpen = false
								})
							}
						})
					})
				} else {
					pBtn.PopoverMenuButton(func(m *ui.Menu) {
						for i, d := range daysOpts {
							if m.Item(dayLabels[i]).Radio(a.prefs.Usage.WindowDays == d).Chosen() {
								a.selectUsageWindowDays(d)
							}
						}
					}, menuOpts)
				}
			} else {
				usageSegmented(c, "usage-period-seg", a.usageSegmentedAnim(), &a.usage.windowSeg, dayLabels...).OnChange(func() {
					if a.usage.windowSeg >= 0 && a.usage.windowSeg < len(daysOpts) {
						a.selectUsageWindowDays(daysOpts[a.usage.windowSeg])
					}
				})
			}
		}

		metrics := []string{"cost", "tokens", "limits"}
		metricLabels := []string{tx.UsageMetricCost(), tx.UsageMetricTokens(), tx.UsageMetricLimits()}
		if !phone {
			usageSegmented(c, "usage-metric-seg", a.usageSegmentedAnim(), &a.usage.metricSeg, metricLabels...).OnChange(func() {
				if a.usage.metricSeg >= 0 && a.usage.metricSeg < len(metrics) {
					a.selectUsageMetric(metrics[a.usage.metricSeg])
				}
			})
		}
	}

	renderIconActions := func() {
		iconBtnSize := a.touchControlSize(c, 28)
		refBtn := ui.ButtonBase(c.Key("usage-refresh-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
			Label(tx.UsageRefresh()).Tooltip(tx.UsageRefresh()).Disabled(a.usage.refreshing)
		applyTouchPressScale(c, refBtn, 0.92, a.agentMotionDisabled(c))
		if phone {
			refBtn.Children(func() {
				pill := ui.Box(c).Size(32, 32).Radius(16).Center()
				if refBtn.Pressed() {
					pill.Background(p.Pressed)
				} else {
					pill.Background(p.SurfaceSubtle).Border(0.75, p.Border)
				}
				pill.Children(func() {
					if a.usage.refreshing {
						renderPixelOrbitSpinner(c, 14, t.Dark, p, a.agentMotionDisabled(c))
					} else {
						refreshIcon.standardView(c, p.Muted)
					}
				})
			})
		} else {
			if refBtn.Pressed() {
				refBtn.Background(p.Pressed)
			} else if touchHover(c, refBtn) {
				refBtn.Background(p.Hover)
			}
			refBtn.Children(func() {
				if a.usage.refreshing {
					renderPixelOrbitSpinner(c, 14, t.Dark, p, a.agentMotionDisabled(c))
				} else {
					refreshIcon.standardView(c, p.Muted)
				}
			})
		}
		refBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.refreshUsageActive()
		})

		closeBtn := ui.ButtonBase(c.Key("usage-close-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
			Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		applyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
		if phone {
			closeBtn.Children(func() {
				pill := ui.Box(c).Size(32, 32).Radius(16).Center()
				if closeBtn.Pressed() {
					pill.Background(p.Pressed)
				} else {
					pill.Background(p.SurfaceSubtle).Border(0.75, p.Border)
				}
				pill.Children(func() {
					closeIcon.standardView(c, p.Muted)
				})
			})
		} else {
			if closeBtn.Pressed() {
				closeBtn.Background(p.Pressed)
			} else if touchHover(c, closeBtn) {
				closeBtn.Background(p.Hover)
			}
			closeBtn.Children(func() {
				closeIcon.standardView(c, p.Muted)
			})
		}
		closeBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.closeUsage()
		})
	}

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
				if win.Resolution == usagesvc.ResolutionHour {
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
	_ = merged
}

func (a *app) renderUsageOverview(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
	win usagesvc.Window,
	merged usagesvc.MergedUsage,
	loading bool,
	compact bool,
) {
	isCost := a.prefs.Usage.Metric != "tokens"
	targetIDs := a.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		ui.Box(c).FillWidth().Padding(48, 24).Center().Children(func() {
			ui.Text(c, tx.UsageEmptyHosts()).FontSize(13).TextColor(p.Muted)
		})
		return
	}

	var hostErrors []string
	for _, sid := range targetIDs {
		if e := a.usage.summaryErr[sid]; e != "" {
			hostErrors = append(hostErrors, a.serverLabel(sid)+": "+e)
		}
	}

	if loading && len(merged.Buckets) == 0 && len(hostErrors) == 0 {
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			ui.Box(c).FillWidth().Height(220).Radius(13).Background(p.SurfaceRaised).Border(1, p.Border).Center().Children(func() {
				renderPixelOrbitSpinner(c, 18, t.Dark, p, a.agentMotionDisabled(c))
			})
			ui.Box(c).FillWidth().Height(76).Radius(13).Background(p.SurfaceRaised).Border(1, p.Border)
		})
		return
	}

	// Notices (warnings, host errors, duplicate directories, contract mismatch)
	if len(hostErrors) > 0 || len(merged.Warnings) > 0 || len(merged.DuplicateSources) > 0 || len(merged.ContractMismatches) > 0 {
		ui.Column(c.Key("usage-notices")).FillWidth().Padding(10, 12).Radius(10).
			Background(p.SurfaceSubtle).Border(1, p.Border).Gap(4).Selectable().Children(func() {
			for _, he := range hostErrors {
				ui.Text(c, he).FontSize(11.5).TextColor(p.Warning)
			}
			if len(merged.DuplicateSources) > 0 {
				ui.Text(c, tx.UsageDuplicateNotice(strings.Join(merged.DuplicateSources, ", "))).FontSize(11.5).TextColor(p.Muted)
			}
			if len(merged.ContractMismatches) > 0 {
				var names []string
				for _, mm := range merged.ContractMismatches {
					names = append(names, mm.ServerLabel)
				}
				ui.Text(c, tx.UsageMismatchNotice(strings.Join(names, ", "))).FontSize(11.5).TextColor(p.Warning)
			}
			for _, w := range merged.Warnings {
				ui.Text(c, w).FontSize(11.5).TextColor(p.Muted)
			}
		})
	}

	// 1. Hero Two-Column Section
	heroLeft := func() {
		col := ui.Column(c).Gap(12)
		if compact {
			col.FillWidth()
		} else {
			col.Width(312).Shrink(0)
		}
		col.Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				headline := usagesvc.FormatTokens(merged.Totals.Total())
				if isCost {
					headline = usagesvc.FormatUSD(merged.CostUSD)
				}
				applyNumericRollTransition(c, ui.Text(c, headline).FontSize(34).FontWeight(700).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)

				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.UsageSessionsEstimate(merged.Sessions)).FontSize(12).TextColor(p.Muted).SingleLine()
					if isCost && merged.UnpricedShare > 0 {
						infoBtn := ui.ButtonBase(c.Key("usage-unpriced-info")).Size(18, 18).Radius(9).Center().
							Label(tx.UsageUnpriced()).Tooltip(tx.UsageUnpricedInfo(usagesvc.FormatPercent(merged.UnpricedShare)))
						if infoBtn.Hovered() {
							infoBtn.Background(p.Hover)
						}
						infoBtn.Children(func() { infoIcon.standardView(c, p.Muted) })
						infoBtn.OnClick(func() { a.usage.unpricedInfoOpen = !a.usage.unpricedInfoOpen })
						specs := a.agentSurfaces(t, p)
						phonePopoverOrSheet(c, "usage-unpriced-info-sheet", infoBtn, &a.usage.unpricedInfoOpen, tx.UsageUnpriced(), specs.PopoverBg, specs.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
							if sheet {
								ui.Column(c).FillWidth().Padding(4, 4, 10, 4).Gap(6).Children(func() {
									ui.Text(c, tx.UsageUnpriced()).FontSize(14).FontWeight(600).TextColor(p.Text)
									ui.Text(c, tx.UsageUnpricedInfo(usagesvc.FormatPercent(merged.UnpricedShare))).
										FontSize(13).TextColor(p.Muted).LineHeight(1.45)
								})
								return
							}
							panel.Width(240).Padding(10, 12).Radius(8).
								Background(specs.PopoverBg).Border(1, specs.PopoverBorder).
								Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
								ui.Text(c, tx.UsageUnpricedInfo(usagesvc.FormatPercent(merged.UnpricedShare))).
									FontSize(11.5).TextColor(p.Text)
							})
						})
					}
				})
			})

			// Ranked providers
			ranked := usagesvc.RankProvidersByMetric(merged, a.prefs.Usage.Metric)
			if len(ranked) > 0 {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, pt := range ranked {
						col := usageProviderSeriesColor(t, p, pt.Provider)
						primary := usagesvc.FormatTokens(pt.Totals.Total())
						var secondary string
						if isCost {
							primary = usagesvc.FormatUSD(pt.CostUSD)
							share := 0.0
							if merged.CostUSD > 0 {
								share = pt.CostUSD / merged.CostUSD
							}
							secondary = tx.UsageProviderSecondaryCost(usagesvc.FormatPercent(share), usagesvc.FormatTokens(pt.Totals.Total()))
						} else {
							share := 0.0
							if tot := merged.Totals.Total(); tot > 0 {
								share = float64(pt.Totals.Total()) / float64(tot)
							}
							secondary = tx.UsageProviderSecondaryTokens(usagesvc.FormatPercent(share), usagesvc.FormatUSD(pt.CostUSD))
						}
						ui.Row(c.Key("prov-rank-"+string(pt.Provider))).FillWidth().Padding(7, 10).Radius(9).
							Background(p.SurfaceRaised).Border(1, p.Border).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(col)
							usageProviderIcon(pt.Provider).standardView(c, col)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
									ui.Text(c, usageProviderDisplayName(pt.Provider)).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
									ui.Text(c, primary).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
								})
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
									ui.Text(c, secondary).FontSize(11).TextColor(p.Muted).SingleLine().Shrink(1).MinWidth(0)
									ui.Text(c, tx.UsageSessionsCount(pt.Sessions)).FontSize(10.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
								})
							})
						})
					}
				})
			}
		})
	}

	heroRight := func() {
		chartTitle := tx.UsageDailyCostTitle()
		if win.Resolution == usagesvc.ResolutionHour {
			if isCost {
				chartTitle = tx.UsageHourlyCostTitle()
			} else {
				chartTitle = tx.UsageHourlyTokensTitle()
			}
		} else if !isCost {
			chartTitle = tx.UsageDailyTokensTitle()
		}
		ui.Column(c).Grow(1).MinWidth(0).Padding(14, 16).Gap(10).Radius(13).
			Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
			ui.Text(c, chartTitle).FontSize(13).FontWeight(600).TextColor(p.Text)
			a.renderUsageProviderChart(c, t, p, tx, "usage-main-chart", win, merged, a.prefs.Usage.Metric, false)
		})
	}

	if compact {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			heroLeft()
			heroRight()
		})
	} else {
		ui.Row(c).FillWidth().Gap(18).AlignItems(ui.Start).Children(func() {
			heroLeft()
			heroRight()
		})
	}

	// 2. 5-stat totals strip
	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		renderUsageStatCard(c, p, tx.UsageStatProcessed(), usagesvc.FormatTokens(merged.Totals.Total()))
		renderUsageStatCard(c, p, tx.UsageStatCachedInput(), usagesvc.FormatTokens(merged.Totals.CachedInputTokens))
		renderUsageStatCard(c, p, tx.UsageStatUncachedInput(), usagesvc.FormatTokens(merged.Totals.UncachedInputTokens))
		renderUsageStatCard(c, p, tx.UsageStatOutput(), usagesvc.FormatTokens(merged.Totals.OutputTokens))
		renderUsageStatCard(c, p, tx.UsageStatCacheSavings(), usagesvc.FormatUSD(merged.CacheSavingsUSD))
	})

	// 3. Share bars
	if merged.Totals.Total() > 0 {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			if isCost {
				renderUsageCategoryCostBar(c, t, p, tx, "overview-cost-cat", merged.CategoryCost)
				if merged.SpeedCost.Fast+merged.SpeedCost.Ultrafast > 0 {
					renderUsageSpeedCostBar(c, t, p, tx, "overview-speed-cat", merged.SpeedCost)
				}
			} else {
				renderUsageTokenTypeBar(c, t, p, tx, "overview-tok-cat", merged.Totals)
			}
		})
	}

	// 4. Breakdown Table (Model | Day/Hour)
	a.renderUsageBreakdownSection(c, t, p, tx, win, merged, isCost, compact)
}

func renderUsageStatCard(c *ui.Context, p uiPalette, label, value string) {
	ui.Column(c).Grow(1).MinWidth(130).Padding(10, 12).Gap(3).Radius(11).
		Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.Muted).SingleLine()
		applyNumericRollTransition(c, ui.Text(c, value).FontSize(16).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)
	})
}

func renderUsageTokenTypeBar(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, key string, tot usagesvc.TokenTotals) {
	segs := []usageShareSegment{
		{key: "in", label: tx.UsageSegInput(), value: float64(tot.UncachedInputTokens), valueLabel: usagesvc.FormatTokens(tot.UncachedInputTokens), color: p.Text.Mix(p.Canvas, 0.40)},
		{key: "cr", label: tx.UsageSegCacheRead(), value: float64(tot.CachedInputTokens), valueLabel: usagesvc.FormatTokens(tot.CachedInputTokens), color: p.Text.Mix(p.Canvas, 0.70)},
		{key: "cw", label: tx.UsageSegCacheWrite(), value: float64(tot.CacheCreationTokens), valueLabel: usagesvc.FormatTokens(tot.CacheCreationTokens), color: p.Text.Mix(p.Canvas, 0.28)},
		{key: "out", label: tx.UsageSegOutput(), value: float64(tot.OutputTokens), valueLabel: usagesvc.FormatTokens(tot.OutputTokens), color: p.Text},
	}
	renderUsageShareBar(c, t, p, key, tx.UsageTokensByType(), "", segs)
}

func renderUsageCategoryCostBar(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, key string, cat usagesvc.MergedCategoryCost) {
	segs := []usageShareSegment{
		{key: "in", label: tx.UsageSegInput(), value: cat.Input, valueLabel: usagesvc.FormatUSD(cat.Input), color: p.Text.Mix(p.Canvas, 0.40)},
		{key: "cr", label: tx.UsageSegCacheRead(), value: cat.CacheRead, valueLabel: usagesvc.FormatUSD(cat.CacheRead), color: p.Text.Mix(p.Canvas, 0.70)},
		{key: "cw", label: tx.UsageSegCacheWrite(), value: cat.CacheWrite, valueLabel: usagesvc.FormatUSD(cat.CacheWrite), color: p.Text.Mix(p.Canvas, 0.28)},
		{key: "out", label: tx.UsageSegOutput(), value: cat.Output, valueLabel: usagesvc.FormatUSD(cat.Output), color: p.Text},
	}
	if cat.Unsplit >= 0.005 {
		segs = append(segs, usageShareSegment{key: "other", label: tx.UsageSegOther(), value: cat.Unsplit, valueLabel: usagesvc.FormatUSD(cat.Unsplit), color: p.Text.Mix(p.Canvas, 0.56)})
	}
	renderUsageShareBar(c, t, p, key, tx.UsageCostByType(), "", segs)
}

func renderUsageSpeedCostBar(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, key string, sp usagesvc.MergedSpeedCost) {
	aside := ""
	if sp.Premium > 0.005 {
		aside = tx.UsageSpeedPremium(usagesvc.FormatUSD(sp.Premium))
	}
	segs := []usageShareSegment{
		{key: "std", label: tx.UsageSegStandard(), value: sp.Standard, valueLabel: usagesvc.FormatUSD(sp.Standard), color: p.Text.Mix(p.Canvas, 0.66)},
		{key: "fast", label: tx.UsageSegFast(), value: sp.Fast, valueLabel: usagesvc.FormatUSD(sp.Fast), color: p.Text.Mix(p.Canvas, 0.34)},
		{key: "ultra", label: tx.UsageSegUltrafast(), value: sp.Ultrafast, valueLabel: usagesvc.FormatUSD(sp.Ultrafast), color: p.Text},
	}
	renderUsageShareBar(c, t, p, key, tx.UsageCostBySpeed(), aside, segs)
}

func renderUsageShareBar(
	c *ui.Context,
	_ *ui.Theme,
	p uiPalette,
	key string,
	title string,
	aside string,
	segments []usageShareSegment,
) {
	var nonZero []usageShareSegment
	total := 0.0
	for _, s := range segments {
		if s.value > 0 {
			nonZero = append(nonZero, s)
			total += s.value
		}
	}
	if total <= 0 || len(nonZero) == 0 {
		return
	}

	ui.Column(c.Key("share-"+key)).FillWidth().Padding(12, 14).Gap(8).Radius(12).
		Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(p.Text)
			if aside != "" {
				ui.Text(c, aside).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted)
			}
		})

		ui.Row(c).FillWidth().Height(8).Gap(2).Radius(4).Clip().Children(func() {
			for _, s := range nonZero {
				w := max(float32(0.01), float32(s.value/total))
				tip := fmt.Sprintf("%s · %s · %s", s.label, s.valueLabel, usagesvc.FormatPercent(s.value/total))
				ui.Box(c.Key(key + "-bar-" + s.key)).Grow(w).FillHeight().Background(s.color).Tooltip(tip)
			}
		})

		ui.Row(c).FillWidth().Wrap().Gap(12).Children(func() {
			for _, s := range nonZero {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(2).Background(s.color)
					ui.Text(c, s.label).FontSize(11).TextColor(p.Muted)
					ui.Text(c, s.valueLabel).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.Text)
				})
			}
		})
	})
}

func (a *app) renderUsageBreakdownSection(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tx locales.Messages,
	win usagesvc.Window,
	merged usagesvc.MergedUsage,
	isCost bool,
	compact bool,
) {
	timeLabel := tx.UsageBreakdownTabDay()
	if win.Resolution == usagesvc.ResolutionHour {
		timeLabel = tx.UsageBreakdownTabHour()
	}

	ui.Column(c.Key("usage-breakdown")).FillWidth().Padding(14, 16).Gap(12).Radius(13).
		Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			usageSegmented(c, "usage-breakdown-seg", a.usageSegmentedAnim(), &a.usage.breakdownSeg, tx.UsageBreakdownTabModel(), timeLabel).OnChange(func() {
				if a.usage.breakdownSeg == 1 {
					a.selectUsageBreakdownTab("time")
				} else {
					a.selectUsageBreakdownTab("model")
				}
			})
		})

		if a.prefs.Usage.BreakdownTab != "time" {
			models := usagesvc.SortModelsByMetric(merged.Models, a.prefs.Usage.Metric)
			if len(models) == 0 {
				ui.Box(c).FillWidth().Padding(20, 0).Center().Children(func() {
					ui.Text(c, tx.UsageEmptyActivity()).FontSize(12.5).TextColor(p.Muted)
				})
				return
			}

			peak := 0.0
			for _, m := range models {
				v := float64(m.Totals.Total())
				if isCost {
					if m.IsCostUnknown() {
						v = 0
					} else {
						v = m.CostUSD
					}
				}
				if v > peak {
					peak = v
				}
			}

			ui.Row(c).FillWidth().Padding(0, 8, 4, 8).BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border).Gap(8).Children(func() {
				ui.Text(c, tx.UsageColRank()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(24)
				ui.Text(c, tx.UsageColModel()).FontSize(11).FontWeight(600).TextColor(p.Muted).Grow(1).MinWidth(0)
				ui.Text(c, tx.UsageColCost()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(84).TextAlign(ui.End)
				if !compact {
					ui.Text(c, tx.UsageColShare()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(64).TextAlign(ui.End)
				}
				ui.Text(c, tx.UsageColTokens()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(78).TextAlign(ui.End)
			})

			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for idx, m := range models {
					col := usageProviderSeriesColor(t, p, m.Provider)
					val := float64(m.Totals.Total())
					if isCost {
						if m.IsCostUnknown() {
							val = 0
						} else {
							val = m.CostUSD
						}
					}
					barFrac := float32(0)
					if peak > 0 && val > 0 {
						barFrac = max(0.02, float32(val/peak))
					}

					costTxt := usagesvc.FormatUSD(m.CostUSD)
					if m.IsCostUnknown() {
						costTxt = tx.UsageUnpriced()
					}
					shareTxt := "—"
					if isCost {
						if !m.IsCostUnknown() && merged.CostUSD > 0 {
							shareTxt = usagesvc.FormatPercent(m.CostUSD / merged.CostUSD)
						}
					} else if merged.Totals.Total() > 0 {
						shareTxt = usagesvc.FormatPercent(float64(m.Totals.Total()) / float64(merged.Totals.Total()))
					}

					rowKey := fmt.Sprintf("usage-model-row-%s-%s-%d", m.Provider, m.Model, idx)
					btn := ui.ButtonBase(c.Key(rowKey)).FillWidth().Padding(8, 8).Radius(8).Label(m.Model)
					if btn.Hovered() {
						btn.Background(p.Hover)
					}
					btn.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, strconv.Itoa(idx+1)).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).Width(24)
							ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
									usageProviderIcon(m.Provider).standardView(c, col)
									ui.Text(c, m.Model).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().MinWidth(0)
								})
								if barFrac > 0 {
									ui.Box(c).FillWidth().Height(2).Radius(1).Background(p.SurfaceSubtle).Children(func() {
										ui.Box(c).WidthPercent(barFrac * 100).FillHeight().Radius(1).Background(col)
									})
								}
							})
							ui.Text(c, costTxt).FontSize(12).FontFeatures("tnum").TextColor(p.Text).Width(84).TextAlign(ui.End).SingleLine()
							if !compact {
								ui.Text(c, shareTxt).FontSize(12).FontFeatures("tnum").TextColor(p.Muted).Width(64).TextAlign(ui.End).SingleLine()
							}
							ui.Text(c, usagesvc.FormatTokens(m.Totals.Total())).FontSize(12).FontFeatures("tnum").TextColor(p.Text).Width(78).TextAlign(ui.End).SingleLine()
						})
					})
					provCopy, modelCopy := m.Provider, m.Model
					btn.OnClick(func() {
						a.openUsageModelDialog(provCopy, modelCopy)
					})
				}
			})
			return
		}

		// Time table (Day or Hour, reverse chronological)
		var keys []string
		if win.Resolution == usagesvc.ResolutionHour {
			keys = usagesvc.EnumerateHourStarts(win.SinceTime, win.UntilTime)
		} else {
			keys = usagesvc.EnumerateDays(win.SinceDay, win.UntilDay)
		}
		if len(keys) == 0 {
			ui.Box(c).FillWidth().Padding(20, 0).Center().Children(func() {
				ui.Text(c, tx.UsageEmptyActivity()).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}

		ui.Row(c).FillWidth().Padding(0, 8, 4, 8).BorderWidth(0, 0, 0.5, 0).BorderColor(p.Border).Gap(8).Children(func() {
			ui.Text(c, timeLabel).FontSize(11).FontWeight(600).TextColor(p.Muted).Grow(1).MinWidth(80)
			if !compact {
				for _, prov := range merged.ActiveProviders {
					ui.Text(c, usageProviderDisplayName(prov)).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
				}
			}
			ui.Text(c, tx.UsageColTotal()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(80).TextAlign(ui.End)
			ui.Text(c, tx.UsageColTokens()).FontSize(11).FontWeight(600).TextColor(p.Muted).Width(76).TextAlign(ui.End)
		})

		ui.Column(c).FillWidth().Gap(2).Children(func() {
			for i := len(keys) - 1; i >= 0; i-- {
				k := keys[i]
				lbl := usageFormatDayLabel(k, tx)
				if win.Resolution == usagesvc.ResolutionHour {
					lbl = usageFormatHourLabel(k, tx)
				}
				per := merged.Periods[k]
				totalStr := "—"
				tokStr := "—"
				if per.Totals.Total() > 0 || math.Abs(per.CostUSD) > 0 {
					totalStr = usagesvc.FormatUSD(per.CostUSD)
					tokStr = usagesvc.FormatTokens(per.Totals.Total())
				}
				ui.Row(c.Key("time-row-"+k)).FillWidth().Padding(6, 8).Radius(6).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, lbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(80).SingleLine()
					if !compact {
						for _, prov := range merged.ActiveProviders {
							pp := per.ByProvider[prov]
							pStr := "—"
							if pp.Totals.Total() > 0 || math.Abs(pp.CostUSD) > 0 {
								pStr = usagesvc.FormatUSD(pp.CostUSD)
							}
							ui.Text(c, pStr).FontSize(12).FontFeatures("tnum").TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
						}
					}
					ui.Text(c, totalStr).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(p.Text).Width(80).TextAlign(ui.End).SingleLine()
					ui.Text(c, tokStr).FontSize(12).FontFeatures("tnum").TextColor(p.Muted).Width(76).TextAlign(ui.End).SingleLine()
				})
			}
		})
	})
}

func (a *app) usageSegmentedAnim() ui.Animation {
	return motionControlAnim(motionMode(a.motion))
}

func usageSegmented(c *ui.Context, key string, anim ui.Animation, value *int, labels ...string) ui.Element {
	c.Key(key)
	parts := ui.SegmentedBase(c, value, len(labels))
	track := parts.Track
	t := c.Theme()
	touch := usesTouchControls(c)
	_, _, _, _, _, trackColor, segmentColor, _ := settingsSurfacesFor(t)
	trackH := float32(28)
	trackPad := float32(2)
	trackR := float32(8)
	segH := float32(24)
	segR := float32(6)
	fontSize := float32(12.5)
	if touch {
		trackH = 38
		trackPad = 3
		trackR = 10
		segH = 32
		segR = 8
		fontSize = 13
	}
	track.Height(trackH).Padding(trackPad).Gap(2).Radius(trackR).Background(trackColor).Border(1, t.Text.Alpha(.08)).Shrink(0)
	if track.Changed() {
		playTouchHapticSelection(c)
	}
	handles := ui.Local(track, "segments", func() []ui.Handle { return make([]ui.Handle, len(labels)) })
	if len(*handles) != len(labels) {
		*handles = make([]ui.Handle, len(labels))
	}
	var position float32
	if motionContextDisabled(c) {
		position = track.Jump("selection", float32(*value))
	} else {
		position = track.AnimateTo("selection", float32(*value), anim)
	}
	track.Children(func() {
		for i, label := range labels {
			c.Key(i)
			b := parts.Segment(i).Bind(&(*handles)[i]).Label(label).
				Height(segH).Padding(0, 10).Radius(segR).Center()
			if touch {
				b.Grow(1)
			} else {
				b.Shrink(0)
			}
			if i != *value && touchHover(c, b) {
				b.Background(t.Text.Alpha(.045))
			} else if i != *value && b.Pressed() {
				b.Background(t.Text.Alpha(.07))
			}
			labelColor := t.Text.Mix(t.TextMuted, .38)
			weight := 400
			if i == *value {
				labelColor = t.Text
				weight = 500
			}
			b.Children(func() {
				txt := ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(labelColor)
				if weight != 400 {
					txt.FontWeight(weight)
				}
			})
		}
	})
	track.Draw(func(p *ui.Painter, _ ui.Rect) {
		if len(*handles) == 0 {
			return
		}
		position := max(0, min(position, float32(len(*handles)-1)))
		left := int(math.Floor(float64(position)))
		right := min(left+1, len(*handles)-1)
		a, b := (*handles)[left].Bounds(c), (*handles)[right].Bounds(c)
		f := position - float32(left)
		r := ui.Rect{X: a.X + (b.X-a.X)*f, Y: a.Y, W: a.W + (b.W-a.W)*f, H: a.H}
		rim := t.Text.Alpha(.14)
		if t.Dark {
			rim = t.Text.Alpha(.18)
		}
		p.Shadow(r, segR, 0, 1, 2.5, 0, ui.RGBA(0, 0, 0, .14))
		p.Fill(r, segmentColor, segR)
		p.Stroke(r, rim, segR, .5)
	})
	return track
}
