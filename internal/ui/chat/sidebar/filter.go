package sidebar

import (
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// filterView is the panel that chooses whose chats the list shows, as it is open.
type filterView struct {
	*pen
	tones kit.AgentTones
	risen bool // from the bottom of the phone
	touch bool // sized for a finger
	high  float32
	shows func() filterChoices
}

// filterChoices are what the panel offers: all projects, each of them, and a
// folder of a computer to open as another one.
type filterChoices struct {
	projects []agentproto.Project
	folders  []filterFolder
}

type filterFolder struct{ server, label string }

// n counts them, with the one for all projects.
func (f filterChoices) n() int { return 1 + len(f.projects) + len(f.folders) }

func (ctl *Controller) toggleProjectFilter() {
	st := ctl.search
	if st.ProjectFilterOpen = !st.ProjectFilterOpen; st.ProjectFilterOpen {
		st.MachineFilterPicking = false
		st.ResetProjectFilterSearch()
		st.ProjectFilterPendingFocus = true
	}
}

// projectFilter opens the panel under a part of the sidebar, or over the page as a
// sheet.
func (d *pen) projectFilter(btn, under ui.Element) {
	ctl := d.ctl
	open := live.Field(func() *bool { return &ctl.search.ProjectFilterOpen })
	room := under.Size() // known before the panel opens
	kit.PhonePopoverOrSheet(under, kit.PhonePopoverSheetOpts{
		Key: "sidebar-project-filter-sheet", Open: open, Title: d.tx.SidebarProjectFilter(), SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
		Place: ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 5, EdgeMargin: 8},
	}, func(panel ui.Element, sheet bool) {
		v := &filterView{pen: d, tones: kit.AgentChatTones(ctl.h.Material(), d.t, d.p), risen: sheet, touch: sheet || d.touch, high: kit.WorkspaceControlSize(30)}
		if sheet {
			v.high = max(v.high, 44)
		} else {
			shadow := s.BoxShadow{Y: 10, Blur: 28, Spread: -2, Color: s.RGBA(15, 15, 22, .13)}
			if d.t.Dark {
				shadow = s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, .42)}
			}
			panel.Style(
				s.Width(func() float32 { return max(200, min(364, room.Get().Width)) }), s.MaxHeight(340), s.Padding(5), s.Gap(2), s.Radius(11),
				s.Background(d.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(d.surf.PopoverBorder), s.Shadow(shadow),
			)
		}
		panel.Children(v.draw)
	})
}

func (v *filterView) draw() {
	ctl := v.ctl
	v.shows = live.Memo(func() filterChoices { return ctl.filterChoices(v.tx, ctl.search.ProjectFilterQuery) })
	// With other computers it first asks for them, on a part of its own.
	live.From(ctl.h.HasRemoteHosts, func(remote bool) {
		if !remote {
			v.projects()
			return
		}
		const projects, computers = "projects", "computers"
		part := func(name string) {
			if name == computers {
				v.computers()
				return
			}
			v.computerChoice()
			v.projects()
		}
		at := live.Of(func() string {
			if ctl.search.MachineFilterPicking {
				return computers
			}
			return projects
		})
		if !v.risen {
			live.From(at, part)
			return
		}
		kit.SwipeLevels[string]{
			At: at, From: func(name string) (string, bool) { return projects, name == computers }, Draw: part,
			Back: ctl.leaveMachineChoices, Inset: kit.PhoneSheetPadX, Gap: 8, Foot: live.Just(float32(0)),
		}.Show()
	})
}

// leaveMachineChoices goes from the computers back to the projects.
func (ctl *Controller) leaveMachineChoices() {
	ctl.search.MachineFilterPicking = false
	ctl.search.ProjectFilterPendingFocus = true
}

func (ctl *Controller) filterChoices(tx locales.Messages, query string) filterChoices {
	found := filterChoices{projects: slices.DeleteFunc(ctl.h.FilteredProjects(query), func(proj agentproto.Project) bool {
		server, _ := kit.SplitServerEntityID(proj.ID)
		return !ctl.h.IsMachineInScope(server)
	})}
	if ctl.h.IsMachineInScope(kit.LocalServerID) {
		found.folders = append(found.folders, filterFolder{kit.LocalServerID, tx.AgentAddProject()})
	}
	for _, host := range ctl.h.RemoteHosts() {
		if host.Connected && !host.Disabled && ctl.h.IsMachineInScope(host.ID) {
			found.folders = append(found.folders, filterFolder{host.ID, tx.RemoteOpenFolderOnHost(ctl.h.ServerLabel(host.ID))})
		}
	}
	return found
}

// filterAt is the choice that the keys are on, -1 for none.
func (ctl *Controller) filterAt(of filterChoices) int {
	return min(ctl.search.ProjectFilterHighlight, of.n()-1)
}

// choose does what the choice at a place is for.
func (ctl *Controller) choose(of filterChoices, at int) bool {
	switch {
	case at < 0 || at >= of.n():
		return false
	case at == 0:
		ctl.h.ToggleProjectFilter("")
	case at <= len(of.projects):
		ctl.h.ToggleProjectFilter(of.projects[at-1].ID)
	default:
		ctl.search.ProjectFilterOpen = false
		ctl.h.OpenRemoteProjectPicker(of.folders[at-1-len(of.projects)].server, "")
	}
	return true
}

// projects has the projects, with their search.
func (v *filterView) projects() {
	v.search()
	if !v.risen {
		v.rule()
	}
	v.choices()
}

func (d *pen) rule() {
	ui.Box().Style(s.Height(1), stays, s.Margin(2), s.Background(d.surf.PopoverBorder))
}

func (v *filterView) search() {
	ctl, st, p := v.ctl, v.ctl.search, v.p
	row := ui.Row().Style(wide, s.Height(kit.WorkspaceControlSize(30)), stays, s.Padding(0, 8), s.Gap(8))
	if v.risen {
		row.Style(s.Radius(10), s.Background(p.SurfaceSubtle), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder))
	}
	row.Children(func() {
		ui.Box().Style(s.Width(18), s.Height(18), centre, stays).Children(func() { kit.AgentSearchIcon.StandardView(v.tones.Tertiary) })
		query := live.Field(func() *string { return &st.ProjectFilterQuery })
		in := ui.TextInputBase(query).Placeholder(v.tx.SidebarProjectSearchPlaceholder())
		in.OnChange(func() {
			// The first that is found is what Return takes.
			st.ProjectFilterHighlight = -1
			if q := strings.TrimSpace(query.Peek()); q != "" && len(ctl.filterChoices(v.tx, q).projects) > 0 {
				st.ProjectFilterHighlight = 1
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool { return ctl.filterKey(v.tx, k) })
		in.Label(v.tx.SidebarProjectSearchPlaceholder()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.PlaceholderColor(v.tones.Tertiary))
		live.Sync(func() {
			if st.ProjectFilterPendingFocus {
				st.ProjectFilterPendingFocus = false
				if !v.risen {
					in.Focus()
				}
			}
		})
		live.Show(func() bool { return st.ProjectFilterQuery != "" }, func() {
			size := float32(16)
			if v.risen || kit.HasTouchPointer() {
				size = 36
			}
			btn := ui.ButtonBase().KeepFocus().Label(v.tx.SidebarSearchClear()).Tooltip(v.tx.SidebarSearchClear()).Style(s.Width(size), s.Height(size), s.Radius(6), centre, stays).
				OnClick(func() {
					kit.PlayTouchHapticLight()
					st.ResetProjectFilterSearch()
					in.Focus()
				})
			v.lit(btn, kit.SidebarChromeIconTone(ctl.h.Material(), v.t, p, false), v.surf.RowHover)
			kit.ApplyTouchPressScale(btn, .92, v.still)
			btn.Children(func() { kit.CloseIcon.StandardView(s.Color{}) })
		})
	})
}

// filterKey has the arrows go through the choices, and Return take one.
func (ctl *Controller) filterKey(tx locales.Messages, k ui.TextKey) bool {
	st, of := ctl.search, ctl.filterChoices(tx, k.Text())
	switch k.Key {
	case ui.KeyDown:
		st.ProjectFilterHighlight = (max(-1, ctl.filterAt(of)) + 1) % of.n()
	case ui.KeyUp:
		at := ctl.filterAt(of)
		if at <= 0 {
			at = of.n()
		}
		st.ProjectFilterHighlight = at - 1
	case ui.KeyEnter:
		at := ctl.filterAt(of)
		if at < 0 && strings.TrimSpace(k.Text()) != "" && len(of.projects) > 0 {
			at = 1
		}
		return ctl.choose(of, at)
	case ui.KeyEscape:
		st.ProjectFilterOpen = false
	default:
		return false
	}
	return true
}

// filterLine is a line of the list: a choice, or what stands between them.
type filterLine struct {
	key    string
	at     int // of the choice, -1 for none
	folder filterFolder
}

const (
	filterAll   = "all"
	filterNone  = "none"
	filterRule  = "rule"
	filterStart = "add-"
)

func (f filterChoices) lines() []filterLine {
	lines := []filterLine{{key: filterAll}}
	for i, proj := range f.projects {
		lines = append(lines, filterLine{key: proj.ID, at: 1 + i})
	}
	if len(f.projects) == 0 {
		lines = append(lines, filterLine{key: filterNone, at: -1})
	}
	if len(f.folders) > 0 {
		lines = append(lines, filterLine{key: filterRule, at: -1})
	}
	for i, folder := range f.folders {
		lines = append(lines, filterLine{key: filterStart + folder.server, at: 1 + len(f.projects) + i, folder: folder})
	}
	return lines
}

func (v *filterView) choices() {
	ctl := v.ctl
	scroll := live.Keep[ui.ScrollState]("sidebar-project-filter")
	lines := live.Memo(func() []filterLine { return v.shows().lines() })
	list := live.Rows(lines, func(l filterLine) string { return l.key }, func(key string, line func() filterLine, _ ui.ListRow) {
		on := live.Of(func() bool { at := line().at; return at >= 0 && at == ctl.filterAt(v.shows()) })
		switch key {
		case filterAll:
			v.allRow(on)
		case filterNone:
			ui.Row().Style(s.Padding(8)).Children(func() { v.line(v.tx.SidebarNoMatchingProjects(), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary) })
		case filterRule:
			v.rule()
		default:
			if strings.HasPrefix(key, filterStart) {
				live.From(func() filterFolder { return line().folder }, func(to filterFolder) { v.folderRow(to, on) })
				return
			}
			live.From(func() agentproto.Project {
				of := v.shows()
				if i := line().at - 1; i >= 0 && i < len(of.projects) && of.projects[i].ID == key {
					return of.projects[i]
				}
				proj, _ := ctl.h.FindProject(key)
				return proj
			}, func(proj agentproto.Project) { v.projectRow(proj, on) })
		}
	}).EstimatedRowHeight(v.high+2).RowStyle(s.PaddingBottom(2)).Style(wide, s.Grow(1), s.MinHeight(0), s.MarginBottom(-2))
	ui.Watch(live.Of(func() int { return ctl.filterAt(v.shows()) }), func(at, was int) {
		if i := slices.IndexFunc(lines(), func(l filterLine) bool { return l.at == at }); at >= 0 && at != was && i >= 0 {
			list.ScrollTo(i, 0)
		}
	})
	list.TrackScroll(scroll).FocusRing(false).TabStop(false)
}

// choice is the look of a row that can be chosen: with ground while it is, and on
// while the keys are on it.
func (v *filterView) choice(btn ui.Element, chosen func() bool, ground s.Color, on func() bool) {
	btn.Style(kit.Hovered(s.Background(v.surf.RowHover)), s.When(on, s.Background(v.surf.RowHover)), kit.Holds(func() bool { return chosen() && !kit.Down(btn)() }, s.Background(ground)), s.Pressed(s.Background(v.p.Pressed)))
	kit.ApplyTouchPressScale(btn, .98, v.still)
}

func (v *filterView) button(label string) ui.Element {
	return ui.ButtonBase().Label(label).Style(wide, s.Height(v.high), stays, s.Radius(8), s.Padding(0, 10), s.Gap(8), s.Justify(s.Start), s.MinWidth(0))
}

func (v *filterView) mark(draw func()) {
	ui.Box().Style(s.Width(18), s.Height(18), centre, stays).Children(draw)
}

func (v *filterView) allRow(on func() bool) {
	ctl := v.ctl
	all := live.Of(func() bool { return len(ctl.search.ProjectFilterIDs) == 0 })
	btn := v.button(v.tx.SidebarAllProjects()).AccessSelected(all).OnClick(tapped(func() { ctl.h.ToggleProjectFilter("") }))
	v.choice(btn, all, v.surf.RowSelected, on)
	btn.Children(func() {
		v.mark(func() { kit.AgentFolderIcon.StandardView(v.tones.Secondary) })
		v.line(v.tx.SidebarAllProjects(), kit.FontBody, kit.WeightRegular, v.p.Text).Style(takes, s.When(all, s.FontWeight(kit.WeightMedium)))
		ui.Box().Style(s.Width(16), s.Height(16), centre, stays).Children(func() {
			live.Show(all, func() { kit.AgentCheckIcon.StandardView(v.p.Accent) })
		})
	})
}

func (v *filterView) folderRow(to filterFolder, on func() bool) {
	btn := v.button(to.label).OnClick(tapped(func() {
		v.ctl.search.ProjectFilterOpen = false
		v.ctl.h.OpenRemoteProjectPicker(to.server, "")
	}))
	btn.Style(s.TextColor(v.tones.Secondary))
	v.lit(btn, v.tones.Secondary, v.surf.RowHover)
	btn.Style(s.When(on, s.Background(v.surf.RowHover), s.TextColor(v.p.Text)))
	kit.ApplyTouchPressScale(btn, .98, v.still)
	btn.Children(func() {
		v.mark(func() { kit.AgentFolderPlusIcon.StandardView(v.p.Accent) })
		v.line(to.label, kit.FontBody, kit.WeightMedium, s.Color{}).Style(takes)
	})
}

// box is the box of a row that can be chosen beside others.
func (v *filterView) box(on func() bool) {
	p := v.p
	ui.Box().Style(
		s.Width(15), s.Height(15), s.Radius(4), stays, centre, s.Background(p.Text.Alpha(.03)), s.BorderWidth(1), s.BorderColor(v.tones.Tertiary.Alpha(.45)),
		s.When(on, s.Background(p.Accent), s.BorderWidth(.5), s.BorderColor(p.Accent)),
	).Children(func() {
		live.Show(on, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
	})
}

func (v *filterView) projectRow(proj agentproto.Project, on func() bool) {
	ctl, p, id := v.ctl, v.p, proj.ID
	virtual := id == agentproto.CreationVirtualProjectID
	server, _ := kit.SplitServerEntityID(id)
	name := kit.ProjectDisplayName(v.tx, proj)
	label := live.Read(func() string {
		if len(ctl.search.MachineFilterIDs) != 1 && ctl.h.HasRemoteHosts() && !virtual {
			return ctl.h.ServerLabel(server) + " · " + name
		}
		return name
	})
	tip := pathfmt.ShortenHome(proj.RootPath)
	if virtual {
		tip = v.tx.CreationSidebarTooltip()
	}
	chosen := live.Of(func() bool { return !virtual && ctl.search.ProjectFilterIDs[id] })
	pin := float32(20)
	if v.touch {
		pin = 36
	}
	row := ui.Row().Style(wide, s.Height(v.high), stays, s.MinWidth(0))
	over := kit.Over(row)
	pinShows := func() bool { return !virtual && (proj.PinnedAt != nil || v.touch || over()) }
	row.Children(func() {
		btn := v.button(label).Tooltip(tip).AccessSelected(chosen).OnClick(tapped(func() { ctl.h.ToggleProjectFilter(id) }))
		btn.Style(s.When(over, s.Background(v.surf.RowHover)))
		v.choice(btn, chosen, p.Accent.Mix(v.surf.PopoverBg, .88), on)
		btn.Children(func() {
			v.mark(func() {
				kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: v.t.Dark, P: p, Name: proj.Name, Size: 18, Radius: 4.5})
			})
			v.line(label, kit.FontBody, kit.WeightRegular, p.Text).Style(takes, s.When(chosen, s.FontWeight(kit.WeightMedium)))
			ui.Show(pinShows, func() { ui.Box().Style(s.Width(pin+2), s.Height(1), stays) })
			ui.Box().Style(s.Width(16), s.Height(16), centre, stays).Children(func() {
				if !virtual {
					v.box(chosen)
				}
			})
		})
		ui.Show(pinShows, func() { v.projectPin(proj, pin) })
	})
	c := ui.Current()
	ctl.h.AttachAdaptiveContextMenuLazy(p, row, "filter-proj-actions-"+id, name, func() []kit.ActionSheetItem {
		return ctl.projectMenu(v.tx, c, proj)
	})
}

func (v *filterView) projectPin(proj agentproto.Project, size float32) {
	pinned, label := proj.PinnedAt != nil, v.tx.AgentPinProject()
	rest := v.tones.Tertiary
	if pinned {
		label, rest = v.tx.AgentUnpinProject(), v.p.Accent
	}
	btn := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Position(s.Absolute), s.Right(34), s.Top((v.high-size)/2), s.Width(size), s.Height(size), s.Radius(6), centre).
		OnClick(func() {
			kit.PlayTouchHapticLight()
			v.ctl.h.ToggleProjectPin(proj.ID)
		})
	v.lit(btn, rest, v.p.Hover)
	kit.ApplyTouchPressScale(btn, .90, v.still)
	over, down := kit.Over(btn), kit.Down(btn)
	btn.Children(func() {
		ui.DynamicOn(func() bool { return over() || down() }, func(touched bool) {
			icon := kit.AgentPinIcon
			switch {
			case pinned && touched:
				icon = kit.AgentPinSlashIcon
			case pinned:
				icon = kit.AgentPinFillIcon
			}
			icon.StandardView(s.Color{})
		})
	})
}

// projectMenu is what can be done with a project of the filter.
func (ctl *Controller) projectMenu(tx locales.Messages, c *ui.Context, proj agentproto.Project) []kit.ActionSheetItem {
	items := []kit.ActionSheetItem{{Label: tx.AgentNewSession(), Icon: &kit.AgentSquarePenIcon, Run: func() {
		ctl.search.ProjectFilterOpen = false
		ctl.h.SetRememberedNewSessionProjectID(proj.ID)
		ctl.h.CreateSession(proj.ID, "")
	}}}
	if proj.ID == agentproto.CreationVirtualProjectID {
		return items
	}
	pin := kit.ActionSheetItem{Label: tx.AgentPinProject(), Icon: &kit.AgentPinIcon, Run: func() { ctl.h.ToggleProjectPin(proj.ID) }}
	if proj.PinnedAt != nil {
		pin.Label, pin.Icon = tx.AgentUnpinProject(), &kit.AgentPinSlashIcon
	}
	items = append(items, pin)
	if proj.RootPath != "" {
		if server, _ := kit.SplitServerEntityID(proj.ID); ctl.h.CanOpenInLocalHostShell(server) && ctl.h.RuntimeReady() {
			items = append(items, kit.ActionSheetItem{Label: tx.FilePreviewRevealInFinder(), Icon: &kit.FolderIcon, Run: func() {
				go mygo.Shell.ShowItemInFolder(proj.RootPath)
			}})
		}
		items = append(items, kit.ActionSheetItem{Label: tx.AgentCopyPath(), Icon: &kit.CopyIcon, Run: func() {
			c.WriteClipboard(proj.RootPath)
			ctl.h.QueueToast("success", tx.ServerCopied(), "")
		}})
	}
	if proj.IsCreation() {
		return items
	}
	return append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{
		Label: tx.AgentRemoveProject(), Icon: &kit.AgentTrashIcon, Destructive: true, Run: func() {
			if len(ctl.h.UserProjects()) <= 1 {
				ctl.search.ProjectFilterOpen = false
			}
			ctl.h.RemoveProject(proj.ID)
		},
	})
}
