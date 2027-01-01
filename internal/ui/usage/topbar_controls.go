package usage

import (
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (pg page) popup() s.Color {
	_, _, _, _, _, _, _, popup := kit.SettingsSurfacesFor(pg.t)
	return popup
}

// filters choose the devices and the providers whose numbers the page adds up.
func (pg page) filters() {
	p, tx := pg.p, pg.tx
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
		slash := func() {
			if !pg.phone {
				ui.Text("/").Style(s.FontSize(kit.FontBody), s.TextColor(p.Tertiary), s.SingleLine(true))
			}
		}
		if !pg.phone {
			// The filter chips carry 10pt of hover padding; match it after the
			// title so both slashes sit centered between their neighbours.
			ui.Text(tx.UsageTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Margin(0, 10, 0, 0))
		}
		slash()
		pg.hostFilter()
		// Magpie's own providers are a list on the page.
		live.Show(func() bool { return pg.metric() != "magpie" }, func() {
			slash()
			pg.providerFilter()
		})
	})
}

// chip is a button of the bar that opens a choice: a pill on a phone, tinted
// while narrowed, and plain words on a computer.
func (pg page) chip(key string, label func() string, narrowed func() bool, shape ...s.Attr) ui.Element {
	p := pg.p
	label = live.Of(label)
	btn := ui.ButtonBase().Key(key).Style(s.Height(kit.WorkspaceControlSize(26)), s.Align(s.Center), s.Shrink(1), s.TextColor(p.Text)).Label(label)
	kit.ApplyTouchPressScale(btn, 0.95, kit.MotionContextDisabled())
	words := func(weight int) {
		ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(s.Weight(weight)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1))
	}
	if !pg.phone {
		return btn.Style(s.Padding(0, 10), s.Radius(8), s.Gap(5)).Style(shape...).Style(kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Children(func() {
			words(kit.WeightRegular)
			kit.ChevronUpDown.StandardView(p.Muted)
		})
	}
	tint := p.AccentContainer
	if tint.A == 0 {
		tint = p.Accent.Alpha(0.16)
	}
	narrowed = live.Of(narrowed)
	return btn.Group().Children(func() {
		ui.Row().Style(s.Height(34), s.Padding(0, 12), s.Radius(17), s.Gap(5), s.Align(s.Center), s.Shrink(1),
			s.Background(p.Text.Alpha(0.05)), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.65)), s.GroupPressed(s.Background(p.Pressed)),
			s.When(narrowed, s.Background(tint), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.45)), s.TextColor(p.Accent), s.GroupPressed(s.Background(p.Accent.Alpha(0.24))))).
			Children(func() {
				words(kit.WeightMedium)
				kit.ChevronUpDown.StandardView(func() s.Color {
					if narrowed() {
						return p.Accent
					}
					return p.Muted
				})
			})
	})
}

// sheet opens a filter's choice from below on a phone.
func (pg page) sheet(btn ui.Element, key string, kind UsageFilterSheetKind, title string, rows func(done func())) {
	open := live.Via(
		func() bool { return pg.HostData.ActiveFilterSheet == kind },
		func(on bool) {
			if on {
				pg.HostData.ActiveFilterSheet = kind
			} else if pg.HostData.ActiveFilterSheet == kind {
				pg.HostData.ActiveFilterSheet = UsageFilterSheetNone
			}
		})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Set(!open.Peek())
	})
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{Key: key, Open: open, Title: title, SheetBg: pg.popup(), BorderCol: pg.p.BorderStrong}, func(ui.Element, bool) {
		ui.ScrollView().Key(key+"-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 10, 0), s.Gap(4)).Children(func() {
				rows(func() { pg.HostData.ActiveFilterSheet = UsageFilterSheetNone })
			})
		})
	})
}

// sheetRow is a line of such a sheet, with a mark while it is chosen and then
// looking like chosen.
func (pg page) sheetRow(key string, label func() string, on func() bool, chosen s.Attr, words s.Attr, run func()) {
	p := pg.p
	on, label = live.Of(on), live.Of(label)
	row := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(8, 12), s.Radius(10), s.Gap(10), s.Align(s.Center), s.TextColor(p.Text),
		s.When(on, chosen), s.Pressed(s.Background(p.Pressed), s.BorderWidth(0))).Label(label)
	kit.ApplyTouchPressScale(row, 0.985, kit.MotionContextDisabled())
	row.Children(func() {
		ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			live.Show(on, func() { kit.CheckIcon.StandardView(p.Accent) })
		})
		ui.Text(label).Style(s.FontSize(kit.FontReading), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0), words)
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		run()
	})
}

// accented is how the line of the whole, or of the one chosen, looks.
func (pg page) accented() s.Attr {
	return s.Of(s.Background(pg.p.AccentContainer.Alpha(0.55)), s.BorderWidth(0.5), s.BorderColor(pg.p.Accent.Alpha(0.35)))
}

func (pg page) sheetLine() {
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(2, 0), s.Background(pg.p.Border))
}

// filterHosts are the devices to choose from.
func (u *Controller) filterHosts() []string {
	ids := u.host.AllHostIDs()
	if u.metric() == "magpie" {
		return u.magpieHostIDs(ids)
	}
	return ids
}

func (u *Controller) hostFilterText(tx locales.Messages) string {
	if u.HostData.SelectedHosts == nil {
		return tx.UsageAllHosts()
	}
	chosen := u.usageSelectedHostIDs()
	if u.metric() == "magpie" {
		chosen = u.magpieHostIDs(chosen)
	}
	if len(chosen) == 1 {
		return u.host.ServerLabel(chosen[0])
	}
	return tx.UsageHostsCount(len(chosen))
}

// hostLine is the name of a device and how it is.
func (u *Controller) hostLine(tx locales.Messages, sid string) string {
	state := tx.UsageHostStatusReady()
	switch conn, scanning, _ := u.host.HostReady(sid); {
	case !conn:
		state = tx.UsageHostStatusOffline()
	case u.HostData.HostIncompatible[sid]:
		state = tx.UsageHostStatusIncompatible()
	case scanning || u.HostData.SummaryLoading[sid] || u.HostData.LimitsLoading[sid]:
		state = tx.UsageHostStatusScanning()
	}
	return u.host.ServerLabel(sid) + " · " + state
}

func (u *Controller) hostShown(sid string) bool {
	return u.HostData.SelectedHosts == nil || u.HostData.SelectedHosts[sid]
}

func (u *Controller) showAllHosts() {
	u.HostData.SelectedHosts = nil
	u.fetchUsageActive(false)
}

func (u *Controller) toggleHost(sid string) {
	on := !u.hostShown(sid)
	if u.HostData.SelectedHosts == nil {
		u.HostData.SelectedHosts = make(map[string]bool)
		for _, h := range u.filterHosts() {
			u.HostData.SelectedHosts[h] = true
		}
	}
	u.HostData.SelectedHosts[sid] = on
	u.fetchUsageActive(false)
}

func (pg page) hostFilter() {
	u, p, tx := pg.Controller, pg.p, pg.tx
	btn := pg.chip("usage-host-filter", func() string { return u.hostFilterText(tx) }, func() bool { return u.HostData.SelectedHosts != nil })
	pages := []struct {
		key, label string
		open       func()
	}{
		{"usage-host-prices", tx.UsageModelPricesMenu(), func() { u.openUsagePriceOverridesDialog("") }},
		{"usage-host-magpie", tx.UsageMagpieAddress(), func() { u.openMagpieAddress("") }},
	}
	if !pg.phone {
		btn.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(tx.UsageAllHosts()).Checked(u.HostData.SelectedHosts == nil).OnClick(u.showAllHosts)
			m.Separator()
			for _, sid := range u.filterHosts() {
				m.Item(u.hostLine(tx, sid)).Checked(u.hostShown(sid)).OnClick(func() { u.toggleHost(sid) })
			}
			m.Separator()
			for _, page := range pages {
				m.Item(page.label).OnClick(page.open)
			}
		}, kit.SettingsMenuLook(pg.p))
		return
	}
	pg.sheet(btn, "usage-host-sheet", UsageFilterSheetHosts, tx.UsageAllHosts(), func(done func()) {
		pg.sheetRow("usage-host-all", live.Just(tx.UsageAllHosts()), func() bool { return u.HostData.SelectedHosts == nil }, pg.accented(), s.FontWeight(kit.WeightMedium), func() {
			u.showAllHosts()
			done()
		})
		pg.sheetLine()
		live.Each(u.filterHosts, func(sid string) string { return sid }, func(sid string, _ func() string) {
			pg.sheetRow("usage-host-row-"+sid, func() string { return u.hostLine(tx, sid) }, func() bool { return u.hostShown(sid) }, s.Background(p.SurfaceSubtle), s.Of(), func() { u.toggleHost(sid) })
		})
		pg.sheetLine()
		for _, page := range pages {
			row := ui.ButtonBase().Key(page.key).Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 12), s.Radius(10), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Pressed(s.Background(p.Pressed))).Label(page.label)
			kit.ApplyTouchPressScale(row, 0.985, kit.MotionContextDisabled())
			row.Children(func() {
				ui.Text(page.label).Style(s.FontSize(kit.FontReading), s.TextColor(p.Text), s.SingleLine(true))
				kit.ForwardIcon.StandardView(p.Muted)
			})
			row.OnClick(func() {
				kit.PlayTouchHapticSelection()
				done()
				page.open()
			})
		}
	})
}

// providersShown are the providers to choose from, and those that are chosen.
func (u *Controller) providersShown() (listed, shown []kongproto.NamedProvider) {
	listed, hidden := u.usageListedProviders(), u.usageHiddenProvidersSet()
	for _, prov := range listed {
		if !hidden[prov.Kind] {
			shown = append(shown, prov)
		}
	}
	return listed, shown
}

func (u *Controller) providerShown(kind kongproto.ProviderKind) bool {
	return !slices.Contains(u.host.UsagePrefs().HiddenProviders, string(kind))
}

func (u *Controller) allProvidersShown() bool {
	listed, shown := u.providersShown()
	return len(shown) == len(listed)
}

func (u *Controller) providerFilterText(tx locales.Messages) string {
	switch listed, shown := u.providersShown(); {
	case len(shown) == 0:
		return tx.UsageNoProviders()
	case len(shown) == 1:
		return shown[0].Name
	case len(shown) < len(listed):
		return tx.UsageProvidersCount(len(shown))
	}
	return tx.UsageAllProviders()
}

func (pg page) providerFilter() {
	u, p, tx := pg.Controller, pg.p, pg.tx
	btn := pg.chip("usage-provider-filter", func() string { return u.providerFilterText(tx) }, func() bool { return !u.allProvidersShown() })
	if !pg.phone {
		btn.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(tx.UsageAllProviders()).Checked(u.allProvidersShown()).OnClick(u.setUsageAllProvidersVisible)
			m.Separator()
			for _, prov := range u.usageListedProviders() {
				m.Item(prov.Name).Checked(u.providerShown(prov.Kind)).OnClick(func() { u.toggleUsageProviderHidden(prov.Kind) })
			}
		}, kit.SettingsMenuLook(pg.p))
		return
	}
	pg.sheet(btn, "usage-prov-sheet", UsageFilterSheetProviders, tx.UsageAllProviders(), func(done func()) {
		pg.sheetRow("usage-prov-all", live.Just(tx.UsageAllProviders()), u.allProvidersShown, pg.accented(), s.FontWeight(kit.WeightMedium), func() {
			u.setUsageAllProvidersVisible()
			done()
		})
		pg.sheetLine()
		live.Each(u.usageListedProviders, func(prov kongproto.NamedProvider) kongproto.ProviderKind { return prov.Kind }, func(kind kongproto.ProviderKind, now func() kongproto.NamedProvider) {
			pg.sheetRow("usage-prov-row-"+string(kind), func() string { return now().Name }, func() bool { return u.providerShown(kind) }, s.Background(p.SurfaceSubtle), s.Of(), func() { u.toggleUsageProviderHidden(kind) })
		})
	})
}

// periods choose how far back the numbers go. What is left of a quota is always
// of now.
func (pg page) periods() {
	u, tx := pg.Controller, pg.tx
	names := []string{tx.UsagePeriod24h(), tx.UsagePeriod7d(), tx.UsagePeriod30d(), tx.UsagePeriod90d()}
	at := func() int {
		if i := slices.Index(usagePeriods, u.host.UsagePrefs().WindowDays); i >= 0 {
			return i
		}
		return slices.Index(usagePeriods, 30)
	}
	live.Show(func() bool { return u.metric() != "limits" }, func() {
		if !pg.compact {
			usageSegmented("usage-period-seg", live.Via(at, func(i int) { u.selectUsageWindowDays(usagePeriods[i]) }), names...)
			return
		}
		btn := pg.chip("usage-period-compact", func() string { return names[at()] }, live.Just(false), s.Height(kit.WorkspaceControlSize(28)), s.Background(pg.p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(pg.p.Border))
		if !pg.phone {
			btn.PopoverMenuButton(func(m *ui.Menu) {
				for i, days := range usagePeriods {
					m.Item(names[i]).Radio(at() == i).OnClick(func() { u.selectUsageWindowDays(days) })
				}
			}, kit.SettingsMenuLook(pg.p))
			return
		}
		pg.sheet(btn, "usage-period-sheet", UsageFilterSheetPeriod, tx.IssuesPartTime(), func(done func()) {
			for i, days := range usagePeriods {
				on := live.Of(func() bool { return u.host.UsagePrefs().WindowDays == days })
				pg.sheetRow("usage-period-opt-"+strconv.Itoa(days), live.Just(names[i]), on, pg.accented(), s.When(on, s.FontWeight(kit.WeightStrong), s.TextColor(pg.p.Accent)), func() {
					u.selectUsageWindowDays(days)
					done()
				})
			}
		})
	})
}

// actions are the buttons at the end of the bar.
func (pg page) actions() {
	u, p, tx := pg.Controller, pg.p, pg.tx
	refreshing := live.Of(func() bool { return u.Refreshing })
	refresh := func() {
		kit.PlayTouchHapticSelection()
		u.refreshUsageActive()
	}
	if pg.embedded {
		kit.PhoneHomeTopBarUtilities(kit.PhoneHomeTopBarUtilitiesOpts{
			Theme: pg.t, Palette: p, Tx: tx, KeyPrefix: "phone-usage", ButtonSize: kit.WorkspaceControlSize(44), DisableMotion: kit.MotionContextDisabled(),
			LeadingItems: []kit.PhoneTopBarUtilityItem{{Key: "usage-refresh-btn", Label: tx.UsageRefresh, Icon: kit.RefreshIcon, Busy: refreshing, OnClick: refresh}},
			OnToggleTheme: func() {
				kit.PlayTouchHapticSelection()
				u.host.MobileToggleAppearance()
			},
			OnOpenSettings: func() {
				kit.PlayTouchHapticSelection()
				u.host.OpenSettings()
			},
		})
		return
	}
	pg.iconButton("usage-refresh-btn", tx.UsageRefresh(), func() {
		live.Show(refreshing, func() { kit.RenderPixelOrbitSpinner(14, pg.t.Dark, p, kit.MotionContextDisabled()) }, func() { kit.RefreshIcon.StandardView(p.Muted) })
	}).Disabled(refreshing).OnClick(refresh)
	pg.iconButton("usage-close-btn", tx.UsageClose(), func() { kit.CloseIcon.StandardView(p.Muted) }).OnClick(func() {
		kit.PlayTouchHapticLight()
		u.Close()
	})
}

func (pg page) iconButton(key, label string, icon func()) ui.Element {
	p, size := pg.p, kit.WorkspaceControlSize(28)
	btn := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.Radius(8), s.Align(s.Center), s.Justify(s.Center)).Label(label).Tooltip(label)
	kit.ApplyTouchPressScale(btn, 0.92, kit.MotionContextDisabled())
	if !pg.phone {
		return btn.Style(kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Children(icon)
	}
	return btn.Group().Children(func() {
		ui.Box().Style(s.Width(32), s.Height(32), s.Radius(16), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceSubtle), s.BorderWidth(0.75), s.BorderColor(p.Border),
			s.GroupPressed(s.Background(p.Pressed), s.BorderWidth(0))).Children(icon)
	})
}
