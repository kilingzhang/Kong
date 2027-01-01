package sidebar

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type sidebarTriageMatchKey struct{}

// triageBar leaves in the list what asks for the user or is at work, and groups
// it by project.
func (d *pen) triageBar() {
	ctl := d.ctl
	counts := live.Of(func() desktopTriageCounts { return ctl.list.counts })
	ui.Row().Style(wide, s.Height(26), stays, s.Padding(1, 2), s.Gap(4)).Children(func() {
		kit.HoldSelection(ui.Row().Style(takes, s.Gap(3)), func() {
			d.triagePill(DesktopFilterAll, d.tx.SidebarFilterAll(), nil, live.Just(d.p.Text), live.Just(d.surf.RowSelected))
			asks := func() s.Color {
				switch n := counts(); {
				case n.AttentionHasPending || n.AttentionHasStall:
					return d.states.Pending
				case n.AttentionHasFailed:
					return d.states.Failed
				}
				return d.states.Completed
			}
			d.triagePill(DesktopFilterAttention, d.tx.SidebarFilterAttention(), func() int { return counts().AttentionCount }, asks, func() s.Color { return asks().Alpha(.14) })
			d.triagePill(DesktopFilterRunning, d.tx.SidebarFilterRunning(), func() int { return counts().RunningCount }, live.Just(d.states.Running), live.Just(d.states.Running.Alpha(.14)))
		})
		on := live.Of(func() bool { return ctl.shelves.Triage.GroupMode == SidebarGroupByProject })
		label := live.Of(func() string {
			if on() {
				return d.tx.SidebarGroupByStatus()
			}
			return d.tx.SidebarGroupByProject()
		})
		btn := ui.ButtonBase().Label(label).Tooltip(label).AccessSelected(on).Style(s.Width(24), s.Height(22), s.Radius(6), centre, stays).
			OnClick(tapped(ctl.toggleDesktopGroupMode))
		tone := d.toggleTone(btn, on)
		kit.ApplyTouchPressScale(btn, .94, d.still)
		btn.Children(func() { kit.AgentFolderIcon.StandardView(tone) })
	})
}

// triagePill leaves in the list what a filter asks for, and everything again.
func (d *pen) triagePill(is DesktopStatusFilter, label string, count func() int, tint, ground func() s.Color) {
	ctl := d.ctl
	on := live.Of(func() bool { return ctl.shelves.Triage.Filter == is })
	btn := ui.ButtonBase().Role(ui.RoleTab).AccessSelected(on).Label(label).Style(s.Height(22), s.Padding(0, 7), s.Radius(7), s.Gap(4), stays).
		OnClick(tapped(func() {
			to := is
			if on() {
				to = DesktopFilterAll
			}
			if ctl.shelves.Triage.Filter != to {
				ctl.shelves.Triage.Filter = to
				ctl.shelves.SidebarListScroll.ScrollTo(0, 0)
			}
		}))
	over, down := kit.Over(btn), kit.Down(btn)
	btn.Style(s.Background(func() s.Color {
		switch {
		case on():
			return s.Transparent // the mark is its ground
		case down():
			return d.p.Pressed
		case over():
			return d.surf.RowHover
		}
		return s.Transparent
	}), s.TextColor(func() s.Color {
		switch {
		case on():
			return tint()
		case over() || down():
			return d.p.Text
		}
		return d.tones.Section
	}))
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, .96, d.still)
	kit.HoldSelection(btn, func() {
		live.Show(on, func() {
			mark := ui.Box().Style(fills, s.Radius(7), s.Background(ground)).IgnoreInput(true)
			kit.ApplySharedSelectionMatch(mark, sidebarTriageMatchKey{})
		})
		if is == DesktopFilterAttention {
			live.Show(func() bool { return count() > 0 }, func() { kit.RenderStatusDot(6, tint) })
		}
		d.line(label, kit.FontCaption, kit.WeightRegular, s.Color{}).Style(s.When(on, s.FontWeight(kit.WeightMedium)))
		if count != nil {
			live.Show(func() bool { return count() > 0 }, func() {
				d.count(count, kit.FontCaption, kit.WeightMedium, func() s.Color {
					if on() {
						return tint()
					}
					return d.tones.Meta
				})
			})
		}
	})
}

// toggleTone gives a button with an icon that switches something its ground, and
// tells the tone of the icon. While it is on it has the accent of the app, so
// that it never looks as if the pointer were on it.
func (d *pen) toggleTone(btn ui.Element, on func() bool) func() s.Color {
	over, down := kit.Over(btn), kit.Down(btn)
	btn.Style(s.Background(func() s.Color {
		switch {
		case on() && (over() || down()):
			return d.p.Accent.Alpha(.20)
		case on():
			return d.p.Accent.Alpha(.14)
		case down():
			return d.p.Pressed
		case over():
			return d.surf.RowHover
		}
		return s.Transparent
	}))
	kit.ApplyHoverColorTransition(btn)
	return func() s.Color {
		if on() {
			return d.p.Accent
		}
		return kit.SidebarChromeIconTone(d.ctl.h.Material(), d.t, d.p, over() || down())
	}
}

// filteredOut says that a filter leaves no chat, and ends it.
func (d *pen) filteredOut() {
	ctl := d.ctl
	ui.Column().Style(wide, s.Padding(24, 8), s.Gap(8), middle).Children(func() {
		ui.Text(live.Of(func() string {
			switch t := ctl.shelves.Triage; {
			case t.Filter == DesktopFilterRunning:
				return d.tx.SidebarFilterRunningEmpty()
			case t.Filter == DesktopFilterAll:
				return d.tx.SidebarHideIdleEmpty()
			}
			return d.tx.SidebarFilterAttentionEmpty()
		})).Style(s.FontSize(kit.FontLabel), s.TextColor(d.tones.Section), s.TextAlign(s.Center))
		btn := ui.ButtonBase().Label(d.tx.SidebarShowAllSessions()).Style(s.Height(24), s.Radius(6), s.Padding(0, 10), stays, s.BorderWidth(.5), s.BorderColor(d.p.Border)).
			OnClick(tapped(func() {
				ctl.shelves.Triage.Filter, ctl.shelves.Triage.HideIdle = DesktopFilterAll, false
				ctl.shelves.SidebarListScroll.ScrollTo(0, 0)
			}))
		d.lit(btn, d.tones.TitleRecede, d.surf.RowHover)
		btn.Children(func() { d.line(d.tx.SidebarShowAllSessions(), kit.FontLabel, kit.WeightMedium, s.Color{}) })
	})
}
