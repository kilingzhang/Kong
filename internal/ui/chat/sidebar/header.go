package sidebar

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (ctl *Controller) AnySessionRunning() bool {
	for _, sess := range ctl.h.IndexSessions() {
		if kit.SessionHasActiveWork(sess) {
			return true
		}
	}
	return false
}

// header has the search, what the list leaves out, and the buttons of the list.
func (d *pen) header() {
	row := ui.Row().Style(wide, stays, s.Padding(0, 2), s.Gap(6), s.MinWidth(0))
	row.Children(func() {
		d.searchField()
		d.scopeChip()
		ui.Row().Style(stays, s.Gap(2)).Children(func() { d.headerButtons(row) })
	})
}

// searchField looks for chats as the user writes.
func (d *pen) searchField() {
	ctl, p := d.ctl, d.p
	rest, over, focus := p.Text.Alpha(.045), p.Text.Alpha(.075), d.surf.RowHover
	if d.t.Dark && d.glass {
		rest = p.Text.Alpha(.06)
	}
	if d.touch {
		rest = over
	}
	if !d.t.Dark {
		focus = p.SurfaceRaised
		if d.glass {
			focus = s.RGBA(255, 255, 255, .78)
		}
	}
	lit := []s.Attr{s.Background(focus), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.55)), s.TextColor(p.Text)}
	box := ui.Row().Style(
		s.Grow(1), s.MinWidth(0), s.Height(kit.WorkspaceControlSize(HeaderHeight)), s.Radius(6), s.Gap(7), s.Padding(0, 7),
		s.Background(rest), s.BorderWidth(.5), s.BorderColor(p.Border.Alpha(.55)), s.TextColor(d.tones.Meta),
	)
	kit.ApplyHoverColorTransition(box)
	box.Children(func() {
		kit.AgentSearchIcon.StandardView(s.Color{}).Style(stays)
		query := live.Field(func() *string { return ctl.searchQuery })
		in := ui.TextInputBase(query).Placeholder(d.tx.SidebarSearchPlaceholder())
		in.OnChange(func() {
			ctl.search.SearchHighlightIdx = 0
			ctl.h.SessionSearchQueryChanged(query.Peek(), in.Composing())
		})
		in.OnTextKey(ctl.searchKey)
		in.Label(d.tx.SidebarSearchLabel()).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.PlaceholderColor(d.tones.Meta))
		box.Style(kit.Hovered(s.Background(over), s.TextColor(p.Text)), kit.Holds(in.Focused, lit...))
		in.OnFocus(func(on bool) {
			if on {
				ctl.h.SessionSearchWarmUp()
			}
		})
		live.Sync(func() {
			if ctl.search.SearchPendingFocus {
				ctl.search.SearchPendingFocus = false
				in.Focus()
			}
		})
		live.Show(func() bool { return *ctl.searchQuery != "" }, func() {
			size := kit.WorkspaceControlSize(18)
			btn := ui.ButtonBase().KeepFocus().Label(d.tx.SidebarSearchClear()).Tooltip(d.tx.SidebarSearchClear()).Style(s.Width(size), s.Height(size), s.Radius(4), centre, stays)
			d.lit(btn, kit.SidebarChromeIconTone(ctl.h.Material(), d.t, p, false), p.Hover)
			btn.Children(func() { kit.CloseIcon.StandardView(s.Color{}) })
			kit.BindTouchClick(btn, func() {
				ctl.endSearch()
				in.Focus()
			})
		})
	})
}

func (ctl *Controller) endSearch() {
	*ctl.searchQuery = ""
	ctl.search.SearchHighlightIdx = 0
	ctl.h.SessionSearchQueryChanged("", false)
}

// searchKey has the arrows choose among the chats that a search found, and Return
// open one.
func (ctl *Controller) searchKey(k ui.TextKey) bool {
	switch k.Key {
	case ui.KeyDown, ui.KeyUp, ui.KeyEnter:
		found := ctl.h.MatchingSessions(*ctl.searchQuery)
		n := len(found)
		if n == 0 || k.Key == ui.KeyEnter && k.Mods != 0 {
			return false
		}
		switch k.Key {
		case ui.KeyDown:
			ctl.search.SearchHighlightIdx = (ctl.search.SearchHighlightIdx + 1) % n
		case ui.KeyUp:
			ctl.search.SearchHighlightIdx = (ctl.search.SearchHighlightIdx - 1 + n) % n
		default:
			ctl.h.SetCompactSidebarOpen(false)
			ctl.h.OpenSessionFromSearch(found[ctl.foundAt(n)].ID)
		}
		return true
	case ui.KeyEscape:
		if *ctl.searchQuery != "" {
			ctl.endSearch()
			return true
		}
	}
	return false
}

// scopeChip names whose chats the list shows, and has it show them all again. It is
// not there without a filter.
func (d *pen) scopeChip() {
	ctl := d.ctl
	text := live.Of(func() string { return strings.Join(ctl.filterScope(d.tx), " · ") })
	live.Show(func() bool { return text() != "" }, func() {
		label := func() string { return d.tx.SidebarClearFilterScope(text()) }
		ui.ButtonBase().KeepFocus().Label(label).Tooltip(label).Style(
			s.MaxWidth(s.Percent(30)), gives, s.Height(kit.WorkspaceControlSize(24)), s.Padding(0, 4, 0, 6), s.Gap(2), s.Radius(6),
			s.Background(d.p.Text.Alpha(.07)), kit.Hovered(s.Background(d.p.Hover)), s.Pressed(s.Background(d.p.Pressed)),
		).OnClick(ctl.h.ClearSidebarFilters).Children(func() {
			d.line(text, kit.FontCaption, kit.WeightMedium, d.tones.Section)
			kit.CloseIcon.StandardView(d.tones.Section).Style(stays)
		})
	})
}

// filterScope names whose chats the list shows, nothing for all of them.
func (ctl *Controller) filterScope(tx locales.Messages) (scope []string) {
	switch n := len(ctl.search.MachineFilterIDs); {
	case n == 1:
		scope = append(scope, ctl.deviceName(tx, ctl.h.SingleMachineFilterID()))
	case n > 1:
		scope = append(scope, tx.SidebarFilterDeviceCount(n))
	}
	if n := len(ctl.search.ProjectFilterIDs); n > 0 {
		if projects := ctl.h.ScopedFilterProjects(); n == 1 && len(projects) == 1 {
			return append(scope, kit.ProjectDisplayName(tx, projects[0]))
		}
		scope = append(scope, tx.SidebarFilterProjectCount(n))
	}
	return scope
}

// filterLabel says whose chats the list shows, and whether that leaves any out.
func (ctl *Controller) filterLabel(tx locales.Messages) (label string, on bool) {
	projects, chosen, machines := ctl.h.ScopedFilterProjects(), len(ctl.search.ProjectFilterIDs), len(ctl.search.MachineFilterIDs)
	switch {
	case len(projects) == 1:
		label = tx.SidebarProjectFilterActive(kit.ProjectDisplayName(tx, projects[0]))
	case len(projects) > 1:
		label = tx.SidebarProjectFilterMulti(strconv.Itoa(len(projects)))
	case chosen > 0:
		label = tx.SidebarProjectFilterMulti(strconv.Itoa(chosen))
	default:
		label = tx.SidebarProjectFilter()
	}
	switch {
	case machines == 1:
		machine := ctl.deviceName(tx, ctl.h.SingleMachineFilterID())
		if chosen > 0 {
			label += " · " + machine
		} else {
			label = tx.SidebarShowingChatsFrom(machine)
		}
	case machines > 1 && chosen > 0:
		label += " · " + tx.SidebarFilterDeviceCount(machines)
	case machines > 1:
		label = tx.SidebarShowingChatsFromCount(machines)
	}
	return label, machines+chosen > 0
}

// headerButton is a button of the header. icon draws in the tone it is given.
func (d *pen) headerButton(label, tip func() string, on func() bool, press func(), icon func(tone func() s.Color)) ui.Element {
	size := kit.WorkspaceControlSize(28)
	btn := ui.ButtonBase().Label(label).Tooltip(tip).Style(s.Width(size), s.Height(size), s.Radius(6), centre, stays)
	tone := d.toggleTone(btn, on)
	btn.Children(func() {
		in := ui.Box().Style(centre)
		kit.ApplyTouchPressScaleTarget(btn, in, .88, d.still)
		in.Children(func() { icon(tone) })
	})
	kit.BindTouchClick(btn, press)
	return btn
}

func (d *pen) headerButtons(row ui.Element) {
	ctl, tx, never := d.ctl, d.tx, live.Just(false)
	if d.touch {
		d.headerButton(tx.PaletteTitle, tx.PaletteTitle, never, func() {
			kit.PlayTouchHapticLight()
			ctl.h.SetCompactSidebarOpen(false)
			ctl.OpenQuickPalette(false)
		}, func(tone func() s.Color) { kit.AgentBoltOutlineIcon.StandardView(tone) })
	}
	live.Show(func() bool { return ctl.shows() != showsNoProjects }, func() {
		idle := live.Of(ctl.isHideIdle)
		d.headerButton(tx.SidebarPulseOnly, func() string {
			if idle() {
				return tx.SidebarPulseOnlyOnTooltip()
			}
			return tx.SidebarPulseOnlyTooltip()
		}, idle, tapped(ctl.toggleHideIdle), func(tone func() s.Color) { kit.SidebarFocusActiveIcon.StandardView(tone) }).AccessSelected(idle)
		live.From(ctl.isCompactRows, func(short bool) {
			label, icon := tx.SidebarRowsCompact, kit.UnzoomIcon
			if short {
				label, icon = tx.SidebarRowsComfortable, kit.ZoomIcon
			}
			d.headerButton(label, label, live.Just(short), tapped(ctl.toggleCompactRows), func(tone func() s.Color) { icon.StandardView(tone) })
		})
		label := live.Of(func() string {
			label, _ := ctl.filterLabel(tx)
			return label
		})
		btn := d.headerButton(label, label, live.Of(func() bool {
			_, on := ctl.filterLabel(tx)
			return on || ctl.search.ProjectFilterOpen
		}), tapped(ctl.toggleProjectFilter), d.filterMark)
		d.projectFilter(btn, row)
	})
	if !d.touch {
		d.headerButton(tx.SidebarNewChat, func() string {
			tip := tx.AgentNewSession()
			if keys := ctl.h.ShortcutDisplayFor("session.new"); keys != "" {
				tip += "  " + keys
			}
			return tip
		}, never, func() {
			ctl.h.SetCompactSidebarOpen(false)
			ctl.search.ProjectFilterOpen = false
			ctl.h.TriggerShortcutNewSession()
		}, func(tone func() s.Color) { kit.AgentSquarePenIcon.StandardView(tone) })
	}
}

// filterMark is what the button of the filter shows: the projects the list is of,
// or that they are still being asked for.
func (d *pen) filterMark(tone func() s.Color) {
	ctl := d.ctl
	type mark struct {
		busy, machines bool
		first, second  string // projects
	}
	live.From(func() mark {
		m := mark{busy: ctl.h.SyncPending(ctl.search.SelectedProjectID), machines: len(ctl.search.MachineFilterIDs) > 0}
		projects := ctl.h.ScopedFilterProjects()
		if len(projects) > 0 {
			m.first = projects[0].Name
		}
		if len(projects) > 1 {
			m.second = projects[1].Name
		}
		return m
	}, func(m mark) {
		monogram := func(name string, size, radius float32) {
			kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: d.t.Dark, P: d.p, Name: name, Size: size, Radius: radius})
		}
		switch {
		case m.busy:
			kit.RenderPixelOrbitSpinner(13, d.t.Dark, d.p, d.still)
		case m.second != "":
			ground := d.p.SurfaceSubtle
			if d.glass {
				if ground = d.p.Canvas; !d.t.Dark {
					ground = ground.Mix(s.Hex("#ffffff"), .55)
				}
				ground.A = 255
			}
			ui.Box().Style(s.Width(22), s.Height(16), stays).Children(func() {
				ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(1), s.Width(14), s.Height(14)).Children(func() { monogram(m.first, 14, 3.5) })
				ui.Box().Style(s.Position(s.Absolute), s.Left(6), s.Top(0), s.Width(16), s.Height(16), s.Radius(4.5), s.Background(ground), centre).Children(func() {
					monogram(m.second, 14, 3.5)
				})
			})
		case m.first != "":
			monogram(m.first, 16, 4)
		case m.machines:
			kit.SidebarMachineIcon.StandardView(tone)
		default:
			kit.AgentListFilterIcon.StandardView(tone)
		}
	})
}
