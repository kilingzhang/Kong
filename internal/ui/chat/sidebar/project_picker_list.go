package sidebar

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// projectPickerDeviceMaxW is the most room a device's name gets in a row, and
	// projectPickerPinW the room at the end of a row for its pin.
	projectPickerDeviceMaxW = float32(120)
	projectPickerPinW       = float32(14)
)

// list has the projects of the device in view, or those a search found.
func (v *projectPicker) list() {
	st := v.st
	if !v.sheet { // where the pills above it say what it shows
		live.Show(func() bool { return st.multiHost }, v.listHead)
	}
	high, gap := kit.WorkspaceControlSize(30), float32(2)
	if v.sheet {
		high, gap = 44, 3
	}
	// The list of another device begins at its top.
	live.From(func() string { return st.scopeServerID }, func(scope string) {
		live.Show(func() bool { return len(st.rows) == 0 }, func() {
			none := ui.Row().Style(wide, s.Grow(1), s.Align(s.Start), s.Padding(16, 8))
			if !v.sheet {
				none.Style(s.Padding(19, 14))
			}
			none.Children(func() {
				v.line(live.Of(func() string {
					if h, ok := st.host(); ok && !st.searching() {
						return v.tx.ProjectPickerEmptyHost(h.label)
					}
					return v.tx.SidebarNoMatchingProjects()
				}), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
			})
		}, func() {
			list := live.Rows(func() []projectPickerRow { return st.rows }, func(r projectPickerRow) string { return r.proj.ID },
				func(id string, now func() projectPickerRow, _ ui.ListRow) { v.row(id, high, now) }).
				RowHeight(high + gap).RowStyle(s.PaddingBottom(gap)).Role(ui.RoleListBox)
			if v.sheet {
				list.Style(s.Padding(2, 0, 10-gap))
			} else {
				list.Style(s.Padding(5, 0, 5-gap, 6), s.PaddingRight(live.Of(func() float32 {
					if n := len(st.rows); n <= 5 || n == 6 && !st.multiHost {
						return 6
					}
					return 12
				})))
			}
			ui.Watch(live.Of(func() int { return st.highlightIdx }), func(at, was int) {
				if at >= 0 && at != was {
					list.ScrollTo(at, 0)
				}
			})
			list.Style(wide, s.Grow(1), s.MinHeight(0)).Key(scope).FocusRing(false).TabStop(false)
		})
	})
}

// row is a project. One on an offline device shows, dimmed, and cannot be picked.
func (v *projectPicker) row(id string, high float32, now func() projectPickerRow) {
	type facts struct {
		name, label, tip, device string
		off, pinned, current     bool
	}
	live.From(func() facts {
		r, st := now(), v.st
		f := facts{
			name: r.proj.Name, label: kit.ProjectDisplayName(v.tx, r.proj), tip: pathfmt.ShortenHome(r.proj.RootPath),
			off: r.offline(), pinned: r.proj.PinnedAt != nil, current: id == v.CurrentProjID(),
		}
		if id == agentproto.CreationVirtualProjectID {
			f.tip = v.tx.CreationSidebarTooltip()
		}
		// One device's list needs no device names.
		if st.multiHost && (st.scopeServerID == "" || st.searching()) {
			if f.device = r.host.label; f.off {
				f.device += " · " + v.tx.DevicesStatusOffline()
			}
		}
		return f
	}, func(f facts) {
		badge, badgeRadius, size, deviceSize, radius, pad, role := float32(18), float32(4.5), kit.FontBody, kit.FontCaption, float32(7), float32(8), ui.RoleOption
		if v.sheet {
			badge, badgeRadius, size, deviceSize, radius, pad, role = 22, 6, kit.FontReading, kit.FontLabel, 10, 12, ui.RoleButton
		}
		weight := kit.WeightRegular
		if f.current {
			weight = kit.WeightStrong
		}
		line := ui.Row().Style(wide, s.Height(high), s.MinWidth(0))
		over, pins := kit.Over(line), !f.off && id != agentproto.CreationVirtualProjectID
		if pins {
			v.ctl.h.AttachAdaptiveContextMenuLazy(v.p, line, "project-"+v.KeyID+"-"+id, f.label, func() []kit.ActionSheetItem {
				return []kit.ActionSheetItem{v.pinAction(id, f.pinned)}
			})
		}
		offers := func() bool { return pins && !v.sheet && over() }
		marked := live.Of(func() bool {
			at := v.st.highlightIdx
			return at >= 0 && at < len(v.st.rows) && v.st.rows[at].proj.ID == id
		})
		line.Children(func() {
			btn := ui.ButtonBase().Role(role).Label(f.label).Tooltip(f.tip).AccessSelected(f.current).Disabled(f.off).Style(
				s.Height(s.Fill), takes, s.Radius(radius), s.Padding(0, pad), s.Gap(8), s.Justify(s.Start), s.Disabled(s.Opacity(.25)),
			).OnClick(func() { v.pick(id) })
			down := kit.Down(btn)
			btn.Style(s.Background(func() s.Color {
				switch {
				case down():
					return v.p.Pressed
				case f.current:
					return v.surf.RowSelected
				case !f.off && (over() || marked()):
					return v.surf.RowHover
				}
				return s.Transparent
			}))
			if f.current && v.sheet {
				btn.Style(s.BorderWidth(.5), s.BorderColor(v.p.Accent.Alpha(.28)))
			}
			kit.ApplyTouchPressScale(btn, .985, v.still)
			btn.Children(func() {
				kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: v.t.Dark, P: v.p, Name: f.name, Size: badge, Radius: badgeRadius})
				v.pen.line(f.label, size, weight, v.p.Text).Style(takes)
				if f.device != "" {
					v.pen.line(f.device, deviceSize, kit.WeightRegular, v.tones.Tertiary).Style(s.MaxWidth(projectPickerDeviceMaxW), stays)
				}
				// The pin keeps its room in every row, so device names line up.
				// The pin button lies over it while the pointer is on the row.
				ui.Row().Style(s.Width(projectPickerPinW), stays, centre).Children(func() {
					if f.pinned {
						ui.Show(func() bool { return !offers() }, func() { kit.AgentPinFillIcon.StandardView(v.tones.Tertiary) })
					}
				})
			})
			ui.Show(offers, func() { v.pinButton(id, f.pinned, high, pad) })
		})
	})
}

// pinAction pins a project, or unpins a pinned one, which stays listed until the
// picker closes.
func (v *projectPicker) pinAction(id string, pinned bool) kit.ActionSheetItem {
	label, icon := v.tx.AgentPinProject(), kit.AgentPinIcon
	if pinned {
		label, icon = v.tx.AgentUnpinProject(), kit.AgentPinSlashIcon
	}
	return kit.ActionSheetItem{Label: label, Icon: &icon, Run: func() {
		if v.st.kept == nil {
			v.st.kept = make(map[string]bool)
		}
		v.st.kept[id] = true
		v.ctl.h.ToggleProjectPin(id)
	}}
}

// pinButton is at the end of the row under the pointer, centered where a pinned
// row has its pin.
func (v *projectPicker) pinButton(id string, pinned bool, high, pad float32) {
	const size = float32(22)
	action := v.pinAction(id, pinned)
	btn := ui.ButtonBase().KeepFocus().Label(action.Label).Tooltip(action.Label).Style(
		s.Position(s.Absolute), s.Right(pad+projectPickerPinW/2-size/2), s.Top((high-size)/2), s.Width(size), s.Height(size), s.Radius(6), centre,
	).OnClick(func() {
		kit.PlayTouchHapticLight()
		action.Run()
	})
	v.lit(btn, v.tones.Tertiary, v.p.Hover)
	btn.Children(func() { action.Icon.StandardView(s.Color{}) })
}

// listHead names what the list shows: the recent projects, one device's, or a
// search on all devices. A single device has only one list, which needs no name.
func (v *projectPicker) listHead() {
	st := v.st
	live.From(func() [2]string {
		h, ok := st.host()
		switch {
		case st.searching():
			return [2]string{v.tx.SidebarAllDevices()}
		case ok:
			return [2]string{h.label, v.offlineStatus(h)}
		}
		return [2]string{v.tx.ProjectPickerRecent()}
	}, func(says [2]string) {
		ui.Row().Style(wide, stays, s.Padding(8, 14, 2), s.Gap(6)).Children(func() {
			v.line(says[0], kit.FontCaption, kit.WeightStrong, v.tones.Tertiary).Style(s.Shrink(1))
			if says[1] != "" {
				v.line(says[1], kit.FontCaption, kit.WeightRegular, v.tones.Tertiary.Alpha(.8)).Style(s.Shrink(2))
			}
		})
	})
}

// offlineStatus is what a device's list says when the device is offline:
// "Offline · 2 h ago"; empty while it is online.
func (v *projectPicker) offlineStatus(host agentProjectPickerHost) string {
	if host.connected {
		return ""
	}
	if sum, ok := v.ctl.h.DeviceSummary(v.tx, v.p, host.id); ok && !sum.Online {
		return sum.Status
	}
	return v.tx.DevicesStatusOffline()
}

// footer is the picker's last rows: Open a Folder… on the device in view, and
// Run on Another Device… for a new chat.
func (v *projectPicker) footer() {
	type opens struct{ label, value, offline string }
	live.From(func() opens {
		label, value, offline := projectPickerFooterAction(v.tx, v.st.hosts, v.st.scopeServerID, v.ctl.h.IsDesktopPlatform())
		return opens{label, value, offline}
	}, func(o opens) {
		if o == (opens{}) && v.OnRunElsewhere == nil {
			return
		}
		rule, col := ui.Box().Style(wide, stays, s.Height(1), s.Background(v.surf.PopoverBorder)), ui.Column().Style(wide, stays)
		if v.sheet {
			rule.Style(s.Height(.5), s.Margin(4, 0, 6))
			col.Style(s.Gap(8))
		} else {
			col.Style(s.Padding(5, 6), s.Gap(1))
		}
		col.Children(func() {
			switch {
			case o.value != "":
				v.footerRow(o.label, kit.AgentFolderPlusIcon, func() { v.pick(o.value) })
			case o.offline != "":
				line := v.line(v.tx.RemoteHostNotConnected(o.offline), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
				if v.sheet {
					line.Style(s.FontSize(kit.FontBody), s.Margin(8, 12))
				} else {
					line.Style(s.LineHeight(kit.WorkspaceControlSize(30)/kit.FontLabel), s.Margin(0, 8))
				}
			}
			if v.OnRunElsewhere != nil {
				v.footerRow(v.tx.RunElsewhereMenu(), kit.SidebarMachineIcon, func() {
					kit.PlayTouchHapticSelection()
					v.Open.Set(false)
					v.OnRunElsewhere()
				})
			}
		})
	})
}

func (v *projectPicker) footerRow(label string, icon kit.IconRef, press func()) {
	size, scale := kit.FontBody, float32(.985)
	btn := ui.ButtonBase().Label(label).Style(wide, stays, s.Justify(s.Start)).OnClick(press)
	if v.sheet {
		size, scale = kit.FontReading, .98
		btn.Style(s.Height(46), s.Padding(0, 12), s.Radius(10), s.Gap(10), s.MarginBottom(4), s.Background(v.p.SurfaceSubtle), s.TextColor(v.p.Text), s.Pressed(s.Background(v.p.Pressed)))
	} else {
		btn.Style(s.Height(kit.WorkspaceControlSize(30)), s.Padding(0, 8), s.Radius(7), s.Gap(8))
		v.lit(btn, v.tones.Secondary, v.surf.RowHover)
	}
	kit.ApplyTouchPressScale(btn, scale, v.still)
	btn.Children(func() {
		icon.StandardView(v.p.Accent).Style(stays)
		v.line(label, size, kit.WeightMedium, s.Color{}).Style(takes)
	})
}
