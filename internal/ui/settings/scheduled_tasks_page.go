package settings

import (
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The scheduled tasks are a side of the app with a page of their own. A phone,
// which has no column of sides, keeps them as a page of Settings.

// ScheduledTasksPageArgs describe the page. HeaderH is the height of the strip at
// its top, 0 where the window has a bar of its own for the title, and the
// window's buttons take Left and Right of it. Lead opens the drawer of a narrow
// window, and Tail brings back the Right Panel, each if the page has it.
type ScheduledTasksPageArgs struct {
	HeaderH, Left, Right func() float32
	Lead, Tail           func()
	// Drag lets the strip move the window.
	Drag bool
	// W is the width of the page.
	W func() float32
}

func (s *Controller) schedulesInSettings() bool {
	return s.host.Viewport().PhoneLayout && !s.host.ScheduledTasksPageShows()
}

// scheduledTasksShown are the computers whose scheduled tasks show: on the page
// all that are connected or the one picked, in Settings the one it is about.
func (s *Controller) scheduledTasksShown() []string {
	if s.schedulesInSettings() {
		return []string{kit.NormalizeServerID(s.EffectiveSettingsTarget())}
	}
	if s.SchedTasks.Computer != "" {
		return []string{s.SchedTasks.Computer}
	}
	if all := s.host.ScheduledTasksServerIDs(); len(all) > 0 {
		return all
	}
	return []string{kit.LocalServerID}
}

// PickScheduledTasksComputer has the page show the tasks of one computer, or of
// all for "".
func (s *Controller) PickScheduledTasksComputer(serverID string) {
	if serverID != "" {
		serverID = kit.NormalizeServerID(serverID)
		s.host.EnsureScheduledTaskModelCatalogsAsync(serverID)
	}
	s.SchedTasks.Computer = serverID
}

// EnterScheduledTasksPage reads the lists again as the user turns to the page.
// A task they had asked for before and left is not opened any more.
func (s *Controller) EnterScheduledTasksPage() {
	s.SchedTasks.EditorUI.WaitingFor, s.SchedTasks.rowErr = "", nil
	s.rereadScheduledTasks()
}

func (s *Controller) rereadScheduledTasks() {
	for _, sid := range s.scheduledTasksShown() {
		s.host.RefreshScheduledTasksAsync(sid)
	}
}

// newScheduledTask opens the editor for a task on the computer that shows, and
// on this one while all do.
func (s *Controller) newScheduledTask() {
	shown := s.scheduledTasksShown()
	if slices.Contains(shown, kit.LocalServerID) {
		s.OpenNewScheduledTaskEditor(kit.LocalServerID)
		return
	}
	s.OpenNewScheduledTaskEditor(shown[0])
}

// RenderScheduledTasksPage draws the page in the main window.
func (s *Controller) RenderScheduledTasksPage(p kit.Palette, a ScheduledTasksPageArgs) {
	for _, size := range []*func() float32{&a.HeaderH, &a.Left, &a.Right, &a.W} {
		live.Else(size, 0)
	}
	d := s.listPen(p)
	ui.Column().Key("schedules-page").Style(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0)).Label(d.tx.CatScheduledTasks()).Children(func() {
		live.Show(func() bool { return a.HeaderH() > 0 }, func() { s.scheduledTasksHeader(p, d.tx, a) })
		d.toolbar().Style(style.Padding(0, d.inset+4, 0, d.inset-4))
		d.line(.08)
		live.Show(func() bool { return d.list().empty }, d.emptyPage, func() {
			live.From(func() scheduleColumns { return scheduleColumnsFor(a.W()) }, func(columns scheduleColumns) {
				d := *d
				d.scheduleColumns = columns
				d.table()
			})
		})
	})
	s.scheduledTasksOverlays(p)
}

// table is the page with its tasks.
func (d *schedulePen) table() {
	d.columnNames()
	ui.ScrollView().Key("schedules-scroll").TrackScroll(&d.s.SchedTasks.pageScroll).Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.PaddingBottom(40)).Children(func() {
			d.notes()
			for g := range scheduleGroups {
				live.Show(func() bool { return len(d.list().groups[g]) > 0 }, func() {
					d.band(g)
					d.rows(g, func() {
						ui.Box().Style(style.Height(.5), style.NoShrink(true), style.MarginLeft(d.inset+scheduleMark+scheduleGap), style.Background(d.p.Text.Alpha(.07)))
					})
				})
			}
			live.From(d.away, func(away string) {
				if away != "" {
					d.note(scheduleNote{key: "away", text: away})
				}
			})
		})
	})
}

// emptyPage is the page before the first task.
func (d *schedulePen) emptyPage() {
	ui.Column().Key("schedules-empty").Style(style.Width(style.Fill), style.Grow(1), style.Padding(0, 24, 80, 24), style.Align(style.Center), style.Justify(style.Center), style.Gap(12)).Children(func() {
		kit.RenderEmptyMark(d.p)
		d.emptyText(kit.FontTitle, kit.FontBody)
		d.newButton("sched-tasks-empty-new", 30, kit.FontBody).Style(style.MarginTop(4))
		kit.SomeText(live.Of(d.away), style.FontSize(kit.FontLabel), style.TextColor(d.tertiary), style.TextAlign(style.Center), style.MaxWidth(400))
	})
}

func (d *schedulePen) emptyText(title, hint float32) {
	ui.Text(d.tx.SchedTaskEmptyTitle()).Style(style.FontSize(title), style.FontWeight(kit.WeightStrong), style.TextColor(d.p.Text))
	ui.Text(d.tx.SchedTaskEmptyHint()).Style(style.FontSize(hint), style.TextColor(d.secondary), style.TextAlign(style.Center), style.MaxWidth(400), style.LineHeight(1.6))
}

// scheduledTasksSettings lists the tasks of one computer in Settings.
func (s *page) scheduledTasksSettings(p kit.Palette, card style.Color) {
	d := s.listPen(p)
	live.Show(func() bool { return d.list().empty }, func() {
		kit.SettingsCard(card, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(22, 8), style.Gap(8), style.Align(style.Center)).Children(func() {
				kit.RenderEmptyMark(p)
				d.emptyText(kit.FontReading, kit.FontLabel)
				d.newButton("sched-tasks-empty-new", 30, kit.FontBody).Style(style.MarginTop(6))
			})
		})
	}, func() {
		d.toolbar().Style(style.MarginBottom(10))
		d.notes()
		for g := range scheduleGroups {
			live.Show(func() bool { return len(d.list().groups[g]) > 0 }, func() {
				first := func() bool {
					groups := d.list().groups
					return !slices.ContainsFunc(groups[:g], func(tasks []listedTask) bool { return len(tasks) > 0 })
				}
				live.From(first, func(first bool) { kit.SettingsHeading(p, d.groupName(g), first) })
				kit.SettingsBleedCard(card, func() {
					d.rows(g, func() { kit.SettingsRule(p) })
				})
			})
		}
	})
}

// scheduledTasksHeader is the strip with the page's name.
func (s *Controller) scheduledTasksHeader(p kit.Palette, tx locales.Messages, a ScheduledTasksPageArgs) {
	header := ui.Row().Key("schedules-header").Style(style.Width(style.Fill), style.Height(a.HeaderH), style.PaddingRight(func() float32 { return a.Right() + 10 }), style.PaddingLeft(func() float32 { return a.Left() + 14 }), style.Gap(7), style.NoShrink(true))
	if a.Drag {
		header.DragWindow()
	}
	header.Children(func() {
		if a.Lead != nil {
			a.Lead()
		}
		kit.TdAutomateIcon.StandardView(p.Muted).Style(style.NoShrink(true))
		ui.Text(tx.CatScheduledTasks()).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
		ui.Spacer()
		if a.Tail != nil {
			a.Tail()
		}
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(p.Text.Alpha(.08)))
}

// computerFilter picks the computer whose tasks the page shows. Settings on a
// phone has the computer in its path.
func (d *schedulePen) computerFilter() {
	s := d.s
	options := func() []kit.SelectOption {
		at := s.SchedTasks.Computer
		all, known := []kit.SelectOption{{Label: d.tx.SchedTaskAllComputers()}}, at == ""
		for _, sid := range s.host.ScheduledTasksServerIDs() {
			all = append(all, kit.SelectOption{Value: sid, Label: s.SettingsTargetLabel(d.tx, sid)})
			known = known || sid == at
		}
		if !known {
			all = append(all, kit.SelectOption{Value: at, Label: s.SettingsTargetLabel(d.tx, at)})
		}
		return all
	}
	live.Show(func() bool { return !s.schedulesInSettings() && len(options()) > 2 }, func() {
		d.filter("sched-tasks-computer", kit.WSDeviceIcon, d.tx.SchedTaskComputer(), options, func() string { return s.SchedTasks.Computer }, func(sid string) {
			s.PickScheduledTasksComputer(sid)
			s.rereadScheduledTasks()
		})
	})
}
