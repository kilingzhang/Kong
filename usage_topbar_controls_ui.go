package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strconv"
)

type usageTopbarCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	popupColor    ui.Color
	menuOpts      ui.PopoverMenuButtonOptions
	showingLimits bool
	compact       bool
	phone         bool
}

func (a *app) renderUsageTopbarBreadcrumb(c *ui.Context, uc usageTopbarCtx) {
	p, tx, phone := uc.p, uc.tx, uc.phone
	ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		if !phone {
			ui.Text(c, tx.UsageTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
			ui.Text(c, "/").FontSize(12.5).TextColor(p.Tertiary).SingleLine()
		}
		a.renderUsageHostFilterControl(c, uc)
		if !phone {
			ui.Text(c, "/").FontSize(12.5).TextColor(p.Tertiary).SingleLine()
		}
		a.renderUsageProviderFilterControl(c, uc)
	})
}

func (a *app) renderUsageHostFilterControl(c *ui.Context, uc usageTopbarCtx) {
	p, tx, menuOpts, phone := uc.p, uc.tx, uc.menuOpts, uc.phone
	// Host selector dropdown
	allHosts := a.usageAllHostIDs()
	selectedHosts := a.usageSelectedHostIDs()
	hostLabel := tx.UsageAllHosts()
	if a.usage.hostData.selectedHosts != nil {
		if len(selectedHosts) == 1 {
			hostLabel = a.serverLabel(selectedHosts[0])
		} else {
			hostLabel = tx.UsageHostsCount(len(selectedHosts))
		}
	}
	hostBtn := ui.ButtonBase(c.Key("usage-host-filter")).Height(a.touchControlSize(c, 26)).
		AlignItems(ui.Center).Label(hostLabel).Shrink(1)
	kit.ApplyTouchPressScale(c, hostBtn, 0.95, a.agentMotionDisabled(c))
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
				kit.ChevronUpDown.StandardView(c, p.Muted)
			})
		})
	} else {
		hostBtn.Padding(0, 10).Radius(8).Gap(5)
		if hostBtn.Pressed() {
			hostBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, hostBtn) {
			hostBtn.Background(p.Hover)
		}
		hostBtn.Children(func() {
			ui.Text(c, hostLabel).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
			kit.ChevronUpDown.StandardView(c, p.Muted)
		})
	}
	if phone {
		hostSheetOpen := ui.Local(c.Root(), "usage-host-sheet-open", func() bool { return false })
		hostBtn.OnClick(func() {
			a.touchHapticSelection(c)
			*hostSheetOpen = !*hostSheetOpen
		})
		a.renderUsageHostPhoneSheet(c, hostBtn, hostSheetOpen, allHosts, uc)
	} else {
		hostBtn.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(tx.UsageAllHosts()).Checked(a.usage.hostData.selectedHosts == nil).Chosen() {
				a.usage.hostData.selectedHosts = nil
				a.fetchUsageActive(false)
			}
			m.Separator()
			for _, sid := range allHosts {
				on := a.usage.hostData.selectedHosts == nil || a.usage.hostData.selectedHosts[sid]
				conn, scanning, _ := a.usageHostReady(sid)
				statusSuffix := tx.UsageHostStatusOffline()
				if conn {
					if a.usage.hostData.hostIncompatible[sid] {
						statusSuffix = tx.UsageHostStatusIncompatible()
					} else if scanning || a.usage.hostData.summaryLoading[sid] || a.usage.hostData.limitsLoading[sid] {
						statusSuffix = tx.UsageHostStatusScanning()
					} else {
						statusSuffix = tx.UsageHostStatusReady()
					}
				}
				itemLabel := a.serverLabel(sid) + " · " + statusSuffix
				if m.Item(itemLabel).Checked(on).Chosen() {
					if a.usage.hostData.selectedHosts == nil {
						a.usage.hostData.selectedHosts = make(map[string]bool, len(allHosts))
						for _, h := range allHosts {
							a.usage.hostData.selectedHosts[h] = true
						}
					}
					a.usage.hostData.selectedHosts[sid] = !on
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

}

func (a *app) renderUsageHostPhoneSheet(c *ui.Context, hostBtn ui.Element, hostSheetOpen *bool, allHosts []string, uc usageTopbarCtx) {
	p, tx, popupColor := uc.p, uc.tx, uc.popupColor
	kit.PhonePopoverOrSheet(c, hostBtn, kit.PhonePopoverSheetOpts{Key: "usage-host-sheet", Open: hostSheetOpen, Title: tx.UsageAllHosts(), SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
		ui.Scroll(c.Key("usage-host-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
				allSelected := a.usage.hostData.selectedHosts == nil
				allRow := ui.ButtonBase(c.Key("usage-host-all")).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
					Gap(10).AlignItems(ui.Center).Label(tx.UsageAllHosts())
				if allRow.Pressed() {
					allRow.Background(p.Pressed)
				} else if allSelected {
					allRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
				}
				kit.ApplyTouchPressScale(c, allRow, 0.985, a.agentMotionDisabled(c))
				allRow.Children(func() {
					ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
						if allSelected {
							kit.CheckIcon.StandardView(c, p.Accent)
						}
					})
					ui.Text(c, tx.UsageAllHosts()).FontSize(14).FontWeight(500).TextColor(p.Text).Grow(1)
				})
				allRow.OnClick(func() {
					a.touchHapticSelection(c)
					a.usage.hostData.selectedHosts = nil
					a.fetchUsageActive(false)
					*hostSheetOpen = false
				})
				ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
				for _, sid := range allHosts {
					sid := sid
					on := a.usage.hostData.selectedHosts == nil || a.usage.hostData.selectedHosts[sid]
					conn, scanning, _ := a.usageHostReady(sid)
					statusSuffix := tx.UsageHostStatusOffline()
					if conn {
						if a.usage.hostData.hostIncompatible[sid] {
							statusSuffix = tx.UsageHostStatusIncompatible()
						} else if scanning || a.usage.hostData.summaryLoading[sid] || a.usage.hostData.limitsLoading[sid] {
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
					kit.ApplyTouchPressScale(c, hRow, 0.985, a.agentMotionDisabled(c))
					hRow.Children(func() {
						ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
							if on {
								kit.CheckIcon.StandardView(c, p.Accent)
							}
						})
						ui.Text(c, itemLabel).FontSize(13.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					hRow.OnClick(func() {
						a.touchHapticSelection(c)
						if a.usage.hostData.selectedHosts == nil {
							a.usage.hostData.selectedHosts = make(map[string]bool, len(allHosts))
							for _, h := range allHosts {
								a.usage.hostData.selectedHosts[h] = true
							}
						}
						a.usage.hostData.selectedHosts[sid] = !on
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
					kit.ApplyTouchPressScale(c, aRow, 0.985, a.agentMotionDisabled(c))
					aRow.Children(func() {
						ui.Text(c, act.lbl).FontSize(13.5).TextColor(p.Text).SingleLine()
						kit.ForwardIcon.StandardView(c, p.Muted)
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
}

func (a *app) renderUsageProviderFilterControl(c *ui.Context, uc usageTopbarCtx) {
	p, tx, popupColor, menuOpts, phone := uc.p, uc.tx, uc.popupColor, uc.menuOpts, uc.phone
	// Provider filter dropdown / mobile bottom sheet
	hidden := a.usageHiddenProvidersSet()
	visCount := 0
	var singleVis kongproto.ProviderKind
	for _, prov := range kongproto.AllProviders {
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
	} else if visCount < len(kongproto.AllProviders) {
		provLabel = tx.UsageProvidersCount(visCount)
	}
	provBtn := ui.ButtonBase(c.Key("usage-provider-filter")).Height(a.touchControlSize(c, 26)).
		AlignItems(ui.Center).Label(provLabel).Shrink(1)
	kit.ApplyTouchPressScale(c, provBtn, 0.95, a.agentMotionDisabled(c))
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
				kit.ChevronUpDown.StandardView(c, p.Muted)
			})
		})
	} else {
		provBtn.Padding(0, 10).Radius(8).Gap(5)
		if provBtn.Pressed() {
			provBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, provBtn) {
			provBtn.Background(p.Hover)
		}
		provBtn.Children(func() {
			ui.Text(c, provLabel).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
			kit.ChevronUpDown.StandardView(c, p.Muted)
		})
	}
	if phone {
		provSheetOpen := ui.Local(c.Root(), "usage-prov-sheet-open", func() bool { return false })
		provBtn.OnClick(func() {
			a.touchHapticSelection(c)
			*provSheetOpen = !*provSheetOpen
		})
		kit.PhonePopoverOrSheet(c, provBtn, kit.PhonePopoverSheetOpts{Key: "usage-prov-sheet", Open: provSheetOpen, Title: tx.UsageAllProviders(), SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("usage-prov-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
					allVis := visCount == len(kongproto.AllProviders)
					allRow := ui.ButtonBase(c.Key("usage-prov-all")).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
						Gap(10).AlignItems(ui.Center).Label(tx.UsageAllProviders())
					if allRow.Pressed() {
						allRow.Background(p.Pressed)
					} else if allVis {
						allRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
					}
					kit.ApplyTouchPressScale(c, allRow, 0.985, a.agentMotionDisabled(c))
					allRow.Children(func() {
						ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
							if allVis {
								kit.CheckIcon.StandardView(c, p.Accent)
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
					for _, prov := range kongproto.AllProviders {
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
						kit.ApplyTouchPressScale(c, pRow, 0.985, a.agentMotionDisabled(c))
						pRow.Children(func() {
							ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
								if on {
									kit.CheckIcon.StandardView(c, p.Accent)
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
			if m.Item(tx.UsageAllProviders()).Checked(visCount == len(kongproto.AllProviders)).Chosen() {
				a.setUsageAllProvidersVisible()
			}
			m.Separator()
			for _, prov := range kongproto.AllProviders {
				if m.Item(usageProviderDisplayName(prov)).Checked(!hidden[prov]).Chosen() {
					a.toggleUsageProviderHidden(prov)
				}
			}
		}, menuOpts)
	}
}

func (a *app) renderUsageTopbarPickers(c *ui.Context, uc usageTopbarCtx) {
	p, tx, popupColor, menuOpts := uc.p, uc.tx, uc.popupColor, uc.menuOpts
	showingLimits, compact, phone := uc.showingLimits, uc.compact, uc.phone
	if !showingLimits {
		daysOpts := []int{1, 7, 30, 90}
		dayLabels := []string{tx.UsagePeriod24h(), tx.UsagePeriod7d(), tx.UsagePeriod30d(), tx.UsagePeriod90d()}
		if compact {
			curIdx := max(0, slices.Index(daysOpts, a.prefs.Usage.WindowDays))
			pBtn := ui.ButtonBase(c.Key("usage-period-compact")).Height(a.touchControlSize(c, 28)).
				AlignItems(ui.Center).Label(dayLabels[curIdx])
			kit.ApplyTouchPressScale(c, pBtn, 0.95, a.agentMotionDisabled(c))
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
						kit.ChevronUpDown.StandardView(c, p.Muted)
					})
				})
			} else {
				pBtn.Padding(0, 10).Radius(8).Background(p.SurfaceSubtle).Border(1, p.Border).Gap(5)
				if pBtn.Pressed() {
					pBtn.Background(p.Pressed)
				} else if kit.TouchHover(c, pBtn) {
					pBtn.Background(p.Hover)
				}
				pBtn.Children(func() {
					ui.Text(c, dayLabels[curIdx]).FontSize(12.5).TextColor(p.Text).SingleLine()
					kit.ChevronUpDown.StandardView(c, p.Muted)
				})
			}
			if phone {
				periodSheetOpen := ui.Local(c.Root(), "usage-period-sheet-open", func() bool { return false })
				pBtn.OnClick(func() {
					a.touchHapticSelection(c)
					*periodSheetOpen = !*periodSheetOpen
				})
				kit.PhonePopoverOrSheet(c, pBtn, kit.PhonePopoverSheetOpts{Key: "usage-period-sheet", Open: periodSheetOpen, Title: dayLabels[curIdx], SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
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
							kit.ApplyTouchPressScale(c, dRow, 0.985, a.agentMotionDisabled(c))
							dRow.Children(func() {
								ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
									if sel {
										kit.CheckIcon.StandardView(c, p.Accent)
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

func (a *app) renderUsageTopbarIconActions(c *ui.Context, uc usageTopbarCtx) {
	t, p, tx, phone := uc.t, uc.p, uc.tx, uc.phone
	iconBtnSize := a.touchControlSize(c, 28)
	refBtn := ui.ButtonBase(c.Key("usage-refresh-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
		Label(tx.UsageRefresh()).Tooltip(tx.UsageRefresh()).Disabled(a.usage.refreshing)
	kit.ApplyTouchPressScale(c, refBtn, 0.92, a.agentMotionDisabled(c))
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
					kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, a.agentMotionDisabled(c))
				} else {
					kit.RefreshIcon.StandardView(c, p.Muted)
				}
			})
		})
	} else {
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, refBtn) {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() {
			if a.usage.refreshing {
				kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, a.agentMotionDisabled(c))
			} else {
				kit.RefreshIcon.StandardView(c, p.Muted)
			}
		})
	}
	refBtn.OnClick(func() {
		a.touchHapticSelection(c)
		a.refreshUsageActive()
	})

	closeBtn := ui.ButtonBase(c.Key("usage-close-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
		Label(tx.UsageClose()).Tooltip(tx.UsageClose())
	kit.ApplyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
	if phone {
		closeBtn.Children(func() {
			pill := ui.Box(c).Size(32, 32).Radius(16).Center()
			if closeBtn.Pressed() {
				pill.Background(p.Pressed)
			} else {
				pill.Background(p.SurfaceSubtle).Border(0.75, p.Border)
			}
			pill.Children(func() {
				kit.CloseIcon.StandardView(c, p.Muted)
			})
		})
	} else {
		if closeBtn.Pressed() {
			closeBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, closeBtn) {
			closeBtn.Background(p.Hover)
		}
		closeBtn.Children(func() {
			kit.CloseIcon.StandardView(c, p.Muted)
		})
	}
	closeBtn.OnClick(func() {
		a.touchHapticLight(c)
		a.closeUsage()
	})
}
