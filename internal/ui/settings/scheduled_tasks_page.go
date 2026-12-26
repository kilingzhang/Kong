package settings

import (
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The scheduled tasks are a side of the app with a page of their own. A phone,
// which has no column of sides, keeps them as a page of Settings.

// ScheduledTasksPageArgs describe the strip at the top of the page. The window's
// buttons take Left and Right of it, and HeaderH is 0 where the window has a
// bar of its own for the title; Lead opens the drawer of a narrow window,
// and Tail brings back the Right Panel, each if the page has it.
type ScheduledTasksPageArgs struct {
	HeaderH, Left, Right float32
	Lead, Tail           func()
	// Drag lets the strip move the window.
	Drag bool
	// W is the width of the page.
	W float32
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
func (s *Controller) RenderScheduledTasksPage(c *ui.Context, p kit.Palette, a ScheduledTasksPageArgs) {
	tx, now := s.host.Tx(c), time.Now()
	l := s.readScheduleList(tx, now)
	s.openAwaitedScheduledTask()
	d := s.schedulePen(c, p, l, now)
	d.scheduleColumns = scheduleColumnsFor(a.W)
	rule := func(key string) {
		ui.Box(c.Key(key)).FillWidth().Height(0.5).Shrink(0).Background(p.Text.Alpha(.08))
	}
	ui.Column(c.Key("schedules-page")).Fill().MinWidth(0).MinHeight(0).Label(tx.CatScheduledTasks()).Children(func() {
		if a.HeaderH > 0 {
			s.renderScheduledTasksHeader(c, p, tx, a)
		}
		d.toolbar(c, l).Padding(0, d.inset+4, 0, d.inset-4)
		rule("schedules-toolbar-line")
		if l.empty {
			d.emptyPage(c)
			return
		}
		d.columnNames(c)
		ui.Scroll(c.Key("schedules-scroll")).TrackScroll(&s.SchedTasks.pageScroll).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 0, 40, 0).Children(func() {
				d.notes(c, l.notes)
				for g, tasks := range l.groups {
					if len(tasks) == 0 {
						continue
					}
					ui.Column(c.Key(g)).FillWidth().Children(func() {
						d.band(c, scheduleGroup(g), len(tasks))
						for i, t := range tasks {
							if i > 0 {
								ui.Box(c.Key("line-"+t.key())).Height(0.5).Shrink(0).Margin(0, 0, 0, d.inset+scheduleMark+scheduleGap).Background(p.Text.Alpha(.07))
							}
							d.row(c, t, scheduleGroup(g))
						}
					})
				}
				if away := d.away(); away != "" {
					d.notes(c, []scheduleNote{{key: "away", text: away}})
				}
			})
		})
		d.keepTime(c, l)
	})
	s.scheduledTasksOverlays(c, p)
}

// emptyPage is the page before the first task.
func (d *schedulePen) emptyPage(c *ui.Context) {
	ui.Column(c.Key("schedules-empty")).FillWidth().Grow(1).Padding(0, 24, 80, 24).Center().Gap(12).Children(func() {
		ui.Box(c.Key("icon")).Size(44, 44).Radius(12).Center().Background(d.p.SurfaceRaised).Border(0.5, d.p.Border).Children(func() {
			kit.TdAutomateIcon.DrawView(c, 22, d.p.Muted, sfsymbols.Medium, true)
		})
		d.emptyText(c, kit.FontTitle, kit.FontBody)
		d.newButton(c, "sched-tasks-empty-new", 30, kit.FontBody).Margin(4, 0, 0, 0)
		if away := d.away(); away != "" {
			ui.Text(c.Key("sched-tasks-away"), away).FontSize(kit.FontLabel).TextColor(d.tertiary).TextAlign(ui.Center).MaxWidth(400)
		}
	})
}

func (d *schedulePen) emptyText(c *ui.Context, title, hint float32) {
	ui.Text(c, d.tx.SchedTaskEmptyTitle()).FontSize(title).FontWeight(kit.WeightStrong).TextColor(d.p.Text)
	ui.Text(c, d.tx.SchedTaskEmptyHint()).FontSize(hint).TextColor(d.secondary).TextAlign(ui.Center).MaxWidth(400).LineHeight(1.6)
}

// scheduledTasksSettings lists the tasks of one computer in Settings.
func (s *Controller) scheduledTasksSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx, now := s.host.Tx(c), time.Now()
	l := s.readScheduleList(tx, now)
	s.openAwaitedScheduledTask()
	d := s.schedulePen(c, p, l, now)
	if l.empty {
		kit.SettingsCard(c, card, func() {
			ui.Column(c).FillWidth().Padding(22, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.TdAutomateIcon.StandardView(c, p.Muted)
				d.emptyText(c, kit.FontReading, kit.FontLabel)
				d.newButton(c, "sched-tasks-empty-new", 30, kit.FontBody).Margin(6, 0, 0, 0)
			})
		})
		return
	}
	d.toolbar(c, l).Margin(0, 0, 10, 0)
	d.notes(c, l.notes)
	first := true
	for g, tasks := range l.groups {
		if len(tasks) == 0 {
			continue
		}
		ui.Column(c.Key(g)).FillWidth().Children(func() {
			kit.SettingsHeading(c, p, d.groupName(scheduleGroup(g)), first)
			kit.SettingsBleedCard(c, card, func() {
				for i, t := range tasks {
					if i > 0 {
						kit.SettingsRule(c, p)
					}
					d.row(c, t, scheduleGroup(g))
				}
			})
		})
		first = false
	}
	d.keepTime(c, l)
}

// renderScheduledTasksHeader is the strip with the page's name.
func (s *Controller) renderScheduledTasksHeader(c *ui.Context, p kit.Palette, tx locales.Messages, a ScheduledTasksPageArgs) {
	header := ui.Row(c.Key("schedules-header")).FillWidth().Height(a.HeaderH).Padding(0, a.Right+10, 0, a.Left+14).Gap(7).AlignItems(ui.Center).Shrink(0)
	if a.Drag {
		header.DragWindow()
	}
	header.Children(func() {
		if a.Lead != nil {
			a.Lead()
		}
		kit.TdAutomateIcon.StandardView(c, p.Muted).Shrink(0)
		ui.Text(c, tx.CatScheduledTasks()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		ui.Spacer(c)
		if a.Tail != nil {
			a.Tail()
		}
	})
	ui.Box(c.Key("schedules-header-line")).FillWidth().Height(1).Shrink(0).Background(p.Text.Alpha(.08))
}

// renderScheduledTasksComputer picks the computer whose tasks the page shows.
// Settings on a phone has the computer in its path.
func (s *Controller) renderScheduledTasksComputer(c *ui.Context, d *schedulePen) {
	if s.schedulesInSettings() {
		return
	}
	target := s.SchedTasks.Computer
	options, known := []kit.SelectOption{{Label: d.tx.SchedTaskAllComputers()}}, target == ""
	for _, sid := range s.host.ScheduledTasksServerIDs() {
		options = append(options, kit.SelectOption{Value: sid, Label: s.SettingsTargetLabel(d.tx, sid)})
		known = known || sid == target
	}
	if !known {
		options = append(options, kit.SelectOption{Value: target, Label: s.SettingsTargetLabel(d.tx, target)})
	}
	if len(options) < 3 {
		return // one computer
	}
	d.filter(c, "sched-tasks-computer", kit.WSDeviceIcon, d.tx.SchedTaskComputer(), options, target, func(sid string) {
		s.PickScheduledTasksComputer(sid)
		s.rereadScheduledTasks()
	})
}
