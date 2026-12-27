package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/internal/ui/workspace"
)

// The column on the window's left edge turns the app between its sides: the
// sessions, the Bots, the tasks, Workflow, and the scheduled tasks.

func (h *workspaceHost) ShowSide(side string) { h.a.showSide(side) }

func (h *workspaceHost) SetSideColumnHidden(hidden bool) {
	h.a.prefs.Interface.SideColumnHidden = hidden
	h.a.persistDevicePreferences()
}

func (h *workspaceHost) RenderSideUtilities(c *ui.Context, t *ui.Theme, p kit.Palette) {
	h.a.sidebarUI().RenderUtilities(c, t, p)
}

// showSide turns the app to a side, the sessions for "". A narrow window keeps
// its drawer open while the side has a list to pick from.
func (a *app) showSide(side string) {
	ws, cc := a.wsCtrl(), a.chatCtrl()
	wl := ws.EnsureLayout()
	switch side {
	case kit.WindowKindBots:
		chat := ""
		if blk := wl.BotChatBlock(); blk != nil {
			chat = blk.SessionID
		}
		if e, ok := a.bots().Primary(); ok && chat == "" && !a.botsUI().Meeting() {
			chat = e.ChatSessionID
		}
		if chat != "" {
			cc.BindActivePaneToSession(chat)
			return
		}
		wl.ShowBots()
	case kit.WindowKindTasks:
		ws.NavA.CompactSidebarOpen = false
		wl.ShowTasks()
		if !ws.UsesPhoneSessionRoot() {
			break
		}
		// The phone has the list as a tab of its home and a task as a screen.
		if a.issuesUI().Shown() != "" {
			ws.EnterPhoneThreadView()
		} else if ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage = kit.PhoneTabTasks, false; !ws.NavA.PhoneOnSessionList {
			ws.ReturnToPhoneSessionList(nil)
		}
	case kit.WindowKindSchedules:
		ws.NavA.CompactSidebarOpen = false
		wl.ShowSchedules()
		a.settingsCtrl().EnterScheduledTasksPage()
	case kit.WindowKindWorkflows:
		ws.NavA.CompactSidebarOpen = false
		wl.ShowWorkflows()
		if !ws.UsesPhoneSessionRoot() {
			break
		}
		// The phone has the list as the second page of its Tasks tab, and a
		// run or a Workflow as a screen.
		if a.workflowsUI().Opened() {
			ws.EnterPhoneThreadView()
		} else if ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage = kit.PhoneTabTasks, true; !ws.NavA.PhoneOnSessionList {
			ws.ReturnToPhoneSessionList(nil)
		}
	default:
		wl.ShowSessions()
	}
	cc.SyncAgentAttachments()
	cc.RecordWorkspaceNav()
	a.invalidateAllWindows()
}

func (h *chatHost) ShowSchedulesPage() { h.a.showSide(kit.WindowKindSchedules) }

func (h *workspaceHost) RenderSchedulesPane(c *ui.Context, p kit.Palette, a workspace.SchedulesPaneArgs) {
	h.a.settingsCtrl().RenderScheduledTasksPage(c, p, settingsui.ScheduledTasksPageArgs{
		HeaderH: a.HeaderH, Left: a.Left, Right: a.Right, Lead: a.Lead, Tail: a.Tail, Drag: h.a.wsCtrl().IsDesktopPlatform(), W: a.Width,
	})
}

// schedulesPageShows reports whether the window shows the page of the scheduled
// tasks. A window made as narrow as a phone keeps it until the user goes back.
func (a *app) schedulesPageShows() bool {
	ws := a.wsCtrl()
	return ws.EnsureLayout().InSchedules() && !(ws.UsesPhoneSessionRoot() && ws.NavA.PhoneOnSessionList)
}

// openScheduledTasks shows the scheduled tasks of a computer, on their page or
// on a phone in Settings, and opens editTaskID in the editor when it is set.
func (a *app) openScheduledTasks(sid, editTaskID string) {
	settings := a.settingsCtrl()
	if a.wsCtrl().UsesPhoneSessionRoot() && !a.schedulesPageShows() {
		settings.OpenDeviceSettingsForHost(sid, "scheduled_tasks")
	} else {
		(&settingsHost{a: a}).LeaveSettings()
		if editTaskID == "" || settings.SchedTasks.Computer != "" {
			settings.PickScheduledTasksComputer(sid)
		}
		a.showSide(kit.WindowKindSchedules)
	}
	settings.EditScheduledTask(sid, editTaskID)
	a.invalidateAllWindows()
}

// noteSide remembers the side the user is on for the next start.
func (a *app) noteSide() {
	if !kit.PlatformDesktop || a.layout == nil {
		return
	}
	side := a.layout.Side()
	if a.prefs.Interface.StartSide == side {
		return
	}
	a.prefs.Interface.StartSide = side
	a.persistDevicePreferences()
}

// openLastSide starts the app on the side the user left it on.
func (a *app) openLastSide() {
	if !kit.PlatformDesktop {
		return
	}
	switch wl := a.wsCtrl().EnsureLayout(); a.prefs.Interface.StartSide {
	case kit.WindowKindBots:
		wl.ShowBots()
	case kit.WindowKindTasks:
		wl.ShowTasks()
	case kit.WindowKindSchedules:
		wl.ShowSchedules()
	case kit.WindowKindWorkflows:
		wl.ShowWorkflows()
	}
}
