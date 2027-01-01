package sidebar

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ProjectPickerProps describe a picker of projects.
type ProjectPickerProps struct {
	// KeyID names the picker among others, and SheetTitle says what it is on a
	// phone.
	KeyID, SheetTitle string
	Open              *ui.Signal[bool]
	// CurrentProjID is the project there is now.
	CurrentProjID func() string
	// Pick takes the ID of the project the user picked, kit.PickNewProject or
	// kit.PickRemoteProject.
	Pick func(value string)
	// Place is where it stands beside its anchor on a computer: below it when not
	// set.
	Place ui.Placement
	// OnRunElsewhere, when set, adds Run on Another Device… under the projects.
	// The picker closes before it runs.
	OnRunElsewhere func()
}

// agentProjectPickerHost is a computer with its projects.
type agentProjectPickerHost struct {
	id            string
	label         string
	connected     bool
	canOpenFolder bool
	projects      []agentproto.Project
}

// agentProjectPickerState is what a picker shows.
type agentProjectPickerState struct {
	open  bool
	query string
	// scopeServerID is the computer whose projects show, empty for the recent
	// ones of all.
	scopeServerID string
	highlightIdx  int // of the row that the keys are on, -1 for none
	pendingFocus  bool
	// used is when each project was last used, taken when the picker opens so
	// that no row moves under the pointer.
	used map[string]int64
	// kept are the projects pinned or unpinned since the picker opened. They
	// stay listed until it closes, so an unpinned one can be pinned again.
	kept map[string]bool

	hosts     []agentProjectPickerHost
	total     int // projects of all
	multiHost bool
	rows      []projectPickerRow

	// names is what railW and rightW are measured for: how wide the computers
	// and the projects are.
	names         []string
	railW, rightW float32
}

// showDevice lists the projects of one device, or with no device the recent
// ones, as the picker opens.
func (st *agentProjectPickerState) showDevice(serverID string) {
	st.scopeServerID = serverID
	st.search("")
}

func (st *agentProjectPickerState) search(query string) {
	st.query, st.highlightIdx = query, -1
	if strings.TrimSpace(query) != "" {
		st.highlightIdx = 0
	}
}

func (st *agentProjectPickerState) searching() bool { return strings.TrimSpace(st.query) != "" }

// host is the computer whose projects show.
func (st *agentProjectPickerState) host() (agentProjectPickerHost, bool) {
	if i := slices.IndexFunc(st.hosts, func(h agentProjectPickerHost) bool { return h.id == st.scopeServerID }); i >= 0 {
		return st.hosts[i], true
	}
	return agentProjectPickerHost{}, false
}

func (ctl *Controller) collectProjectPickerHosts(tx locales.Messages) ([]agentProjectPickerHost, int) {
	remotes := ctl.h.RemoteHosts()
	var hosts []agentProjectPickerHost
	of := func(sid string) *agentProjectPickerHost {
		if i := slices.IndexFunc(hosts, func(h agentProjectPickerHost) bool { return h.id == sid }); i >= 0 {
			return &hosts[i]
		}
		h := agentProjectPickerHost{id: sid}
		if sid == kit.LocalServerID {
			h.canOpenFolder = ctl.h.IsDesktopPlatform()
			h.connected = h.canOpenFolder || ctl.h.LocalServerConnected()
		} else if i := slices.IndexFunc(remotes, func(r RemoteHostInfo) bool { return r.ID == sid }); i >= 0 {
			h.label = kit.FirstDisplayHostLabel(remotes[i].Label)
			h.connected, h.canOpenFolder = remotes[i].Connected, remotes[i].Connected
		}
		if h.label == "" {
			h.label = ctl.deviceName(tx, sid)
		}
		hosts = append(hosts, h)
		return &hosts[len(hosts)-1]
	}
	of(kit.LocalServerID)
	for _, rec := range remotes {
		if !rec.Disabled {
			of(rec.ID)
		}
	}
	total := 0
	for _, proj := range ctl.h.FilteredProjects("") {
		sid := kit.LocalServerID
		if proj.ID != agentproto.CreationVirtualProjectID {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
		h := of(sid)
		h.projects = append(h.projects, proj)
		total++
	}
	return slices.DeleteFunc(hosts, func(h agentProjectPickerHost) bool { return len(h.projects) == 0 && !h.connected }), total
}

// projectPickerFooterAction is what opens a folder on the device in view: its
// label and the value it picks. Without one, offline names the device that is
// not there.
func projectPickerFooterAction(tx locales.Messages, hosts []agentProjectPickerHost, scopeSID string, isDesktop bool) (label, value, offline string) {
	open := func(h agentProjectPickerHost) (string, string, string) {
		return tx.RemoteOpenFolderOnHost(h.label), kit.PickRemoteProject + h.id, ""
	}
	local := scopeSID == "" || scopeSID == kit.LocalServerID
	if local && isDesktop {
		return tx.ChatOpenFolder(), kit.PickNewProject, ""
	}
	for _, h := range hosts {
		switch {
		case !local && h.id != scopeSID:
		case h.canOpenFolder:
			return open(h)
		case !local:
			return "", "", h.label
		}
	}
	return "", "", ""
}

// projectPicker draws a picker while it is open.
type projectPicker struct {
	*pen
	ProjectPickerProps
	tones kit.AgentTones
	st    *agentProjectPickerState
	sheet bool // from the bottom of a phone
}

// follow keeps what a picker shows in step with the projects.
func (v *projectPicker) follow() {
	ctl, st := v.ctl, v.st
	hosts, total := ctl.collectProjectPickerHosts(v.tx)
	if st.used == nil || st.total != total {
		st.used = projectPickerUse(ctl.h.ProjectUsedAt(), ctl.h.IndexSessions(), ctl.h.IndexArchivedSessions())
	}
	st.hosts, st.total, st.multiHost = hosts, total, ctl.h.HasRemoteHosts() && len(hosts) > 1
	if _, there := st.host(); !there || !st.multiHost {
		st.scopeServerID = ""
	}
	st.rows = projectPickerRows(v.tx, hosts, st, st.multiHost, v.CurrentProjID(), st.query)
	st.highlightIdx = min(st.highlightIdx, len(st.rows)-1)
	if !v.sheet {
		v.measure()
	}
}

// measure tells how wide the names in a picker are.
func (v *projectPicker) measure() {
	st, tx := v.st, v.tx
	var names []string
	for _, h := range st.hosts {
		names = append(names, h.label, strconv.Itoa(len(h.projects)))
		for _, proj := range h.projects {
			names = append(names, kit.ProjectDisplayName(tx, proj))
		}
	}
	if st.names != nil && slices.Equal(names, st.names) {
		return
	}
	st.names = names
	wide := func(text string, size float32, weight int) float32 {
		return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(s.Weight(weight))), 0).Width
	}
	rail, right := max(136, wide(tx.ProjectPickerRecent(), kit.FontLabel, kit.WeightStrong)+76), float32(248)
	for _, h := range st.hosts {
		rail = max(rail, wide(h.label, kit.FontLabel, kit.WeightStrong)+76)
		device := float32(0)
		if st.multiHost {
			device = min(wide(h.label, kit.FontCaption, kit.WeightRegular), projectPickerDeviceMaxW) + 8
		}
		for _, proj := range h.projects {
			right = max(right, wide(kit.ProjectDisplayName(tx, proj), kit.FontBody, kit.WeightStrong)+device+88)
		}
		// Every device's footer counts, so the picker keeps its width when
		// one is picked.
		if label, _, _ := projectPickerFooterAction(tx, st.hosts, h.id, v.ctl.h.IsDesktopPlatform()); label != "" {
			right = max(right, wide(label, kit.FontBody, kit.WeightMedium)+68)
		}
	}
	st.railW, st.rightW = min(rail, 174), min(right, 332)
}

// splitHigh is how high the picker with two columns is: enough for the recent
// projects and for every device, and the same whichever device is picked, so
// that nothing moves while the user looks around.
func (v *projectPicker) splitHigh() float32 {
	st := v.st
	n := len(recentProjectPickerRows(st.hosts, st.used, st.kept, v.CurrentProjID()))
	for _, h := range st.hosts {
		n = max(n, len(h.projects))
	}
	n = min(max(n, 3), projectPickerRecentLimit)
	high := kit.WorkspaceControlSize(30)
	list := 38 + 34 + float32(n)*(high+2) + 12 + high
	if v.OnRunElsewhere != nil {
		list += high + 1
	}
	return min(max(list, 74+float32(len(st.hosts))*30), 420)
}

// RenderProjectPickerPopover opens a picker of projects beside anchor, or as a
// sheet on a phone.
func (ctl *Controller) RenderProjectPickerPopover(p kit.Palette, anchor ui.Element, props ProjectPickerProps) {
	c, d, st := ui.Current(), ctl.pen(p), live.Keep("project-picker-"+props.KeyID, func() agentProjectPickerState { return agentProjectPickerState{highlightIdx: -1} })
	ui.Watch(props.Open.Get, func(on, _ bool) {
		if on != st.open {
			*st = agentProjectPickerState{open: on, highlightIdx: -1, pendingFocus: on}
			live.Changed()
		}
	})
	if props.Place == (ui.Placement{}) {
		props.Place = ui.Placement{Side: ui.SideBottom, Align: s.Start}
	}
	props.Place.Offset, props.Place.EdgeMargin = 6, 10
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: props.KeyID, Open: props.Open, Title: props.SheetTitle, SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder, Place: props.Place,
	}, func(panel ui.Element, sheet bool) {
		v := &projectPicker{pen: d, ProjectPickerProps: props, tones: kit.AgentChatTones(ctl.h.Material(), d.t, p), st: st, sheet: sheet}
		live.Sync(v.follow)
		if sheet {
			v.drawSheet()
			return
		}
		room := c.Size().Get
		split := live.Of(func() bool { return st.multiHost && room().Width >= 460 })
		shadow := s.BoxShadow{Y: 10, Blur: 28, Spread: -2, Color: s.RGBA(15, 15, 22, .14)}
		if d.t.Dark {
			shadow = s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, .44)}
		}
		panel.Label(d.tx.PaletteSectionProjects()).Style(
			s.Overflow(s.Clip), s.Background(d.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(d.surf.PopoverBorder), s.Shadow(shadow),
			live.Style(func() s.Attr {
				size := room()
				if split() {
					return s.Of(s.Radius(12), s.Width(min(st.railW+st.rightW, max(380, min(496, size.Width-24)))),
						s.Height(min(v.splitHigh(), max(236, size.Height*.54))))
				}
				return s.Of(s.Radius(10), s.Width(min(max(236, st.rightW), max(232, min(328, size.Width-24)))), s.MaxHeight(min(360, max(220, size.Height*.54))))
			}),
		)
		live.From(split, func(split bool) {
			if split {
				ui.Row().Style(wide, s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
					v.rail()
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
						v.searchBar()
						v.list()
						v.footer()
					})
				})
				return
			}
			live.Show(v.searchable, v.searchBar)
			live.Show(func() bool { return st.multiHost }, func() {
				ui.Box().Style(wide, stays, s.Padding(5, 8, 2)).Children(v.pills)
			})
			v.list()
			v.footer()
		})
	})
}

func (v *projectPicker) searchable() bool { return v.st.total > 6 || v.st.multiHost }

func (v *projectPicker) drawSheet() {
	ui.Column().Style(wide, stays, s.Gap(8), s.PaddingBottom(4)).Children(func() {
		live.Show(func() bool { return v.st.multiHost }, v.pills)
		live.Show(v.searchable, v.searchBar)
	})
	v.list()
	v.footer()
}

// pick closes the picker and tells what the user picked.
func (v *projectPicker) pick(value string) {
	kit.PlayTouchHapticSelection()
	v.Open.Set(false)
	v.Pick(value)
}

// device is one of the choices beside or above the projects: a computer, or the
// recent projects of all.
type device struct {
	id, label  string
	count      int
	off, holds bool // offline, and with the project there is now
}

func (v *projectPicker) device(h agentProjectPickerHost) device {
	current, holder := v.CurrentProjID(), ""
	switch current {
	case "":
	case agentproto.CreationVirtualProjectID:
		holder = kit.LocalServerID
	default:
		holder, _ = kit.SplitServerEntityID(current)
	}
	return device{id: h.id, label: h.label, count: len(h.projects), off: !h.connected, holds: holder == h.id}
}

// devices draws one after the other.
func (v *projectPicker) devices(draw func(device)) {
	live.Each(func() []agentProjectPickerHost { return v.st.hosts }, func(h agentProjectPickerHost) string { return h.id }, func(_ string, now func() agentProjectPickerHost) {
		live.From(func() device { return v.device(now()) }, draw)
	})
}

// shows reports whether the projects of a computer show, or the recent ones.
func (v *projectPicker) shows(id string) func() bool {
	return live.Of(func() bool { return v.st.scopeServerID == id && !v.st.searching() })
}

// rail has the computers in a column beside the projects.
func (v *projectPicker) rail() {
	line := func(d device, icon kit.IconRef, more func()) {
		on := v.shows(d.id)
		btn := ui.ButtonBase().Label(d.label).AccessSelected(on).Style(
			wide, s.Height(28), stays, s.Padding(0, 8), s.Radius(7), s.Gap(6), s.Justify(s.Start), s.TextColor(v.tones.Secondary),
			kit.Hovered(s.Background(v.surf.RowHover)), s.Pressed(s.Background(v.p.Pressed)), kit.Holds(on, s.Background(v.surf.SegmentActiveBg), s.TextColor(v.p.Text)),
			s.Opacity(1-.45*kit.BoolToFloat(d.off)),
		).OnClick(tapped(func() {
			v.st.showDevice(d.id)
			v.st.pendingFocus = true
		}))
		btn.Children(func() {
			icon.StandardView(func() s.Color {
				if on() {
					return v.p.Accent
				}
				return v.tones.Secondary
			}).Style(stays)
			v.line(d.label, kit.FontLabel, kit.WeightRegular, s.Color{}).Style(takes, s.When(on, s.FontWeight(kit.WeightStrong)))
			more()
		})
	}
	ui.Column().Style(
		s.Width(live.Of(func() float32 { return v.st.railW })), stays, s.MinHeight(0), s.Padding(7, 6), s.Gap(3),
		s.Background(v.p.SurfaceSubtle.Alpha(.48)), s.BorderWidth(0, 1, 0, 0), s.BorderColor(v.surf.PopoverBorder),
	).Children(func() {
		line(device{label: v.tx.ProjectPickerRecent()}, kit.ClockIcon, func() {})
		v.rule()
		ui.Row().Style(wide, s.Padding(3, 8, 1), stays).Children(func() {
			v.pen.line(v.tx.SidebarDevices(), kit.FontCaption, kit.WeightStrong, v.tones.Tertiary)
		})
		ui.ScrollView().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(wide, s.Gap(2)).Children(func() {
				v.devices(func(d device) {
					line(d, kit.SidebarMachineIcon, func() {
						if d.holds {
							kit.RenderStatusDot(6, v.p.Accent)
						}
						v.pen.line(strconv.Itoa(d.count), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Style(digits, stays)
					})
				})
			})
		})
	})
}

// pills has the computers in a row above the projects.
func (v *projectPicker) pills() {
	high, size := float32(26), kit.FontLabel
	if v.sheet {
		high, size = 34, kit.FontBody
	}
	pill := func(d device, counted bool) {
		on := v.shows(d.id)
		btn := ui.ButtonBase().Label(d.label).AccessSelected(on).Style(
			s.Height(high), s.Padding(0, 10), s.Radius(high/2), s.Gap(5), stays, s.Background(v.surf.SegmentTrackBg), s.TextColor(v.tones.Secondary),
			s.Pressed(s.Background(v.p.Pressed), s.TextColor(v.p.Text)),
			kit.Holds(on, s.Background(v.surf.SegmentActiveBg), s.BorderWidth(1), s.BorderColor(v.p.Accent.Alpha(.35)), s.TextColor(v.p.Text)),
			s.Opacity(1-.45*kit.BoolToFloat(d.off)),
		).OnClick(tapped(func() { v.st.showDevice(d.id) }))
		kit.ApplyTouchPressScale(btn, .96, v.still)
		btn.Children(func() {
			if d.holds {
				live.Show(func() bool { return !on() }, func() { kit.RenderStatusDot(6, v.p.Accent) })
			}
			v.line(d.label, size, kit.WeightRegular, s.Color{}).Style(s.When(on, s.FontWeight(kit.WeightStrong)))
			if counted {
				v.line(strconv.Itoa(d.count), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Style(digits)
			}
		})
	}
	ui.ScrollView().Style(wide, s.Overflow(s.ScrollX)).ScrollbarAxes(false, false).Children(func() {
		ui.Row().Style(s.Gap(6), s.Padding(1, 2)).Children(func() {
			pill(device{label: v.tx.ProjectPickerRecent()}, false)
			v.devices(func(d device) { pill(d, true) })
		})
	})
}

func (v *projectPicker) searchBar() {
	st, p := v.st, v.p
	row, high, size, clear := ui.Row(), float32(28), kit.FontBody, float32(18)
	if v.sheet {
		high, size, clear = 38, kit.FontReading, 28
		row.Style(s.Padding(0, 10), s.Radius(10), s.Background(v.surf.SegmentTrackBg), s.BorderWidth(1), s.BorderColor(v.surf.PopoverBorder.Alpha(.65)))
	} else {
		row.Style(s.Padding(0, 6), s.Margin(7, 8, 3), s.BorderWidth(0, 0, 1, 0), s.BorderColor(v.surf.PopoverBorder))
	}
	row.Style(s.Height(high), s.Gap(6), stays).Children(func() {
		kit.AgentSearchIcon.StandardView(v.tones.Tertiary).Style(stays)
		hint := live.Of(func() string {
			if st.multiHost {
				return v.tx.ProjectPickerSearchAllDevices()
			}
			return v.tx.SidebarProjectSearchPlaceholder()
		})
		query := live.Field(func() *string { return &st.query })
		in := ui.TextInputBase(query).Placeholder(hint).OnChange(func() { st.search(query.Peek()) }).OnTextKey(v.searchKey)
		in.Label(hint).Style(s.Grow(1), s.MinWidth(0), s.Height(high-4), s.FontSize(size), s.TextColor(p.Text), s.PlaceholderColor(v.tones.Tertiary))
		lit := p.Accent
		if v.sheet {
			lit = p.Accent.Alpha(.75)
		}
		row.Style(s.When(in.Focused, s.BorderColor(lit)))
		live.Sync(func() {
			if st.pendingFocus {
				st.pendingFocus = false
				if !v.sheet {
					in.Focus()
				}
			}
		})
		live.Show(func() bool { return st.query != "" }, func() {
			btn := ui.ButtonBase().KeepFocus().Label(v.tx.SidebarSearchClear()).Tooltip(v.tx.SidebarSearchClear()).Style(
				s.Width(clear), s.Height(clear), s.Radius(clear/2), centre, stays, kit.Hovered(s.Background(v.surf.RowHover)), s.Pressed(s.Background(p.Pressed)),
			).OnClick(func() {
				kit.PlayTouchHapticLight()
				st.search("")
				if !v.sheet {
					in.Focus()
				}
			})
			btn.Children(func() { kit.CloseIcon.StandardView(v.tones.Tertiary) })
		})
	})
}

// searchKey has the arrows go through the projects, and Return pick one.
func (v *projectPicker) searchKey(k ui.TextKey) bool {
	st := v.st
	n := len(st.rows)
	switch {
	case k.Key == ui.KeyEscape && v.sheet && st.query != "":
		st.search("")
	case k.Key == ui.KeyEscape:
		v.Open.Set(false)
	case n == 0:
		return false
	case k.Key == ui.KeyDown:
		st.highlightIdx = (st.highlightIdx + 1) % n
	case k.Key == ui.KeyUp:
		if st.highlightIdx <= 0 {
			st.highlightIdx = n
		}
		st.highlightIdx--
	case k.Key == ui.KeyEnter && st.highlightIdx >= 0:
		if r := st.rows[st.highlightIdx]; !r.offline() {
			v.pick(r.proj.ID)
		}
	default:
		return false
	}
	return true
}
