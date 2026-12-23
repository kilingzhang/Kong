package usage

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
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
	embedded      bool
}

func (u *Controller) renderUsageTopbarBreadcrumb(c *ui.Context, uc usageTopbarCtx) {
	p, tx, phone := uc.p, uc.tx, uc.phone
	ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		if !phone {
			// The filter chips carry 10pt of hover padding; match it after the
			// title so both slashes sit centered between their neighbours.
			ui.Text(c, tx.UsageTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Margin(0, 10, 0, 0)
			ui.Text(c, "/").FontSize(kit.FontBody).TextColor(p.Tertiary).SingleLine()
		}
		u.renderUsageHostFilterControl(c, uc)
		if !phone {
			ui.Text(c, "/").FontSize(kit.FontBody).TextColor(p.Tertiary).SingleLine()
		}
		u.renderUsageProviderFilterControl(c, uc)
	})
}

func (u *Controller) renderUsageHostFilterControl(c *ui.Context, uc usageTopbarCtx) {
	p, tx, menuOpts, phone := uc.p, uc.tx, uc.menuOpts, uc.phone
	allHosts := u.host.AllHostIDs()
	selectedHosts := u.usageSelectedHostIDs()
	hostLabel := tx.UsageAllHosts()
	if u.HostData.SelectedHosts != nil {
		if len(selectedHosts) == 1 {
			hostLabel = u.host.ServerLabel(selectedHosts[0])
		} else {
			hostLabel = tx.UsageHostsCount(len(selectedHosts))
		}
	}
	hostBtn := ui.ButtonBase(c.Key("usage-host-filter")).Height(u.host.TouchControlSize(c, 26)).
		AlignItems(ui.Center).Label(hostLabel).Shrink(1)
	kit.ApplyTouchPressScale(c, hostBtn, 0.95, u.host.MotionDisabled(c))
	if phone {
		filtered := u.HostData.SelectedHosts != nil
		hostBtn.Children(func() {
			chip := ui.Row(c).Height(34).Padding(0, 12).Radius(17).Gap(5).AlignItems(ui.Center).Shrink(1)
			fg := p.Text
			iconFg := p.Muted
			if filtered {
				bg := p.AccentContainer
				if bg.A == 0 {
					bg = p.Accent.Alpha(0.16)
				}
				if hostBtn.Pressed() {
					bg = p.Accent.Alpha(0.24)
				}
				chip.Background(bg).Border(1, p.Accent.Alpha(0.45))
				fg = p.Accent
				iconFg = p.Accent
			} else if hostBtn.Pressed() {
				chip.Background(p.Pressed).Border(0.5, p.Border.Alpha(0.65))
			} else {
				chip.Background(p.Text.Alpha(0.05)).Border(0.5, p.Border.Alpha(0.65))
			}
			chip.Children(func() {
				ui.Text(c, hostLabel).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Shrink(1)
				kit.ChevronUpDown.StandardView(c, iconFg)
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
			ui.Text(c, hostLabel).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
			kit.ChevronUpDown.StandardView(c, p.Muted)
		})
	}
	if phone {
		u.renderUsageHostPhoneSheet(c, hostBtn, allHosts, uc)
	} else {
		hostBtn.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(tx.UsageAllHosts()).Checked(u.HostData.SelectedHosts == nil).Chosen() {
				u.HostData.SelectedHosts = nil
				u.fetchUsageActive(false)
			}
			m.Separator()
			for _, sid := range allHosts {
				on := u.HostData.SelectedHosts == nil || u.HostData.SelectedHosts[sid]
				conn, scanning, _ := u.host.HostReady(sid)
				statusSuffix := tx.UsageHostStatusOffline()
				if conn {
					if u.HostData.HostIncompatible[sid] {
						statusSuffix = tx.UsageHostStatusIncompatible()
					} else if scanning || u.HostData.SummaryLoading[sid] || u.HostData.LimitsLoading[sid] {
						statusSuffix = tx.UsageHostStatusScanning()
					} else {
						statusSuffix = tx.UsageHostStatusReady()
					}
				}
				itemLabel := u.host.ServerLabel(sid) + " · " + statusSuffix
				if m.Item(itemLabel).Checked(on).Chosen() {
					if u.HostData.SelectedHosts == nil {
						u.HostData.SelectedHosts = make(map[string]bool, len(allHosts))
						for _, h := range allHosts {
							u.HostData.SelectedHosts[h] = true
						}
					}
					u.HostData.SelectedHosts[sid] = !on
					u.fetchUsageActive(false)
				}
			}
			m.Separator()
			if m.Item(tx.UsageModelPricesMenu()).Chosen() {
				u.openUsagePriceOverridesDialog("")
			}
			if m.Item(tx.UsageHubsMenu()).Chosen() {
				u.openUsageLimitSourcesDialog("")
			}
		}, menuOpts)
	}
}

func (u *Controller) toggleUsageFilterSheet(kind UsageFilterSheetKind) {
	if u.HostData.ActiveFilterSheet == kind {
		u.HostData.ActiveFilterSheet = UsageFilterSheetNone
		return
	}
	u.HostData.ActiveFilterSheet = kind
}

func (u *Controller) renderUsageHostPhoneSheet(c *ui.Context, hostBtn ui.Element, allHosts []string, uc usageTopbarCtx) {
	p, tx, popupColor := uc.p, uc.tx, uc.popupColor
	wasOpen := u.HostData.ActiveFilterSheet == UsageFilterSheetHosts
	open := wasOpen
	hostBtn.OnClick(func() {
		u.host.TouchHapticSelection(c)
		u.toggleUsageFilterSheet(UsageFilterSheetHosts)
	})
	kit.PhonePopoverOrSheet(c, hostBtn, kit.PhonePopoverSheetOpts{Key: "usage-host-sheet", Open: &open, Title: tx.UsageAllHosts(), SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
		ui.Scroll(c.Key("usage-host-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
				allSelected := u.HostData.SelectedHosts == nil
				allRow := ui.ButtonBase(c.Key("usage-host-all")).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
					Gap(10).AlignItems(ui.Center).Label(tx.UsageAllHosts())
				if allRow.Pressed() {
					allRow.Background(p.Pressed)
				} else if allSelected {
					allRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
				}
				kit.ApplyTouchPressScale(c, allRow, 0.985, u.host.MotionDisabled(c))
				allRow.Children(func() {
					ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
						if allSelected {
							kit.CheckIcon.StandardView(c, p.Accent)
						}
					})
					ui.Text(c, tx.UsageAllHosts()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1)
				})
				allRow.OnClick(func() {
					u.host.TouchHapticSelection(c)
					u.HostData.SelectedHosts = nil
					u.fetchUsageActive(false)
					open = false
					u.HostData.ActiveFilterSheet = UsageFilterSheetNone
				})
				ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
				for _, sid := range allHosts {
					sid := sid
					on := u.HostData.SelectedHosts == nil || u.HostData.SelectedHosts[sid]
					conn, scanning, _ := u.host.HostReady(sid)
					statusSuffix := tx.UsageHostStatusOffline()
					if conn {
						if u.HostData.HostIncompatible[sid] {
							statusSuffix = tx.UsageHostStatusIncompatible()
						} else if scanning || u.HostData.SummaryLoading[sid] || u.HostData.LimitsLoading[sid] {
							statusSuffix = tx.UsageHostStatusScanning()
						} else {
							statusSuffix = tx.UsageHostStatusReady()
						}
					}
					itemLabel := u.host.ServerLabel(sid) + " · " + statusSuffix
					hRow := ui.ButtonBase(c.Key("usage-host-row-"+sid)).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
						Gap(10).AlignItems(ui.Center).Label(itemLabel)
					if hRow.Pressed() {
						hRow.Background(p.Pressed)
					} else if on {
						hRow.Background(p.SurfaceSubtle)
					}
					kit.ApplyTouchPressScale(c, hRow, 0.985, u.host.MotionDisabled(c))
					hRow.Children(func() {
						ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
							if on {
								kit.CheckIcon.StandardView(c, p.Accent)
							}
						})
						ui.Text(c, itemLabel).FontSize(kit.FontReading).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					hRow.OnClick(func() {
						u.host.TouchHapticSelection(c)
						if u.HostData.SelectedHosts == nil {
							u.HostData.SelectedHosts = make(map[string]bool, len(allHosts))
							for _, h := range allHosts {
								u.HostData.SelectedHosts[h] = true
							}
						}
						u.HostData.SelectedHosts[sid] = !on
						u.fetchUsageActive(false)
					})
				}
				ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(p.Border)
				for _, act := range []struct {
					key, lbl string
					fn       func()
				}{
					{"usage-host-prices", tx.UsageModelPricesMenu(), func() { u.openUsagePriceOverridesDialog("") }},
					{"usage-host-hubs", tx.UsageHubsMenu(), func() { u.openUsageLimitSourcesDialog("") }},
				} {
					act := act
					aRow := ui.ButtonBase(c.Key(act.key)).FillWidth().MinHeight(44).Padding(8, 12).Radius(10).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(act.lbl)
					if aRow.Pressed() {
						aRow.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, aRow, 0.985, u.host.MotionDisabled(c))
					aRow.Children(func() {
						ui.Text(c, act.lbl).FontSize(kit.FontReading).TextColor(p.Text).SingleLine()
						kit.ForwardIcon.StandardView(c, p.Muted)
					})
					aRow.OnClick(func() {
						u.host.TouchHapticSelection(c)
						open = false
						u.HostData.ActiveFilterSheet = UsageFilterSheetNone
						act.fn()
					})
				}
			})
		})
	})
	if wasOpen && !open && u.HostData.ActiveFilterSheet == UsageFilterSheetHosts {
		u.HostData.ActiveFilterSheet = UsageFilterSheetNone
	}
}

func (u *Controller) renderUsageProviderFilterControl(c *ui.Context, uc usageTopbarCtx) {
	p, tx, popupColor, menuOpts, phone := uc.p, uc.tx, uc.popupColor, uc.menuOpts, uc.phone
	hidden := u.usageHiddenProvidersSet()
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
	provBtn := ui.ButtonBase(c.Key("usage-provider-filter")).Height(u.host.TouchControlSize(c, 26)).
		AlignItems(ui.Center).Label(provLabel).Shrink(1)
	kit.ApplyTouchPressScale(c, provBtn, 0.95, u.host.MotionDisabled(c))
	if phone {
		filtered := visCount < len(kongproto.AllProviders)
		provBtn.Children(func() {
			chip := ui.Row(c).Height(34).Padding(0, 12).Radius(17).Gap(5).AlignItems(ui.Center).Shrink(1)
			fg := p.Text
			iconFg := p.Muted
			if filtered {
				bg := p.AccentContainer
				if bg.A == 0 {
					bg = p.Accent.Alpha(0.16)
				}
				if provBtn.Pressed() {
					bg = p.Accent.Alpha(0.24)
				}
				chip.Background(bg).Border(1, p.Accent.Alpha(0.45))
				fg = p.Accent
				iconFg = p.Accent
			} else if provBtn.Pressed() {
				chip.Background(p.Pressed).Border(0.5, p.Border.Alpha(0.65))
			} else {
				chip.Background(p.Text.Alpha(0.05)).Border(0.5, p.Border.Alpha(0.65))
			}
			chip.Children(func() {
				ui.Text(c, provLabel).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Shrink(1)
				kit.ChevronUpDown.StandardView(c, iconFg)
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
			ui.Text(c, provLabel).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
			kit.ChevronUpDown.StandardView(c, p.Muted)
		})
	}
	if phone {
		wasOpen := u.HostData.ActiveFilterSheet == UsageFilterSheetProviders
		open := wasOpen
		provBtn.OnClick(func() {
			u.host.TouchHapticSelection(c)
			u.toggleUsageFilterSheet(UsageFilterSheetProviders)
		})
		kit.PhonePopoverOrSheet(c, provBtn, kit.PhonePopoverSheetOpts{Key: "usage-prov-sheet", Open: &open, Title: tx.UsageAllProviders(), SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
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
					kit.ApplyTouchPressScale(c, allRow, 0.985, u.host.MotionDisabled(c))
					allRow.Children(func() {
						ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
							if allVis {
								kit.CheckIcon.StandardView(c, p.Accent)
							}
						})
						ui.Text(c, tx.UsageAllProviders()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1)
					})
					allRow.OnClick(func() {
						u.host.TouchHapticSelection(c)
						u.setUsageAllProvidersVisible()
						open = false
						u.HostData.ActiveFilterSheet = UsageFilterSheetNone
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
						kit.ApplyTouchPressScale(c, pRow, 0.985, u.host.MotionDisabled(c))
						pRow.Children(func() {
							ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
								if on {
									kit.CheckIcon.StandardView(c, p.Accent)
								}
							})
							ui.Text(c, lbl).FontSize(kit.FontReading).TextColor(p.Text).SingleLine().Grow(1)
						})
						pRow.OnClick(func() {
							u.host.TouchHapticSelection(c)
							u.toggleUsageProviderHidden(prov)
						})
					}
				})
			})
		})
		if wasOpen && !open && u.HostData.ActiveFilterSheet == UsageFilterSheetProviders {
			u.HostData.ActiveFilterSheet = UsageFilterSheetNone
		}
	} else {
		provBtn.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(tx.UsageAllProviders()).Checked(visCount == len(kongproto.AllProviders)).Chosen() {
				u.setUsageAllProvidersVisible()
			}
			m.Separator()
			for _, prov := range kongproto.AllProviders {
				if m.Item(usageProviderDisplayName(prov)).Checked(!hidden[prov]).Chosen() {
					u.toggleUsageProviderHidden(prov)
				}
			}
		}, menuOpts)
	}
}

func (u *Controller) renderUsageTopbarPickers(c *ui.Context, uc usageTopbarCtx) {
	p, tx, popupColor, menuOpts := uc.p, uc.tx, uc.popupColor, uc.menuOpts
	showingLimits, compact, phone := uc.showingLimits, uc.compact, uc.phone
	up := u.host.UsagePrefs()
	if !showingLimits {
		daysOpts := []int{1, 7, 30, 90}
		dayLabels := []string{tx.UsagePeriod24h(), tx.UsagePeriod7d(), tx.UsagePeriod30d(), tx.UsagePeriod90d()}
		if compact {
			curIdx := max(0, slices.Index(daysOpts, up.WindowDays))
			pBtn := ui.ButtonBase(c.Key("usage-period-compact")).Height(u.host.TouchControlSize(c, 28)).
				AlignItems(ui.Center).Label(dayLabels[curIdx])
			kit.ApplyTouchPressScale(c, pBtn, 0.95, u.host.MotionDisabled(c))
			if phone {
				pBtn.Children(func() {
					chip := ui.Row(c).Height(34).Padding(0, 12).Radius(17).Gap(5).AlignItems(ui.Center)
					if pBtn.Pressed() {
						chip.Background(p.Pressed).Border(0.5, p.Border.Alpha(0.65))
					} else {
						chip.Background(p.Text.Alpha(0.05)).Border(0.5, p.Border.Alpha(0.65))
					}
					chip.Children(func() {
						ui.Text(c, dayLabels[curIdx]).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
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
					ui.Text(c, dayLabels[curIdx]).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
					kit.ChevronUpDown.StandardView(c, p.Muted)
				})
			}
			if phone {
				wasOpen := u.HostData.ActiveFilterSheet == UsageFilterSheetPeriod
				open := wasOpen
				pBtn.OnClick(func() {
					u.host.TouchHapticSelection(c)
					u.toggleUsageFilterSheet(UsageFilterSheetPeriod)
				})
				kit.PhonePopoverOrSheet(c, pBtn, kit.PhonePopoverSheetOpts{Key: "usage-period-sheet", Open: &open, Title: dayLabels[curIdx], SheetBg: popupColor, BorderCol: p.BorderStrong}, func(_ ui.Element, _ bool) {
					ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Children(func() {
						for i, d := range daysOpts {
							d, lbl := d, dayLabels[i]
							sel := up.WindowDays == d
							dRow := ui.ButtonBase(c.Key("usage-period-opt-"+strconv.Itoa(d))).FillWidth().MinHeight(46).Padding(8, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Label(lbl)
							if dRow.Pressed() {
								dRow.Background(p.Pressed)
							} else if sel {
								dRow.Background(p.AccentContainer.Alpha(0.55)).Border(0.5, p.Accent.Alpha(0.35))
							}
							kit.ApplyTouchPressScale(c, dRow, 0.985, u.host.MotionDisabled(c))
							dRow.Children(func() {
								ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
									if sel {
										kit.CheckIcon.StandardView(c, p.Accent)
									}
								})
								txt := ui.Text(c, lbl).FontSize(kit.FontReading).TextColor(p.Text).Grow(1)
								if sel {
									txt.FontWeight(kit.WeightStrong).TextColor(p.Accent)
								}
							})
							dRow.OnClick(func() {
								u.host.TouchHapticSelection(c)
								u.selectUsageWindowDays(d)
								open = false
								u.HostData.ActiveFilterSheet = UsageFilterSheetNone
							})
						}
					})
				})
				if wasOpen && !open && u.HostData.ActiveFilterSheet == UsageFilterSheetPeriod {
					u.HostData.ActiveFilterSheet = UsageFilterSheetNone
				}
			} else {
				pBtn.PopoverMenuButton(func(m *ui.Menu) {
					for i, d := range daysOpts {
						if m.Item(dayLabels[i]).Radio(up.WindowDays == d).Chosen() {
							u.selectUsageWindowDays(d)
						}
					}
				}, menuOpts)
			}
		} else {
			usageSegmented(c, "usage-period-seg", u.usageSegmentedAnim(), &u.WindowSeg, dayLabels...).OnChange(func() {
				if u.WindowSeg >= 0 && u.WindowSeg < len(daysOpts) {
					u.selectUsageWindowDays(daysOpts[u.WindowSeg])
				}
			})
		}
	}

	metrics := []string{"cost", "tokens", "limits"}
	metricLabels := []string{tx.UsageMetricCost(), tx.UsageMetricTokens(), tx.UsageMetricLimits()}
	if !phone {
		usageSegmented(c, "usage-metric-seg", u.usageSegmentedAnim(), &u.MetricSeg, metricLabels...).OnChange(func() {
			if u.MetricSeg >= 0 && u.MetricSeg < len(metrics) {
				u.selectUsageMetric(metrics[u.MetricSeg])
			}
		})
	}
}

func (u *Controller) renderUsageTopbarIconActions(c *ui.Context, uc usageTopbarCtx) {
	t, p, tx, phone := uc.t, uc.p, uc.tx, uc.phone
	disableMotion := u.host.MotionDisabled(c)
	if uc.embedded {
		btnSize := u.host.TouchControlSize(c, 44)
		kit.PhoneTopBarIconButton(c, kit.PhoneTopBarIconButtonOpts{
			Key:           "usage-refresh-btn",
			Label:         tx.UsageRefresh(),
			Size:          btnSize,
			Palette:       p,
			DisableMotion: disableMotion,
			Disabled:      u.Refreshing,
			RenderIcon: func(fg ui.Color) {
				if u.Refreshing {
					kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, disableMotion)
				} else {
					kit.RefreshIcon.StandardView(c, fg)
				}
			},
			OnClick: func() {
				u.host.TouchHapticSelection(c)
				u.refreshUsageActive()
			},
		})
		kit.PhoneHomeTopBarUtilities(c, kit.PhoneHomeTopBarUtilitiesOpts{
			Theme:         t,
			Palette:       p,
			Tx:            tx,
			KeyPrefix:     "phone-usage",
			ButtonSize:    btnSize,
			DisableMotion: disableMotion,
			OnToggleTheme: func() {
				u.host.TouchHapticSelection(c)
				u.host.MobileToggleAppearance(c)
			},
			OnOpenSettings: func() {
				u.host.TouchHapticSelection(c)
				u.host.OpenSettings()
			},
		})
		return
	}

	iconBtnSize := u.host.TouchControlSize(c, 28)
	refBtn := ui.ButtonBase(c.Key("usage-refresh-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
		Label(tx.UsageRefresh()).Tooltip(tx.UsageRefresh()).Disabled(u.Refreshing)
	kit.ApplyTouchPressScale(c, refBtn, 0.92, disableMotion)
	if phone {
		refBtn.Children(func() {
			pill := ui.Box(c).Size(32, 32).Radius(16).Center()
			if refBtn.Pressed() {
				pill.Background(p.Pressed)
			} else {
				pill.Background(p.SurfaceSubtle).Border(0.75, p.Border)
			}
			pill.Children(func() {
				if u.Refreshing {
					kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, disableMotion)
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
			if u.Refreshing {
				kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, disableMotion)
			} else {
				kit.RefreshIcon.StandardView(c, p.Muted)
			}
		})
	}
	refBtn.OnClick(func() {
		u.host.TouchHapticSelection(c)
		u.refreshUsageActive()
	})

	closeBtn := ui.ButtonBase(c.Key("usage-close-btn")).Size(iconBtnSize, iconBtnSize).Radius(8).Center().
		Label(tx.UsageClose()).Tooltip(tx.UsageClose())
	kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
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
		u.host.TouchHapticLight(c)
		u.Close()
	})
}
