package settings

import (
	"slices"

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
	s.SchedTasks.EditorUI.WaitingFor = ""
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
	tx := s.host.Tx(c)
	_, _, card, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	side := float32(24)
	if kit.IsPhoneWorkspace(c) {
		side = 16
	}
	ui.Column(c.Key("schedules-page")).Fill().MinWidth(0).MinHeight(0).Label(tx.CatScheduledTasks()).Children(func() {
		if a.HeaderH > 0 {
			s.renderScheduledTasksHeader(c, p, tx, a)
		}
		ui.Scroll(c.Key("schedules-scroll")).TrackScroll(&s.SchedTasks.pageScroll).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(18, side, 28, side).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(860).Children(func() { s.scheduledTasksSettings(c, p, card) })
			})
		})
	})
	s.scheduledTasksOverlays(c, p)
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
func (s *Controller) renderScheduledTasksComputer(c *ui.Context, tx locales.Messages) {
	if s.schedulesInSettings() {
		return
	}
	target := s.SchedTasks.Computer
	options, known := []kit.SelectOption{{Value: "", Label: tx.SchedTaskAllComputers()}}, target == ""
	for _, sid := range s.host.ScheduledTasksServerIDs() {
		options = append(options, kit.SelectOption{Value: sid, Label: s.SettingsTargetLabel(tx, sid)})
		known = known || sid == target
	}
	if !known {
		options = append(options, kit.SelectOption{Value: target, Label: s.SettingsTargetLabel(tx, target)})
	}
	if len(options) < 3 {
		return // one computer
	}
	kit.SettingsSelect(c.Key("sched-tasks-computer"), &target, options).
		Label(tx.SchedTaskComputer()).MinWidth(100).Shrink(1).OnChange(func() {
		s.PickScheduledTasksComputer(target)
		s.rereadScheduledTasks()
	})
}
